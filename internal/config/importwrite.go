package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

type importIndex struct {
	Version int                     `json:"version"`
	Copies  map[string]importRecord `json:"copies"`
}

type importRecord struct {
	Source       string            `json:"source"`
	Name         string            `json:"name"`
	SourceHash   string            `json:"source_hash"`
	ImportedHash string            `json:"imported_hash"`
	Version      string            `json:"minimill_version"`
	Renames      map[string]string `json:"renames,omitempty"`
}

// Use the same draft and user checks as ApplyWorkflowChanges. Shared
// steps and prompts are visible to the loader in the staging directory.
func (r *Registry) checkImport(p contract.Project, plan *importPlan, stage Tier) error {
	var changes []contract.WorkflowChange
	for _, item := range plan.Items {
		u, _ := unitFor(item.Kind, item.Target)
		switch u.kind {
		case "agent", "workflow":
			// prepare checks editable text. The staged tier also holds binary assets.
			files := slices.DeleteFunc(slices.Clone(plan.files[u.rel]), func(f contract.WorkflowFile) bool { return !isText([]byte(f.Content)) })
			changes = append(changes, contract.WorkflowChange{Name: u.name, Agent: u.kind == "agent", Origin: contract.OriginProject, Files: files})
		case "step":
			l := newLoader([]Tier{stage}, r.loadOptions())
			if _, ps := parseYAML(u.rel, []byte(plan.files[u.rel][0].Content), l.shared); ps.Errors() != nil {
				return ps
			}
		}
	}
	live := r.liveTiers(p)
	live[0] = plan.dest
	cs := &changeSet{live: live, tiers: live}
	if len(changes) > 0 {
		var err error
		cs, err = r.prepareWithTiers(p, changes, live)
		if err != nil {
			return err
		}
	}
	cs.tiers = append([]Tier{stage}, cs.tiers...)
	chk, err := r.check(cs, "")
	if err != nil {
		return err
	}
	if ps := chk.Problems.Errors(); ps != nil {
		// The check covers every workflow that uses an imported name. A problem
		// one of them already had isn't the import's. Imported files are in
		// the staging folder, so theirs never look like old ones.
		had := r.currentProblems(live)
		ps = slices.DeleteFunc(slices.Clone(ps), func(p contract.Problem) bool { return had[p.String()] })
		if len(ps) > 0 {
			return ps
		}
	}
	for _, item := range plan.Items {
		if item.ClashHash == "" || item.Kind != "step" && item.Kind != "prompt" {
			continue
		}
		// The workflows that use the name it's saved as, which can differ from
		// its name in the source.
		k := item.Kind + ":" + item.Target
		for _, user := range plan.acceptedUsers[k] {
			if ps := checkLoad(append([]Tier{stage}, plan.accepted...), user, r.loadOptions()).Problems.Errors(); ps != nil {
				return ps
			}
		}
		for _, user := range plan.liveUsers[k] {
			if ps := checkLoad(cs.tiers, user, r.loadOptions()).Problems.Errors(); ps != nil {
				return ps
			}
		}
	}
	return nil
}

// currentProblems are the errors in the workflows tiers hold now.
func (r *Registry) currentProblems(tiers []Tier) map[string]bool {
	had, seen := map[string]bool{}, map[string]bool{}
	for _, t := range tiers {
		entries, _ := fs.ReadDir(t.FS, "workflows")
		for _, e := range entries {
			if !e.IsDir() || seen[e.Name()] {
				continue
			}
			seen[e.Name()] = true
			for _, p := range checkLoad(tiers, e.Name(), r.loadOptions()).Problems.Errors() {
				had[p.String()] = true
			}
		}
	}
	return had
}

