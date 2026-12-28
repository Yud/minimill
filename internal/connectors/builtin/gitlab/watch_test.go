package gitlab_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/connectors/builtin/gitlab"
	"github.com/Yud/minimill/internal/contracts/connector"
)

var allEvents = []string{gitlab.EventPipeline, gitlab.EventReview, gitlab.EventMerged, gitlab.EventClosed, gitlab.EventConflicted}

const mrKey = "gitlab:" + repo + "!7"

// glMR is a merge request as the API returns it; status "" has no
// pipeline.
func glMR(state, sha, pipelineSHA, status string) map[string]any {
	m := map[string]any{"iid": 7, "title": "Add a button", "state": state, "sha": sha, "source_branch": "minimill/x",
		"author":  map[string]any{"username": "sam"},
		"web_url": "https://gitlab.com/" + repo + "/-/merge_requests/7"}
	if status != "" {
		m["head_pipeline"] = map[string]any{"id": 900, "sha": pipelineSHA, "status": status, "web_url": "https://gitlab.com/" + repo + "/-/pipelines/900"}
	}
	return m
}

func watch(events ...string) connector.Watch {
	return connector.Watch{ID: mrKey, Resource: mrKey, Events: events, Since: time.Now().Add(-time.Minute)}
}

func ids(evs []connector.Event) []string {
	out := []string{}
	for _, e := range evs {
		out = append(out, strings.TrimPrefix(e.ID, mrKey+":"))
	}
	return out
}

