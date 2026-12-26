package connector

import "testing"

func TestCodeHostEventsTakeRepoFromProject(t *testing.T) {
	events := Interfaces[CodeHost].Events
	for name, wantBranch := range map[string]bool{
		"branch.updated": true, "branch.checks_completed": true,
		"pr.opened": false, "pr.ready": false, "pr.updated": false, "pr.review_requested": false, "tag.created": false,
	} {
		e, ok := events[name]
		if !ok || !e.ProjectRepo {
			t.Errorf("%s: missing, or doesn't take the project's repo", name)
		}
		if e.TakesBranch() != wantBranch {
			t.Errorf("%s: TakesBranch = %v", name, !wantBranch)
		}
	}
	if _, ok := Interfaces[CodeHost].Actions["pr.comment"]; !ok {
		t.Error("no pr.comment")
	}
}

func TestTrackerInterfaceIsComplete(t *testing.T) {
	tr := Interfaces[Tracker]
	for _, e := range []string{"ticket.created", "ticket.commented", "ticket.assigned", "ticket.changed", "ticket.completed"} {
		if _, ok := tr.Events[e]; !ok {
			t.Errorf("no event %s", e)
		}
	}
	if _, ok := tr.Actions["ticket.comment"]; !ok {
		t.Error("no ticket.comment")
	}
}
