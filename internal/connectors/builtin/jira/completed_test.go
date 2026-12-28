package jira_test

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/connectors/builtin/jira"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// watchedIssue is an issue a resource watch asks for, assigned to
// someone else, in a status of a category (new, indeterminate or done).
func watchedIssue(key, updated, category string) string {
	return `{"key":"` + key + `","fields":{"summary":"Issue ` + key + `","status":{"name":"S","statusCategory":{"key":"` + category + `"}},` +
		`"issuetype":{"name":"Task"},"labels":[],"assignee":{"displayName":"Someone Else"},"updated":"` + updated + `"}}`
}

func TestPollCompleted(t *testing.T) {
	issues := map[string]string{}
	searches := 0
	keys := regexp.MustCompile(`"([A-Z]+-[0-9]+)"`)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rest/api/3/search/jql", func(w http.ResponseWriter, r *http.Request) {
		jql := r.URL.Query().Get("jql")
		if !strings.HasPrefix(jql, "key in (") {
			t.Errorf("jql = %s", jql)
		}
		searches++
		var found []string
		for _, m := range keys.FindAllStringSubmatch(jql, -1) {
			if is, ok := issues[m[1]]; ok {
				found = append(found, is)
			}
		}
		fmt.Fprintf(w, `{"issues":[%s],"isLast":true}`, strings.Join(found, ","))
	})
	h := setup(t, jira.Config{APIVersion: 3}, cloudCred, "api-token", mux)
	m, err := h.Manifest(context.Background(), "acme", "jira")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.InterfaceEventOf(jira.EventCompleted); got != "tracker.ticket.completed" {
		t.Fatalf("interface event = %q", got)
	}
	watches := []connector.Watch{}
	for _, key := range []string{"ACME-1", "ACME-2", "ACME-3"} {
		watches = append(watches, connector.Watch{ID: "jira:" + key, Resource: "jira:" + key, Events: []string{jira.EventCompleted}})
	}
	poll := func(cursor connector.Cursor) connector.PollResult {
		t.Helper()
		res, err := h.Poll(context.Background(), "acme", "jira", watches, cursor)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// 1 is open now and done later. 2 is done already. 3 is canceled
	// later (Jira's Done category covers canceled too).
	issues["ACME-1"] = watchedIssue("ACME-1", "2026-12-01T10:00:00.000+0000", "indeterminate")
	issues["ACME-2"] = watchedIssue("ACME-2", "2026-12-01T10:00:00.000+0000", "done")
	issues["ACME-3"] = watchedIssue("ACME-3", "2026-12-01T10:00:00.000+0000", "new")
	first := poll(nil)
	if len(first.Events) != 1 || first.Events[0].Resource != "jira:ACME-2" || first.Events[0].Type != jira.EventCompleted {
		t.Fatalf("first poll = %+v", first.Events)
	}
	if searches != 1 {
		t.Errorf("%d searches for three issues", searches)
	}
	if again := poll(first.Cursor); len(again.Events) != 0 {
		t.Fatalf("again = %+v", again.Events)
	}

	issues["ACME-1"] = watchedIssue("ACME-1", "2026-12-03T10:00:00.000+0000", "done")
	issues["ACME-3"] = watchedIssue("ACME-3", "2026-12-03T11:00:00.000+0000", "done")
	second := poll(first.Cursor)
	got := map[string]bool{}
	for _, e := range second.Events {
		got[e.Resource] = true
	}
	if len(second.Events) != 2 || !got["jira:ACME-1"] || !got["jira:ACME-3"] {
		t.Fatalf("second poll = %+v", second.Events)
	}
	if third := poll(second.Cursor); len(third.Events) != 0 {
		t.Fatalf("third = %+v", third.Events)
	}
}

// TestPollCompletedMissingIssue: Jira refuses a search that names an issue
// it doesn't have. The other watched issues are still reported. Any other
// failure fails the poll, so the wait isn't lost.
func TestPollCompletedMissingIssue(t *testing.T) {
	keys := regexp.MustCompile(`"([A-Z]+-[0-9]+)"`)
	requests := 0
	status := http.StatusBadRequest
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rest/api/3/search/jql", func(w http.ResponseWriter, r *http.Request) {
		requests++
		var found []string
		for _, m := range keys.FindAllStringSubmatch(r.URL.Query().Get("jql"), -1) {
			if m[1] == "ACME-3" {
				w.WriteHeader(status)
				fmt.Fprint(w, `{"errorMessages":["An issue with key 'ACME-3' does not exist for field 'key'."],"errors":{}}`)
				return
			}
			found = append(found, watchedIssue(m[1], "2026-12-01T10:00:00.000+0000", "done"))
		}
		fmt.Fprintf(w, `{"issues":[%s],"isLast":true}`, strings.Join(found, ","))
	})
	h := setup(t, jira.Config{APIVersion: 3}, cloudCred, "api-token", mux)
	watches := []connector.Watch{}
	for _, key := range []string{"ACME-1", "ACME-2", "ACME-3", "ACME-4", "ACME-5"} {
		watches = append(watches, connector.Watch{ID: "jira:" + key, Resource: "jira:" + key, Events: []string{jira.EventCompleted}})
	}
	res, err := h.Poll(context.Background(), "acme", "jira", watches, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range res.Events {
		got = append(got, e.Resource)
	}
	if fmt.Sprint(got) != "[jira:ACME-1 jira:ACME-2 jira:ACME-4 jira:ACME-5]" {
		t.Fatalf("events = %v", got)
	}

	status = http.StatusForbidden
	requests = 0
	if _, err := h.Poll(context.Background(), "acme", "jira", watches, nil); err == nil || !strings.Contains(err.Error(), "403") || requests != 1 {
		t.Fatalf("denied search: got %d requests and error %v, want one request and a 403", requests, err)
	}

	status = http.StatusServiceUnavailable
	if _, err := h.Poll(context.Background(), "acme", "jira", watches, nil); connector.KindOf(err) != connector.ErrUnavailable {
		t.Fatalf("Jira down: %v", err)
	}
}