func payload(t *testing.T, e connector.Event) map[string]any {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestPollComparesSnapshots: each poll reports what changed since the
// cursor's snapshot, and only the events a watch asks for.
func TestPollComparesSnapshots(t *testing.T) {
	h, gl := setup(t)
	ctx := context.Background()
	var cursor connector.Cursor
	set := func(f func()) {
		gl.mu.Lock()
		defer gl.mu.Unlock()
		f()
	}
	poll := func(ws ...connector.Watch) []connector.Event {
		t.Helper()
		res, err := h.Poll(ctx, "acme", "gitlab", ws, cursor)
		if err != nil {
			t.Fatal(err)
		}
		cursor = res.Cursor
		return res.Events
	}

	// Running: nothing yet.
	set(func() { gl.mrs[7] = glMR("opened", "aaa1", "aaa1", "running") })
	if evs := poll(watch(allEvents...)); len(evs) != 0 {
		t.Fatalf("running: %v", ids(evs))
	}

	// A denied comments read must leave the previous snapshot available for retry.
	set(func() { gl.notesForbidden = true })
	_, err := h.Poll(ctx, "acme", "gitlab", []connector.Watch{watch(allEvents...)}, cursor)
	if connector.KindOf(err) != connector.ErrInvalidInput || !strings.Contains(err.Error(), "requires Work Item: Read") {
		t.Fatalf("forbidden notes: %v", err)
	}
	set(func() { gl.notesForbidden = false })

	// Failed, with the jobs that failed (not those allowed to).
	set(func() {
		gl.mrs[7] = glMR("opened", "aaa1", "aaa1", "failed")
		gl.jobs[900] = []map[string]any{{"id": 1, "name": "test"}, {"id": 2, "name": "lint", "allow_failure": true}}
	})
	evs := poll(watch(allEvents...))
	if got := ids(evs); !slices.Equal(got, []string{"pipeline:aaa1:failure"}) {
		t.Fatalf("failed: %v", got)
	}
	p := payload(t, evs[0])
	if p["conclusion"] != "failure" || fmt.Sprint(p["failed_checks"]) != "[test]" || p["number"] != float64(7) || p["repo"] != repo || p["key"] != mrKey {
		t.Fatalf("payload = %v", p)
	}
	if evs := poll(watch(allEvents...)); len(evs) != 0 {
		t.Fatalf("again: %v", ids(evs))
	}

	// A new commit whose pipeline hasn't started: the old pipeline
	// doesn't count for it.
	set(func() { gl.mrs[7] = glMR("opened", "bbb2", "aaa1", "failed") })
	if evs := poll(watch(allEvents...)); len(evs) != 0 {
		t.Fatalf("old pipeline: %v", ids(evs))
	}

	// A reviewer asks for changes, with a comment; another approves
	// without being a reviewer.
	set(func() {
		gl.mrs[7] = glMR("opened", "bbb2", "bbb2", "success")
		gl.reviewers[7] = []map[string]any{{"user": map[string]any{"username": "dana"}, "state": "requested_changes"}}
		gl.approvers[7] = []string{"lee"}
		gl.notes[7] = []map[string]any{
			{"id": 3, "body": "added 1 commit", "system": true, "author": map[string]any{"username": "dana"}},
			{"id": 2, "body": "Please add a test.", "author": map[string]any{"username": "dana"}},
		}
	})
	evs = poll(watch(allEvents...))
	if got := ids(evs); !slices.Equal(got, []string{"pipeline:bbb2:success", "review:1", "review:2"}) {
		t.Fatalf("reviews: %v", got)
	}
	if p := payload(t, evs[1]); p["state"] != "changes_requested" || p["author"] != "dana" || p["pr_author"] != "sam" || p["body"] != "Please add a test." {
		t.Fatalf("dana's = %v", p)
	}
	if p := payload(t, evs[2]); p["state"] != "approved" || p["author"] != "lee" {
		t.Fatalf("lee's = %v", p)
	}

	// Dana's next verdict gets an id of its own; a watch that doesn't
	// ask for reviews doesn't get it.
	set(func() { gl.reviewers[7][0]["state"] = "approved" })
	if evs := poll(watch(gitlab.EventPipeline)); len(evs) != 0 {
		t.Fatalf("unwanted: %v", ids(evs))
	}

	// Merged.
	set(func() { gl.mrs[7] = glMR("merged", "bbb2", "bbb2", "success") })
	if got := ids(poll(watch(allEvents...))); !slices.Equal(got, []string{"merged"}) {
		t.Fatalf("merged: %v", got)
	}

	// Gone: forgotten, not an error.
	set(func() { delete(gl.mrs, 7) })
	if evs := poll(watch(allEvents...)); len(evs) != 0 {
		t.Fatalf("gone: %v", ids(evs))
	}
	if strings.Contains(string(cursor), mrKey) {
		t.Fatalf("cursor = %s", cursor)
	}
}

// TestPollConflicted: a conflict is reported once per head and base
// commit; a status GitLab hasn't worked out keeps the last one;
// has_conflicts is the fallback; pr.get says whether it's conflicted.
func TestPollConflicted(t *testing.T) {
	h, gl := setup(t)
	ctx := context.Background()
	var cursor connector.Cursor
	set := func(f func()) {
		gl.mu.Lock()
		defer gl.mu.Unlock()
		f()
	}
	poll := func() []connector.Event {
		t.Helper()
		res, err := h.Poll(ctx, "acme", "gitlab", []connector.Watch{watch(allEvents...)}, cursor)
		if err != nil {
			t.Fatal(err)
		}
		cursor = res.Cursor
		return res.Events
	}
	conflicted := func(sha, status string, hasConflicts bool) map[string]any {
		m := glMR("opened", sha, sha, "running")
		m["detailed_merge_status"] = status
		m["has_conflicts"] = hasConflicts
		m["diff_refs"] = map[string]any{"base_sha": "base1"}
		return m
	}

	set(func() { gl.mrs[7] = conflicted("aaa1", "mergeable", false) })
	if evs := poll(); len(evs) != 0 {
		t.Fatalf("mergeable: %v", ids(evs))
	}
	set(func() { gl.mrs[7] = conflicted("aaa1", "conflict", true) })
	evs := poll()
	if got := ids(evs); !slices.Equal(got, []string{"conflict:aaa1:base1"}) || evs[0].Type != gitlab.EventConflicted {
		t.Fatalf("conflict: %v", got)
	}
	if p := payload(t, evs[0]); p["sha"] != "aaa1" || p["base_sha"] != "base1" {
		t.Fatalf("payload = %v", p)
	}
	// Not worked out yet, then the same conflict again: nothing.
	set(func() { gl.mrs[7] = conflicted("aaa1", "checking", false) })
	if evs := poll(); len(evs) != 0 {
		t.Fatalf("checking: %v", ids(evs))
	}
	set(func() { gl.mrs[7] = conflicted("aaa1", "conflict", true) })
	if evs := poll(); len(evs) != 0 {
		t.Fatalf("same conflict: %v", ids(evs))
	}
	// Resolved, then conflicting on a new commit, found by has_conflicts.
	set(func() { gl.mrs[7] = conflicted("bbb2", "mergeable", false) })
	poll()
	set(func() { gl.mrs[7] = conflicted("bbb2", "", true) })
	if got := ids(poll()); !slices.Equal(got, []string{"conflict:bbb2:base1"}) {
		t.Fatalf("fallback: %v", got)
	}

	raw, err := h.Read(ctx, "acme", "gitlab", gitlab.ReadMRGet, []byte(`{"repo":"`+repo+`","number":7}`))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["mergeable"] != "conflicting" {
		t.Fatalf("pr.get = %v", got)
	}
}

// TestFirstPollWithoutSince: a merge request linked with no time records
// its reviews without replaying them; a finished pipeline is reported.
func TestFirstPollWithoutSince(t *testing.T) {
	h, gl := setup(t)
	gl.mrs[7] = glMR("opened", "aaa1", "aaa1", "success")
	gl.reviewers[7] = []map[string]any{{"user": map[string]any{"username": "dana"}, "state": "reviewed"}}
	w := watch(allEvents...)
	w.Since = time.Time{}
	res, err := h.Poll(context.Background(), "acme", "gitlab", []connector.Watch{w}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(res.Events); !slices.Equal(got, []string{"pipeline:aaa1:success"}) {
		t.Fatalf("events: %v", got)
	}
}

func TestJobLogs(t *testing.T) {
	h, gl := setup(t)
	gl.pipelines["aaa1"] = 900
	gl.jobs[900] = []map[string]any{
		{"id": 1, "name": "test", "stage": "test", "status": "failed", "failure_reason": "script_failure", "web_url": "https://gitlab.com/j/1"},
		{"id": 2, "name": "deploy", "stage": "deploy", "status": "canceled"},
	}
	var long strings.Builder
	for i := range 200 {
		fmt.Fprintf(&long, "line %d\n", i)
	}
	gl.traces[1] = long.String()
	raw, err := h.Read(context.Background(), "acme", "gitlab", gitlab.ReadJobLogs, []byte(`{"repo":"`+repo+`","sha":"aaa1"}`))
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Failed []gitlab.FailedJob }
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Failed) != 2 {
		t.Fatalf("failed = %+v", out.Failed)
	}
	f := out.Failed[0]
	if f.Conclusion != "failure" || f.Summary != "stage test: script failure" || !strings.HasPrefix(f.Log, "line 50\n") || !strings.HasSuffix(f.Log, "line 199") {
		t.Fatalf("test job = %+v", f)
	}
	// Its log expired: the summary is left.
	if g := out.Failed[1]; g.Conclusion != "cancelled" || g.Log != "" || g.Summary != "stage deploy" {
		t.Fatalf("deploy job = %+v", g)
	}

	// No pipeline for the commit: nothing failed.
	raw, err = h.Read(context.Background(), "acme", "gitlab", gitlab.ReadJobLogs, []byte(`{"repo":"`+repo+`","sha":"bbb2"}`))
	if err != nil || !strings.Contains(string(raw), `"failed":[]`) {
		t.Fatalf("no pipeline: %s, %v", raw, err)
	}
}