func (r *Registry) applyImport(p contract.Project, plan *importPlan, source string, root *os.Root) error {
	const manifest = "imports.json"
	dir := plan.dest.Root
	if root == nil {
		if err := os.Mkdir(dir, 0o755); err != nil {
			return err
		}
		var err error
		root, err = openImportRoot(dir)
		if err != nil {
			return err
		}
		defer root.Close()
		plan.dest.FS = importFS{root}
	}
	idx := importIndex{Version: 1, Copies: map[string]importRecord{}}
	data, err := fs.ReadFile(plan.dest.FS, manifest)
	if err == nil {
		if err := json.Unmarshal(data, &idx); err != nil {
			return err
		}
		if idx.Version != 1 || idx.Copies == nil {
			return invalidImport("unsupported imports.json")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".import-")
	if err != nil {
		return err
	}
	keepBackup := false
	defer func() {
		if !keepBackup {
			_ = os.RemoveAll(tmp)
		}
	}()
	stage := Tier{Origin: contract.OriginProject, Root: tmp, FS: os.DirFS(tmp)}
	renames := map[string]string{}
	for _, item := range plan.Items {
		if item.Name != item.Target {
			renames[item.Kind+":"+item.Name] = item.Target
		}
	}
	hashes := map[unit]string{}
	var writes []string
	for _, item := range plan.Items {
		u, _ := unitFor(item.Kind, item.Target)
		for _, f := range plan.files[u.rel] {
			rel := f.Path
			if u.dir {
				rel = path.Join(u.rel, rel)
			}
			file := filepath.Join(tmp, rel)
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(file, []byte(f.Content), 0o644); err != nil {
				return err
			}
		}
		hash, err := unitHash(stage.FS, u)
		if err != nil {
			return err
		}
		hashes[u] = hash
		if !item.Reuse {
			writes = append(writes, u.rel)
			idx.Copies[u.rel] = importRecord{
				Source: source, Name: item.Name, SourceHash: item.SourceHash,
				ImportedHash: hash, Version: r.opts.Version, Renames: renames,
			}
		}
	}
	if err := r.checkImport(p, plan, stage); err != nil {
		return err
	}
	if len(writes) > 0 {
		b, err := json.MarshalIndent(idx, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tmp, manifest), b, 0o644); err != nil {
			return err
		}
		writes = append(writes, manifest)
	}
	// Save all accepted snapshots before publishing any file. Updating the
	// index once makes the whole set visible together.
	var undo []func() error
	err = r.accepted.update(func(entries map[string]acceptedEntry) error {
		for _, item := range plan.Items {
			u, _ := unitFor(item.Kind, item.Target)
			cur, err := unitHash(plan.dest.FS, u)
			if err != nil {
				return err
			}
			_, inherited, err := inheritedVersion(plan.accepted, entries, u)
			if err != nil {
				return err
			}
			if (importVersions{cur, entries[key(dir, u)].Hash, inherited}) != plan.before[u] {
				return contract.ErrChanged
			}
			if err := r.accepted.save(stage.FS, u, hashes[u]); err != nil {
				return err
			}
			entries[key(dir, u)] = acceptedEntry{Hash: hashes[u], AcceptedAt: time.Now().UTC()}
		}
		for i, rel := range writes {
			if err := root.MkdirAll(path.Dir(rel), 0o755); err != nil {
				return err
			}
			staged := path.Join(filepath.Base(tmp), rel)
			backup := path.Join(filepath.Base(tmp), fmt.Sprintf("old-%d", i))
			if err := root.Rename(rel, backup); err == nil {
				undo = append(undo, func() error { return root.Rename(backup, rel) })
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if err := root.Rename(staged, rel); err != nil {
				return err
			}
			undo = append(undo, func() error { return root.Rename(rel, staged) })
		}
		return nil
	})
	if err != nil {
		for i := len(undo) - 1; i >= 0; i-- {
			if restoreErr := undo[i](); restoreErr != nil {
				keepBackup = true
				err = errors.Join(err, fmt.Errorf("restore failed, backups in %s: %w", tmp, restoreErr))
			}
		}
	}
	return err
}
