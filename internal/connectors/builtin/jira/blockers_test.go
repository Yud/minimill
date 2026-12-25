package jira_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/connectors/builtin/jira"
)

// Issues with their issuelinks, as Jira returns them.
var linkedIssues = map[string]string{
	"ACME-1": `[
	  {"type": {"name": "Blocks", "inward": "is blocked by", "outward": "blocks"},
	   "inwardIssue": {"key": "ACME-10", "fields": {"summary": "Open one", "status": {"name": "In Progress", "statusCategory": {"key": "indeterminate"}}}}},
	  {"type": {"name": "Blocks", "inward": "is blocked by", "outward": "blocks"},
	   "inwardIssue": {"key": "ACME-11", "fields": {"summary": "Done one", "status": {"name": "Done", "statusCategory": {"key": "done"}}}}},
	  {"type": {"name": "Blocks", "inward": "is blocked by", "outward": "blocks"},
	   "outwardIssue": {"key": "ACME-12", "fields": {"summary": "Blocked by this one", "status": {"name": "To Do", "statusCategory": {"key": "new"}}}}},
	  {"type": {"name": "Relates", "inward": "relates to", "outward": "relates to"},
	   "inwardIssue": {"key": "ACME-13", "fields": {"summary": "Related", "status": {"name": "To Do", "statusCategory": {"key": "new"}}}}}
	]`,
	"ACME-2": `[]`,
}

func TestIssueGetBlockedBy(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rest/api/3/issue/{key}", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("fields"), "issuelinks") {
			t.Errorf("fields = %q", r.URL.Query().Get("fields"))
		}
		links, ok := linkedIssues[r.PathValue("key")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"key":"` + r.PathValue("key") + `","fields":{"summary":"s","status":{"name":"To Do"},"labels":[],"issuelinks":` + links + `,"comment":{"comments":[]}}}`))
	})
	h := setup(t, jira.Config{}, cloudCred, "api-token", authed(mux))

	is, err := getIssue(t, h, "ACME-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(is.BlockedBy) != 2 {
		t.Fatalf("blocked_by = %+v", is.BlockedBy)
	}
	open, done := is.BlockedBy[0], is.BlockedBy[1]
	if open.Key != "ACME-10" || open.Title != "Open one" || open.Completed || !strings.HasSuffix(open.URL, "/browse/ACME-10") {
		t.Errorf("open blocker = %+v", open)
	}
	if done.Key != "ACME-11" || done.Title != "Done one" || !done.Completed {
		t.Errorf("completed blocker = %+v", done)
	}

	is, err = getIssue(t, h, "ACME-2")
	if err != nil {
		t.Fatal(err)
	}
	if is.BlockedBy == nil || len(is.BlockedBy) != 0 {
		t.Errorf("no links: blocked_by = %#v", is.BlockedBy)
	}
}

// authed lets the test's cloud credential through.
func authed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "ada@acme.test" || p != "api-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