func TestReviewComments(t *testing.T) {
	h, gl := setup(t)
	gl.mrs[7] = glMR("opened", "aaa1", "", "")
	author := func(u string) map[string]any { return map[string]any{"username": u} }
	gl.discussions = []map[string]any{
		{"notes": []map[string]any{{"id": 1, "body": "Looks close.", "author": author("dana")}}},
		{"notes": []map[string]any{{"id": 2, "body": "changed the description", "system": true, "author": author("ada")}}},
		{"notes": []map[string]any{
			{"id": 3, "type": "DiffNote", "body": "Off by one.", "author": author("dana"), "position": map[string]any{"new_path": "a.js", "new_line": 12}},
			{"id": 4, "type": "DiffNote", "body": "Fair.", "author": author("ada"), "position": map[string]any{"new_path": "a.js", "new_line": 12}},
		}},
		{"notes": []map[string]any{{"id": 5, "type": "DiffNote", "body": "Removed line?", "author": author("lee"), "position": map[string]any{"old_path": "b.js", "old_line": 3}}}},
		{"notes": []map[string]any{{"id": 6, "type": "DiffNote", "body": "Done.", "resolved": true, "author": author("lee"), "position": map[string]any{"new_path": "c.js", "new_line": 1}}}},
	}
	raw, err := h.Read(context.Background(), "acme", "gitlab", gitlab.ReadReviewComments, []byte(`{"repo":"`+repo+`","number":7}`))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Reviews  []map[string]any
		Comments []map[string]any
		Omitted  int
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Reviews) != 1 || out.Reviews[0]["body"] != "Looks close." {
		t.Fatalf("reviews = %v", out.Reviews)
	}
	if len(out.Comments) != 2 || out.Omitted != 2 { // lee is a guest: two notes left out
		t.Fatalf("comments = %v", out.Comments)
	}
	if c := out.Comments[0]; c["path"] != "a.js" || c["line"] != float64(12) || c["url"] != "https://gitlab.com/"+repo+"/-/merge_requests/7#note_3" {
		t.Fatalf("first = %v", c)
	}
}

