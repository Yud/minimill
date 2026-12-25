package config

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	udiff "github.com/aymanbagabas/go-udiff"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// ChangeDiff implements contracts/config.Registry: a change as a unified
// diff from the version you accepted to the current one, one file after
// another. A file only on one side is diffed against /dev/null.
func (r *Registry) ChangeDiff(project, kind, name string) (string, error) {
	changes, err := r.Changes(project)
	if err != nil {
		return "", err
	}
	u, err := unitFor(kind, name)
	if err != nil {
		return "", err
	}
	for _, c := range changes {
		if c.Kind != kind || c.Name != name {
			continue
		}
		old, err := unitFiles(c.AcceptedPath)
		if err != nil {
			return "", err
		}
		cur, err := unitFiles(c.Path)
		if err != nil {
			return "", err
		}
		return unifiedFiles(u, old, cur), nil
	}
	return "", fmt.Errorf("%s %s: %w", kind, name, contract.ErrNoChange)
}

// unitFiles reads a unit's files by their path within it (just the file's
// name for a single-file unit). A missing path has none.
func unitFiles(root string) (map[string]string, error) {
	out := map[string]string{}
	if root == "" {
		return out, nil
	}
	st, err := os.Stat(root)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		b, err := os.ReadFile(root)
		if err != nil {
			return nil, err
		}
		out[filepath.Base(root)] = string(b)
		return out, nil
	}
	// An accepted single-file unit is a folder holding that one file.
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	return out, err
}

func unifiedFiles(u unit, old, cur map[string]string) string {
	names := map[string]bool{}
	for n := range old {
		names[n] = true
	}
	for n := range cur {
		names[n] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	var b strings.Builder
	for _, n := range sorted {
		label := u.rel
		if u.dir {
			label = u.rel + "/" + n
		}
		o, inOld := old[n]
		c, inCur := cur[n]
		if inOld && inCur && o == c {
			continue
		}
		from, to := "a/"+label, "b/"+label
		if !inOld {
			from = "/dev/null"
		}
		if !inCur {
			to = "/dev/null"
		}
		fmt.Fprintf(&b, "diff --git a/%s b/%s\n", label, label)
		if !inOld {
			b.WriteString("new file mode 100644\n")
		} else if !inCur {
			b.WriteString("deleted file mode 100644\n")
		}
		b.WriteString(udiff.Unified(from, to, o, c))
	}
	return b.String()
}
