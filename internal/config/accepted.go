package config

// Accepting changes: a
// workflow, shared step, agent or shared prompt takes effect only in a
// version you accepted. Minimill keeps a copy of every accepted version by
// its content hash, and loads runs from those copies, so a file that
// changed on disk is ignored until you accept it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// unit is one thing that is accepted as a whole: a workflow's or custom
// connector's folder, or a shared step, agent or shared prompt file.
type unit struct {
	kind string // workflow, connector, step, agent, prompt
	name string
	// rel is its path inside its tier: workflows/<name>,
	// connectors/<name>, steps/<name>.yaml, agents/<name>.md or
	// prompts/<file>.
	rel string
	dir bool
}

// unitOf returns the unit a path inside a tier belongs to.
func unitOf(p string) (unit, bool) {
	parts := strings.Split(p, "/")
	switch {
	case len(parts) >= 2 && parts[0] == "workflows":
		return unit{kind: "workflow", name: parts[1], rel: "workflows/" + parts[1], dir: true}, true
	case len(parts) >= 2 && parts[0] == "connectors":
		return unit{kind: "connector", name: parts[1], rel: "connectors/" + parts[1], dir: true}, true
	case len(parts) == 2 && parts[0] == "steps" && strings.HasSuffix(parts[1], ".yaml"):
		return unit{kind: "step", name: strings.TrimSuffix(parts[1], ".yaml"), rel: p}, true
	case len(parts) == 2 && parts[0] == "agents" && strings.HasSuffix(parts[1], ".md"):
		return unit{kind: "agent", name: strings.TrimSuffix(parts[1], ".md"), rel: p}, true
	case len(parts) >= 2 && parts[0] == "prompts":
		return unit{kind: "prompt", name: strings.Join(parts[1:], "/"), rel: p}, true
	}
	return unit{}, false
}

// unitFor returns the unit for a kind and name.
func unitFor(kind, name string) (unit, error) {
	switch kind {
	case "workflow":
		return unit{kind: kind, name: name, rel: "workflows/" + name, dir: true}, nil
	case "connector":
		return unit{kind: kind, name: name, rel: "connectors/" + name, dir: true}, nil
	case "step":
		return unit{kind: kind, name: name, rel: "steps/" + name + ".yaml"}, nil
	case "agent":
		return unit{kind: kind, name: name, rel: "agents/" + name + ".md"}, nil
	case "prompt":
		return unit{kind: kind, name: name, rel: "prompts/" + name}, nil
	}
	return unit{}, fmt.Errorf("unknown kind %q: workflow, connector, step, agent or prompt", kind)
}

// acceptedStore is ~/.minimill/accepted.json, which maps each unit, by its
// absolute path, to the hash you accepted, and ~/.minimill/accepted/<hash>/,
// the copies.
type acceptedStore struct {
	dir string // ~/.minimill
	mu  sync.Mutex
}

type acceptedEntry struct {
	Hash       string    `json:"hash"`
	AcceptedAt time.Time `json:"accepted_at"`
}

func (s *acceptedStore) indexFile() string { return filepath.Join(s.dir, "accepted.json") }

// copyDir is where a version's files are kept.
func (s *acceptedStore) copyDir(hash string) string {
	return filepath.Join(s.dir, "accepted", strings.TrimPrefix(hash, "sha256:"))
}

func (s *acceptedStore) read() (map[string]acceptedEntry, error) {
	b, err := os.ReadFile(s.indexFile())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]acceptedEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]acceptedEntry{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", s.indexFile(), err)
	}
	return m, nil
}

// update changes the index under a lock, writing it atomically.
func (s *acceptedStore) update(fn func(map[string]acceptedEntry) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.read()
	if err != nil {
		return err
	}
	if err := fn(m); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	tmp := s.indexFile() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.indexFile())
}

// save copies a unit's files from live into the copy for hash, once.
func (s *acceptedStore) save(live fs.FS, u unit, hash string) error {
	dst := s.copyDir(hash)
	if _, err := os.Stat(dst); err == nil {
		// Identical prompts may have different names after an import.
		if !u.dir {
			file := filepath.Join(dst, path.Base(u.rel))
			if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
				b, err := fs.ReadFile(live, u.rel)
				if err != nil {
					return err
				}
				return os.WriteFile(file, b, 0o600)
			}
		}
		return nil
	}
	tmp := dst + ".tmp"
	_ = os.RemoveAll(tmp)
	err := fs.WalkDir(live, u.rel, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := path.Base(p)
		if u.dir {
			rel = strings.TrimPrefix(p, u.rel+"/")
		}
		target := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		b, err := fs.ReadFile(live, p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o600)
	})
	if err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// unitHash is the content hash of a unit as it is now, or "" if it doesn't