// TestMRGet: a merge request as it is now, for workflows that check
// before they act; a pipeline on an older commit doesn't count.
func TestMRGet(t *testing.T) {
	h, gl := setup(t)
	gl.mu.Lock()
	gl.mrs[7] = glMR("opened", "aaa1", "aaa1", "failed")
	gl.jobs[900] = []map[string]any{{"id": 1, "name": "test", "stage": "test", "status": "failed"}}
	gl.reviewers[7] = []map[string]any{
		{"user": map[string]any{"username": "dana"}, "state": "requested_changes"},
		{"user": map[string]any{"username": "kim"}, "state": "unreviewed"},
	}
	gl.approvers[7] = []string{"lee"}
	gl.mu.Unlock()
	get := func() map[string]any {
		t.Helper()
		raw, err := h.Read(context.Background(), "acme", "gitlab", gitlab.ReadMRGet, []byte(`{"repo":"`+repo+`","number":7}`))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}
	if p := get(); p["state"] != "open" || p["author"] != "sam" || p["head_sha"] != "aaa1" || p["checks"] != "failure" || fmt.Sprint(p["failed_checks"]) != "[test]" {
		t.Fatalf("failed = %v", p)
	}
	// Each reviewer's verdict; someone not asked yet has none.
	if r := fmt.Sprint(get()["reviews"]); r != "map[dana:changes_requested lee:approved]" {
		t.Fatalf("reviews = %s", r)
	}
	gl.mu.Lock()
	gl.mrs[7] = glMR("merged", "bbb2", "aaa1", "failed")
	gl.mu.Unlock()
	if p := get(); p["state"] != "merged" || p["checks"] != "none" {
		t.Fatalf("merged = %v", p)
	}
}

// TestSecondRoundOfFeedback: a reviewer who already asked for changes
// writes again, with the same verdict: that is a new event, with the new
// note. GitLab's own notes and Minimill's don't count.
func TestSecondRoundOfFeedback(t *testing.T) {
	h, gl := setup(t)
	ctx := context.Background()
	author := map[string]any{"username": "dana"}
	gl.mrs[7] = glMR("opened", "aaa1", "", "")
	gl.reviewers[7] = []map[string]any{{"user": author, "state": "requested_changes"}}
	gl.notes[7] = []map[string]any{{"id": 1, "body": "First round.", "author": author}}
	res, err := h.Poll(ctx, "acme", "gitlab", []connector.Watch{watch(allEvents...)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	poll := func() []connector.Event {
		t.Helper()
		var err error
		if res, err = h.Poll(ctx, "acme", "gitlab", []connector.Watch{watch(allEvents...)}, res.Cursor); err != nil {
			t.Fatal(err)
		}
		return res.Events
	}
	if evs := poll(); len(evs) != 0 {
		t.Fatalf("nothing new: %v", ids(evs))
	}
	// New notes: GitLab's, Minimill's, and dana's second round.
	gl.mu.Lock()
	gl.notes[7] = append([]map[string]any{
		{"id": 4, "body": "Fixed it, please look again.", "author": author},
		{"id": 3, "body": "Pushed.\n\n" + gitlab.CommentMarker, "author": map[string]any{"username": "sam"}},
		{"id": 2, "body": "added 1 commit", "system": true, "author": author},
	}, gl.notes[7]...)
	gl.mu.Unlock()
	evs := poll()
	if len(evs) != 1 {
		t.Fatalf("second round: %v", ids(evs))
	}
	if p := payload(t, evs[0]); p["state"] != "changes_requested" || p["author"] != "dana" || p["body"] != "Fixed it, please look again." {
		t.Fatalf("payload = %v", p)
	}
	if evs := poll(); len(evs) != 0 {
		t.Fatalf("once: %v", ids(evs))
	}
	// Only GitLab's or Minimill's notes: nothing.
	gl.mu.Lock()
	gl.notes[7] = append([]map[string]any{
		{"id": 6, "body": "Done.\n\n" + gitlab.CommentMarker, "author": map[string]any{"username": "sam"}},
		{"id": 5, "body": "approved this merge request", "system": true, "author": author},
	}, gl.notes[7]...)
	gl.mu.Unlock()
	if evs := poll(); len(evs) != 0 {
		t.Fatalf("own notes: %v", ids(evs))
	}
}
