package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/store"
)

// Files created: files a step hands to its run, copied into the run's
// artifacts when the step succeeds.

// The limits on files a run keeps.
const (
	maxFileSize     = 200 << 20 // per file
	maxRunFiles     = 1 << 30   // per run, all files together
	maxFilesPerStep = 100
)

// createdFile is a file a step's creates: names. Path is as written; the
// rest is filled in by checkFiles.
type createdFile struct {
	Title string `json:"title"`
	Path  string `json:"path"`
	// Src is the file, symlinks resolved, inside the workspace.
	Src string `json:"src,omitempty"`
	// Name is its file name in the artifacts.
	Name string `json:"name,omitempty"`
	Type string `json:"type,omitempty"`
	Size int64  `json:"size,omitempty"`
}

// renderCreates renders a step's creates: into its items: each written
// item's templates, or the one expression that gives the list. Values
// from the list are taken as they are, not rendered again.
func renderCreates(s *configc.Step, d map[string]any) ([]configc.Created, error) {
	if s.CreatesList == "" {
		out := make([]configc.Created, 0, len(s.Creates))
		for i, c := range s.Creates {
			var x configc.Created
			for _, f := range []struct {
				name string
				src  string
				to   *string
			}{{"title", c.Title, &x.Title}, {"url", c.URL, &x.URL}, {"file", c.File, &x.File}} {
				v, err := renderText(f.src, d)
				if err != nil {
					return nil, fmt.Errorf("creates[%d].%s: %w", i, f.name, err)
				}
				*f.to = v
			}
			out = append(out, x)
		}
		return out, nil
	}
	v, err := renderValue(s.CreatesList, d)
	if err != nil {
		return nil, fmt.Errorf("creates: %w", err)
	}
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("creates: %q doesn't give a list of {title, url or file}", strings.TrimSpace(s.CreatesList))
	}
	out := make([]configc.Created, 0, len(list))
	for i, it := range list {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("creates[%d]: an item is {title, url or file}, not %v", i, it)
		}
		var x configc.Created
		for _, f := range []struct {
			name string
			to   *string
		}{{"title", &x.Title}, {"url", &x.URL}, {"file", &x.File}} {
			switch v := m[f.name].(type) {
			case nil:
			case string:
				*f.to = v
			default:
				return nil, fmt.Errorf("creates[%d].%s must be text, not %v", i, f.name, v)
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// checkFiles finds each file in the workspace and checks it against the
// limits, filling in where it is, its name, type and size.
func (r *runState) checkFiles(ctx context.Context, s *configc.Step, files []createdFile) error {
	if len(files) == 0 {
		return nil
	}
	root, err := filepath.EvalSymlinks(r.workspace(s.ID).Path)
	if err != nil {
		return fmt.Errorf("creates: the workspace: %w", err)
	}
	kept, err := r.c.o.Store.ReadModel().Files(ctx, []store.RunID{r.run})
	if err != nil {
		return err
	}
	var total int64
	for _, f := range kept {
		total += f.Size
	}
	names := map[string]bool{}
	for i := range files {
		f := &files[i]
		src, err := inWorkspace(root, f.Path)
		if err != nil {
			return fmt.Errorf("creates: file %q %w", f.Path, err)
		}
		info, err := os.Stat(src)
		if err != nil {
			return fmt.Errorf("creates: file %q: %w", f.Path, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("creates: file %q isn't a file", f.Path)
		}
		if info.Size() > maxFileSize {
			return fmt.Errorf("creates: file %q is %s, over the limit of %s per file", f.Path, megabytes(info.Size()), megabytes(maxFileSize))
		}
		if total += info.Size(); total > maxRunFiles {
			return fmt.Errorf("creates: file %q would take the run's files past the limit of %s per run", f.Path, megabytes(maxRunFiles))
		}
		f.Src, f.Size = src, info.Size()
		if f.Type, err = fileType(src); err != nil {
			return fmt.Errorf("creates: file %q: %w", f.Path, err)
		}
		f.Name = uniqueName(safeFileName(filepath.Base(src)), names)
	}
	return nil
}

// inWorkspace resolves a path relative to the workspace root, following
// symlinks, and refuses one that ends up outside it. The error reads
// after the path.
func inWorkspace(root, p string) (string, error) {
	if filepath.IsAbs(p) {
		return "", errors.New("must be a path inside the workspace")
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, p))
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("isn't in the workspace")
	}
	if err != nil {
		return "", fmt.Errorf("can't be read: %w", err)
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("is outside the workspace")
	}
	return resolved, nil
}

// fileType is a file's MIME type, from its content. Text formats content
// can't tell apart are told by the extension.
func fileType(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", err
	}
	t := http.DetectContentType(head[:n])
	if strings.HasPrefix(t, "text/plain") {
		switch strings.ToLower(filepath.Ext(p)) {
		case ".csv":
			return "text/csv; charset=utf-8", nil
		case ".md", ".markdown":
			return "text/markdown; charset=utf-8", nil
		case ".json":
			return "application/json", nil
		}
	}
	return t, nil
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// safeFileName makes a name the artifacts accept: one path element of
// letters, digits, dots, dashes and underscores, starting with a letter
// or digit.
func safeFileName(name string) string {
	name = strings.TrimLeft(unsafeChars.ReplaceAllString(name, "_"), "._-")
	if len(name) > 120 {
		name = name[len(name)-120:]
		name = strings.TrimLeft(name, "._-")
	}
	if name == "" {
		return "file"
	}
	return name
}

// uniqueName gives a second file of the same name in one attempt a
// number in front: "2-shot.png".
func uniqueName(name string, taken map[string]bool) string {
	out := name
	for n := 2; taken[out]; n++ {
		out = strconv.Itoa(n) + "-" + name
	}
	taken[out] = true
	return out
}

func megabytes(n int64) string {
	if n >= 1<<30 && n%(1<<30) == 0 {
		return fmt.Sprintf("%d GB", n>>30)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// fileFailed is a file that couldn't be copied: it fails the step.
type fileFailed struct{ err error }

func (e *fileFailed) Error() string { return e.err.Error() }

// copyFile copies a file into the step attempt's artifacts and returns
// its size.
func (r *runState) copyFile(step store.StepID, attempt int, x createdFile) (int64, error) {
	src, err := os.Open(x.Src)
	if err != nil {
		return 0, &fileFailed{fmt.Errorf("creates: file %q: %w", x.Path, err)}
	}
	defer src.Close()
	w, err := r.c.o.Store.Artifacts().CreateFile(r.run, step, attempt, x.Name)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(w, io.LimitReader(src, maxFileSize+1))
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	if n > maxFileSize {
		return 0, &fileFailed{fmt.Errorf("creates: file %q grew past the limit of %s per file", x.Path, megabytes(maxFileSize))}
	}
	return n, nil
}
