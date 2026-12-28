package core_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestWorkflowNotices: a workflow that loaded, with the same files, and
// doesn't load after a restart gets one notice, which closes when it loads
// again. One that was already broken, or whose files changed, gets none.
func TestWorkflowNotices(t *testing.T) {
	t.Parallel()
	const dir = "work/app/.minimill/workflows/"
	parent := func(id, name, child string) string {
		return "id: " + id + "\nname: " + name + "\nworkspace: { source: new_branch }\nsteps:\n  - { id: a, uses: " + child + " }\n"
	}
	child := "id: wf_cccccccccccccccc\nname: kid\nsteps:\n  - { id: x, shell: \"true\" }\n"
	e := newEnv(t, map[string]string{
		dir + "kid-user/workflow.yaml": parent("wf_aaaaaaaaaaaaaaaa", "kid-user", "kid"),
		dir + "edited/workflow.yaml":   parent("wf_bbbbbbbbbbbbbbbb", "edited", "kid"),
		dir + "kid/workflow.yaml":      child,
	})
	ctx := context.Background()
	notices := func() []string {
		t.Helper()
		list, err := e.core.WorkflowNotices(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, n := range list {
			names = append(names, n.Name)
		}
		return names
	}
	if got := notices(); len(got) != 0 {
		t.Fatalf("notices at first: %v", got)
	}

	// An update takes the child away: the parents don't load. kid-user
	// loaded and kept its files; edited's files changed with the update;
	// gone-user never loaded.
	home := e.home
	if err := os.WriteFile(filepath.Join(home, dir, "edited/workflow.yaml"), []byte(parent("wf_bbbbbbbbbbbbbbbb", "edited", "kid")+"# edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(home, dir, "gone-user/workflow.yaml")
	if err := os.MkdirAll(filepath.Dir(gone), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gone, []byte(parent("wf_dddddddddddddddd", "gone-user", "gone")), 0o644); err != nil {
		t.Fatal(err)
	}
	kid := filepath.Join(home, dir, "kid/workflow.yaml")
	if err := os.Remove(kid); err != nil {
		t.Fatal(err)
	}
	e.core.Shutdown(time.Second)
	e.start()
	got := notices()
	if len(got) != 1 || got[0] != "kid-user" {
		t.Fatalf("notices after the update: %v", got)
	}
	list, _ := e.core.WorkflowNotices(ctx)
	if !strings.Contains(list[0].Problem, "kid") {
		t.Errorf("problem: %q", list[0].Problem)
	}
	// Short: the file without its path, and the project's folder once.
	if p := list[0].Problem; !strings.HasPrefix(p, "kid-user/workflow.yaml:") || strings.Count(p, filepath.Join("work", "app", ".minimill")) > 1 {
		t.Errorf("problem isn't short: %q", p)
	}

	// Another start with it still broken keeps the one notice.
	e.core.Shutdown(time.Second)
	e.start()
	if got := notices(); len(got) != 1 {
		t.Fatalf("notices after another start: %v", got)
	}

	// It loads again: the notice closes, without a restart.
	if err := os.WriteFile(kid, []byte(child), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := notices(); len(got) != 0 {
		t.Fatalf("notices once it loads: %v", got)
	}
}
