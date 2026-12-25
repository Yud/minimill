package linear_test

import (
	"testing"

	"github.com/Yud/minimill/internal/connectors/builtin/linear"
)

func TestIssueGetBlockedBy(t *testing.T) {
	h := setup(t, apiKey)
	got, err := getIssue(t, h, "ENG-123")
	if err != nil {
		t.Fatal(err)
	}
	if got.BlockedBy == nil || len(got.BlockedBy) != 0 {
		t.Fatalf("no relations: blocked_by = %#v", got.BlockedBy)
	}
	// An open blocker, a done one, a canceled one, and a relation that
	// isn't a blocker.
	relations = `[
	  {"type": "blocks", "issue": {"identifier": "ENG-1", "title": "Open one", "url": "https://linear.app/acme/issue/ENG-1", "state": {"type": "started"}}},
	  {"type": "blocks", "issue": {"identifier": "ENG-2", "title": "Done one", "url": "https://linear.app/acme/issue/ENG-2", "state": {"type": "completed"}}},
	  {"type": "blocks", "issue": {"identifier": "ENG-3", "title": "Canceled one", "url": "https://linear.app/acme/issue/ENG-3", "state": {"type": "canceled"}}},
	  {"type": "related", "issue": {"identifier": "ENG-4", "title": "Related", "url": "https://linear.app/acme/issue/ENG-4", "state": {"type": "started"}}}
	]`
	got, err = getIssue(t, h, "ENG-123")
	if err != nil {
		t.Fatal(err)
	}
	want := []linear.Blocker{
		{Key: "ENG-1", Title: "Open one", URL: "https://linear.app/acme/issue/ENG-1"},
		{Key: "ENG-2", Title: "Done one", URL: "https://linear.app/acme/issue/ENG-2", Completed: true},
		{Key: "ENG-3", Title: "Canceled one", URL: "https://linear.app/acme/issue/ENG-3", Completed: true},
	}
	if len(got.BlockedBy) != len(want) {
		t.Fatalf("blocked_by = %+v", got.BlockedBy)
	}
	for i := range want {
		if got.BlockedBy[i] != want[i] {
			t.Errorf("blocked_by[%d] = %+v, want %+v", i, got.BlockedBy[i], want[i])
		}
	}
}
