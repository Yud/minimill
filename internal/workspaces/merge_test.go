//go:build darwin || linux

package workspaces_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/contracts/workspace"
)

func TestMergeTheBase(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ws := e.ensure(workspace.Spec{})
	e.step(ctx, ws, "mine.txt")
	e.write(ws.Path, "shared.txt", "mine\n")
	head, err := e.m.Commit(ctx, ws, "shared")
	if err != nil {
		t.Fatal(err)
	}
	first, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head})
	if err != nil {
		t.Fatal(err)
	}

	// The base moves: a change that merges cleanly.
	e.write(e.checkout, "theirs.txt", "theirs\n")
	e.git(e.checkout, "add", "-A")
	e.git(e.checkout, "commit", "--quiet", "-m", "theirs")
	e.git(e.checkout, "push", "--quiet", "origin", "main")
	res, err := e.m.Merge(ctx, ws)
	if err != nil || !res.Clean || len(res.Conflicts) != 0 {
		t.Fatalf("merge = %+v, %v", res, err)
	}
	if head, err = e.m.Commit(ctx, ws, "merge"); err != nil {
		t.Fatal(err)
	}
	if n := len(strings.Fields(e.git(ws.Path, "rev-list", "--parents", "-n", "1", head))); n != 3 {
		t.Fatalf("the workspace's merge has %d fields, want a commit and 2 parents", n)
	}
	pushed, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head})
	if err != nil {
		t.Fatal(err)
	}
	parents := strings.Fields(e.git(e.remote, "rev-list", "--parents", "-n", "1", pushed.Commit))
	if len(parents) != 3 || parents[1] != first.Commit || parents[2] != e.git(e.remote, "rev-parse", "main") {
		t.Errorf("pushed parents = %v, want %s and main", parents, first.Commit)
	}

	// A conflict keeps its markers, and nothing with markers is pushed.
	e.write(e.checkout, "shared.txt", "theirs\n")
	e.git(e.checkout, "add", "-A")
	e.git(e.checkout, "commit", "--quiet", "-m", "conflicting")
	e.git(e.checkout, "push", "--quiet", "origin", "main")
	res, err = e.m.Merge(ctx, ws)
	if err != nil || res.Clean || len(res.Conflicts) != 1 || res.Conflicts[0] != "shared.txt" {
		t.Fatalf("conflicting merge = %+v, %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "shared.txt")); !strings.Contains(string(b), "<<<<<<<") {
		t.Errorf("no conflict markers: %s", b)
	}
	if head, err = e.m.Commit(ctx, ws, "unresolved"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Push(ctx, ws, workspace.PushSpec{Commit: head}); !errors.Is(err, workspace.ErrConflictMarkers) {
		t.Errorf("pushed conflict markers: %v", err)
	}
}