// exist.
func unitHash(fsys fs.FS, u unit) (string, error) {
	if u.dir {
		if _, err := fs.Stat(fsys, u.rel); errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return hashDir(fsys, u.rel)
	}
	b, err := fs.ReadFile(fsys, u.rel)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return hashBytes(b), nil
}

// acceptedFS serves a tier as you accepted it: each unit from its live
// files if they're unchanged, from its accepted copy if they changed or
// were deleted, and not at all if it was never accepted.
type acceptedFS struct {
	live  fs.FS
	root  string // the tier's folder, which keys the index
	store *acceptedStore
	index map[string]acceptedEntry

	mu    sync.Mutex
	cache map[string]fs.FS // unit rel → where to read it from, nil if absent
}

func (s *acceptedStore) view(live fs.FS, root string) (*acceptedFS, error) {
	idx, err := s.read()
	if err != nil {
		return nil, err
	}
	return &acceptedFS{live: live, root: root, store: s, index: idx, cache: map[string]fs.FS{}}, nil
}

func key(root string, u unit) string {
	return u.kind + ":" + filepath.Join(root, filepath.FromSlash(u.rel))
}

// source returns the FS to read a unit from, and the path of the unit in
// it, or nil if the unit isn't available.
func (a *acceptedFS) source(u unit) (fs.FS, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	src, ok := a.cache[u.rel]
	if !ok {
		src = a.resolve(u)
		a.cache[u.rel] = src
	}
	if src == nil {
		return nil, ""
	}
	if src == a.live {
		return src, u.rel
	}
	if u.dir {
		return src, "."
	}
	return src, path.Base(u.rel)
}

func (a *acceptedFS) resolve(u unit) fs.FS {
	e, ok := a.index[key(a.root, u)]
	if !ok {
		return nil
	}
	if h, err := unitHash(a.live, u); err == nil && h == e.Hash {
		return a.live
	}
	if _, err := os.Stat(a.store.copyDir(e.Hash)); err != nil {
		return nil
	}
	return os.DirFS(a.store.copyDir(e.Hash))
}

func (a *acceptedFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." || name == "workflows" {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errors.New("use ReadDir")}
	}
	u, ok := unitOf(name)
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	src, base := a.source(u)
	if src == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if src == a.live {
		return src.Open(name)
	}
	inner := base
	if u.dir {
		inner = strings.TrimPrefix(strings.TrimPrefix(name, u.rel), "/")
		if inner == "" {
			inner = "."
		}
	}
	return src.Open(inner)
}

