package asana_test

import (
	"net/http"
	"testing"
)

const taskGID = "1209876543210123"

func TestTaskGetBlockedBy(t *testing.T) {
	h := setup(t, token)
	got, err := getTask(t, h, taskGID)
	if err != nil {
		t.Fatal(err)
	}
	if got.BlockedBy == nil || len(got.BlockedBy) != 0 {
		t.Fatalf("no dependencies: blocked_by = %#v", got.BlockedBy)
	}

	// One open and one completed dependency.
	dependencies.body = `{"data": [
	  {"gid": "7001", "name": "Open one", "completed": false, "permalink_url": "https://app.asana.com/0/1/7001"},
	  {"gid": "7002", "name": "Done one", "completed": true, "permalink_url": "https://app.asana.com/0/1/7002"}
	]}`
	got, err = getTask(t, h, taskGID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.BlockedBy) != 2 {
		t.Fatalf("blocked_by = %+v", got.BlockedBy)
	}
	if b := got.BlockedBy[0]; b.Key != "7001" || b.Title != "Open one" || b.URL != "https://app.asana.com/0/1/7001" || b.Completed {
		t.Errorf("open blocker = %+v", b)
	}
	if b := got.BlockedBy[1]; b.Key != "7002" || b.Title != "Done one" || !b.Completed {
		t.Errorf("completed blocker = %+v", b)
	}

	// A plan without dependencies: Asana answers 402.
	dependencies.status = http.StatusPaymentRequired
	dependencies.body = `{"errors":[{"message":"Dependencies are not available on your plan"}]}`
	got, err = getTask(t, h, taskGID)
	if err != nil {
		t.Fatal(err)
	}
	if got.BlockedBy == nil || len(got.BlockedBy) != 0 {
		t.Errorf("402: blocked_by = %#v", got.BlockedBy)
	}
}