// ReadDir lists accepted workflows for "workflows"; it's the only listing
// the loader needs.
func (a *acceptedFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name != "workflows" {
		return fs.ReadDir(struct{ fs.FS }{a}, name)
	}
	prefix := "workflow:" + filepath.Join(a.root, "workflows") + string(filepath.Separator)
	var out []fs.DirEntry
	for k := range a.index {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		n := strings.TrimPrefix(k, prefix)
		if src, _ := a.source(unit{kind: "workflow", name: n, rel: "workflows/" + n, dir: true}); src != nil {
			out = append(out, dirEntry(n))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}

type dirEntry string

func (d dirEntry) Name() string               { return string(d) }
func (d dirEntry) IsDir() bool                { return true }
func (d dirEntry) Type() fs.FileMode          { return fs.ModeDir }
func (d dirEntry) Info() (fs.FileInfo, error) { return nil, errors.New("no info") }

// changes compares a tier's live units with what you accepted.
func (s *acceptedStore) changes(t Tier) ([]contract.Change, error) {
	idx, err := s.read()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []contract.Change
	check := func(u unit) {
		if t.Origin == contract.OriginShared && u.kind != "connector" {
			return
		}
		k := key(t.Root, u)
		if seen[k] {
			return
		}
		seen[k] = true
		cur, err := unitHash(t.FS, u)
		if err != nil {
			return
		}
		e, accepted := idx[k]
		c := contract.Change{Kind: u.kind, Name: u.name, Origin: t.Origin, Path: filepath.Join(t.Root, filepath.FromSlash(u.rel)), Current: cur, Accepted: e.Hash}
		switch {
		case !accepted && cur == "":
			return
		case !accepted:
			c.State = contract.ChangeNew
		case cur == "":
			c.State = contract.ChangeDeleted
		case cur != e.Hash:
			c.State = contract.ChangeModified
		default:
			return
		}
		if accepted {
			c.AcceptedPath = s.copyDir(e.Hash)
		}
		out = append(out, c)
	}
	// Live units.
	dirs := []string{"connectors"}
	if t.Origin == contract.OriginProject {
		dirs = append(dirs, "workflows")
	}
	for _, dir := range dirs {
		entries, _ := fs.ReadDir(t.FS, dir)
		for _, e := range entries {
			if u, ok := unitOf(dir + "/" + e.Name()); ok && e.IsDir() {
				check(u)
			}
		}
	}
	if t.Origin == contract.OriginProject {
		for _, dir := range []string{"steps", "agents"} {
			entries, _ := fs.ReadDir(t.FS, dir)
			for _, e := range entries {
				if u, ok := unitOf(dir + "/" + e.Name()); ok && !e.IsDir() {
					check(u)
				}
			}
		}
		_ = fs.WalkDir(t.FS, "prompts", func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if u, ok := unitOf(p); ok {
					check(u)
				}
			}
			return nil
		})
	}
	// Accepted units that are gone.
	prefix := string(filepath.Separator)
	for k := range idx {
		kind, abs, _ := strings.Cut(k, ":")
		rel, err := filepath.Rel(t.Root, abs)
		if err != nil || strings.HasPrefix(rel, "..") || strings.HasPrefix(rel, prefix) {
			continue
		}
		if u, ok := unitOf(filepath.ToSlash(rel)); ok && u.kind == kind {
			check(u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// forget drops a unit's accepted version, as when you delete it. The copy
// of its files stays: another unit may share it.
func (s *acceptedStore) forget(t Tier, u unit) error {
	return s.update(func(m map[string]acceptedEntry) error {
		delete(m, key(t.Root, u))
		return nil
	})
}

// accept records a unit's current version as accepted, after checking it
// is the version you looked at (hash). Accepting a deleted unit forgets it.
func (s *acceptedStore) accept(t Tier, u unit, hash string) error {
	cur, err := unitHash(t.FS, u)
	if err != nil {
		return err
	}
	if cur != hash {
		if cur == "" {
			return fmt.Errorf("%s %s was deleted since you looked at it: %w", u.kind, u.name, contract.ErrChanged)
		}
		return fmt.Errorf("%s %s changed since you looked at it; look again: %w", u.kind, u.name, contract.ErrChanged)
	}
	if cur != "" {
		if err := s.save(t.FS, u, cur); err != nil {
			return err
		}
	}
	return s.update(func(m map[string]acceptedEntry) error {
		k := key(t.Root, u)
		if cur == "" {
			delete(m, k)
		} else {
			m[k] = acceptedEntry{Hash: cur, AcceptedAt: time.Now().UTC()}
		}
		return nil
	})
}

// restore puts a unit's files back to the accepted version, after checking
// they are the version you looked at (hash). A unit that was never accepted
// is deleted.
func (s *acceptedStore) restore(t Tier, u unit, hash string) error {
	cur, err := unitHash(t.FS, u)
	if err != nil {
		return err
	}
	if cur != hash {
		return fmt.Errorf("%s %s changed since you looked at it; look again: %w", u.kind, u.name, contract.ErrChanged)
	}
	idx, err := s.read()
	if err != nil {
		return err
	}
	target := filepath.Join(t.Root, filepath.FromSlash(u.rel))
	e, ok := idx[key(t.Root, u)]
	if !ok {
		return os.RemoveAll(target)
	}
	src := s.copyDir(e.Hash)
	if !u.dir {
		b, err := os.ReadFile(filepath.Join(src, path.Base(u.rel)))
		if err != nil {
			return fmt.Errorf("the accepted version of %s %s can't be read: %w", u.kind, u.name, err)
		}
		return replaceFile(target, b)
	}
	// Read every file before the first write: a missing copy changes nothing.
	files := map[string][]byte{}
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		files[rel], err = os.ReadFile(p)
		return err
	})
	if err != nil {
		return fmt.Errorf("the accepted version of %s %s can't be read: %w", u.kind, u.name, err)
	}
	// Files added since go first: one may be where a folder has to be.
	var dirs []string
	err = filepath.WalkDir(target, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		rel, err := filepath.Rel(target, p)
		if err != nil {
			return err
		}
		if _, keep := files[rel]; keep {
			return nil
		}
		return os.Remove(p)
	})
	if err != nil {
		return err
	}
	// Deepest first; a folder that still holds files stays.
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i])
	}
	for rel, b := range files {
		if err := replaceFile(filepath.Join(target, rel), b); err != nil {
			return err
		}
	}
	return nil
}

// replaceFile writes a file through a temporary one, keeping its mode. A
// file that already has this content is left alone.
func replaceFile(file string, b []byte) error {
	mode := fs.FileMode(0o644)
	if st, err := os.Stat(file); err == nil {
		mode = st.Mode().Perm()
		if old, err := os.ReadFile(file); err == nil && string(old) == string(b) {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}
