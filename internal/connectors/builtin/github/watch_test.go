package github_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/connectors/builtin/github"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// ghPR is a PR as GitHub's GraphQL returns it: its state, head commit, CI
// state and failed checks, and reviews (id and state).
func ghPR(n int, state, sha, ci string, failed []string, reviews ...[2]any) map[string]any {
	var contexts []map[string]any
	for _, f := range failed {
		contexts = append(contexts, map[string]any{"__typename": "CheckRun", "name": f, "conclusion": "FAILURE"})
	}
	contexts = append(contexts, map[string]any{"__typename": "CheckRun", "name": "lint", "conclusion": "SUCCESS"})
	var rollup any
	if ci != "" {
		rollup = map[string]any{"state": ci, "contexts": map[string]any{"nodes": contexts}}
	}
	var rs []map[string]any
	for _, r := range reviews {
		rs = append(rs, map[string]any{"databaseId": r[0], "state": r[1], "body": "Please add a test.", "url": "https://github.com/r", "author": map[string]any{"login": "dana"}})
	}
	return map[string]any{
		"number": n, "url": "https://github.com/acme/billing/pull/" + itoa(n), "title": "Fix rounding", "state": state,
		"author":      map[string]any{"login": "lee"},
		"headRefName": "minimill/x", "headRefOid": sha,
		"reviews": map[string]any{"nodes": rs},
		"commits": map[string]any{"nodes": []map[string]any{{"commit": map[string]any{"oid": sha, "statusCheckRollup": rollup}}}},
	}
}

var allPREvents = []string{github.EventChecks, github.EventReview, github.EventMerged, github.EventClosed, github.EventConflicted}

func watchPR(ref string, events ...string) connector.Watch {
	return connector.Watch{ID: ref, Resource: ref, Events: events}
}

// ids are the events' ids, without the PR's reference.
func ids(evs []connector.Event) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.ID)
	}
	return out
}

func TestPollComparesSnapshots(t *testing.T) {
	h, gh := setup(t)
	ctx := context.Background()
	const ref = "github:acme/billing#481"
	set := func(p map[string]any) {
		gh.mu.Lock()
		gh.prs["acme/billing#481"] = p
		gh.mu.Unlock()
	}
	var cursor connector.Cursor
	poll := func(ws ...connector.Watch) []connector.Event {
		t.Helper()
		res, err := h.Poll(ctx, "acme", "github", ws, cursor)
		if err != nil {
			t.Fatal(err)
		}
		cursor = res.Cursor
		return res.Events
	}
	w := watchPR(ref, allPREvents...)

	// First sight: CI is running and a review exists: nothing to report,
	// the review is only recorded.
	set(ghPR(481, "OPEN", "a1", "PENDING", nil, [2]any{1, "COMMENTED"}))
	if evs := poll(w); len(evs) != 0 {
		t.Fatalf("first poll: %v", ids(evs))
	}

	// CI fails and a reviewer asks for changes.
	set(ghPR(481, "OPEN", "a1", "FAILURE", []string{"test (ubuntu)"}, [2]any{1, "COMMENTED"}, [2]any{2, "CHANGES_REQUESTED"}))
	evs := poll(w)
	if got := ids(evs); !slices.Equal(got, []string{ref + ":checks:a1:failure", ref + ":review:2"}) {
		t.Fatalf("second poll: %v", got)
	}
	var checks struct {
		Key, Conclusion, SHA, URL string
		Failed                    []string `json:"failed_checks"`
		Number                    int
	}
	_ = json.Unmarshal(evs[0].Payload, &checks)
	if checks.Key != ref || checks.Conclusion != "failure" || checks.SHA != "a1" || checks.Number != 481 || !slices.Equal(checks.Failed, []string{"test (ubuntu)"}) {
		t.Fatalf("checks payload: %s", evs[0].Payload)
	}
	if evs[0].Resource != ref || !slices.Equal(evs[0].Links, []string{ref}) || evs[0].Type != github.EventChecks {
		t.Fatalf("checks event: %+v", evs[0])
	}
	var review struct {
		State, Author string
		PRAuthor      string `json:"pr_author"`
	}
	_ = json.Unmarshal(evs[1].Payload, &review)
	if review.State != "changes_requested" || review.Author != "dana" || review.PRAuthor != "lee" {
		t.Fatalf("review payload: %s", evs[1].Payload)
	}

	// Nothing changed: nothing new, from the same cursor.
	if evs := poll(w); len(evs) != 0 {
		t.Fatalf("unchanged: %v", ids(evs))
	}

	// A review started with line comments is pending, with its final id,
	// and Minimill's own account sees it when it's the author: nothing yet.
	// Submitted, the same id is reported.
	set(ghPR(481, "OPEN", "a1", "FAILURE", []string{"test (ubuntu)"}, [2]any{1, "COMMENTED"}, [2]any{2, "CHANGES_REQUESTED"}, [2]any{3, "PENDING"}))
	if evs := poll(w); len(evs) != 0 {
		t.Fatalf("pending review: %v", ids(evs))
	}
	set(ghPR(481, "OPEN", "a1", "FAILURE", []string{"test (ubuntu)"}, [2]any{1, "COMMENTED"}, [2]any{2, "CHANGES_REQUESTED"}, [2]any{3, "COMMENTED"}))
	if got := ids(poll(w)); !slices.Equal(got, []string{ref + ":review:3"}) {
		t.Fatalf("submitted review: %v", got)
	}

	// A fix is pushed and passes; then the PR is merged.
	set(ghPR(481, "OPEN", "b2", "SUCCESS", nil, [2]any{1, "COMMENTED"}, [2]any{2, "CHANGES_REQUESTED"}))
	if got := ids(poll(w)); !slices.Equal(got, []string{ref + ":checks:b2:success"}) {
		t.Fatalf("after the fix: %v", got)
	}
	set(ghPR(481, "MERGED", "b2", "SUCCESS", nil))
	if got := ids(poll(w)); !slices.Equal(got, []string{ref + ":merged"}) {
		t.Fatalf("merged: %v", got)
	}
}

// TestFirstPollReportsReviewsSinceTheLink: on a PR's first poll, the
// reviews submitted after it was linked (the watch's Since) are reported,
// so one in the minute before the first poll isn't lost; older ones are
// only recorded, so a PR linked late doesn't replay them.
func TestFirstPollReportsReviewsSinceTheLink(t *testing.T) {
	h, gh := setup(t)
	const ref = "github:acme/billing#481"
	linked := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	p := ghPR(481, "OPEN", "a1", "PENDING", nil, [2]any{1, "APPROVED"}, [2]any{2, "COMMENTED"}, [2]any{3, "PENDING"})
	for i, at := range []string{"2026-12-01T09:00:00Z", "2026-12-04T10:00:20Z", ""} {
		p["reviews"].(map[string]any)["nodes"].([]map[string]any)[i]["submittedAt"] = at
	}
	gh.mu.Lock()
	gh.prs["acme/billing#481"] = p
	gh.mu.Unlock()
	w := watchPR(ref, allPREvents...)
	w.Since = linked
	res, err := h.Poll(context.Background(), "acme", "github", []connector.Watch{w}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(res.Events); !slices.Equal(got, []string{ref + ":review:2"}) {
		t.Fatalf("first poll since the link: %v", got)
	}
	// Without Since, the first poll only records, as before.
	res, err = h.Poll(context.Background(), "acme", "github", []connector.Watch{watchPR(ref, allPREvents...)}, nil)
	if err != nil || len(res.Events) != 0 {
		t.Fatalf("first poll without since: %v, %v", ids(res.Events), err)
	}
}

func TestPollManyPRsInOneQuery(t *testing.T) {
	h, gh := setup(t)
	gh.mu.Lock()
	// Already passed when first seen: reported. Its review isn't.
	gh.prs["acme/billing#482"] = ghPR(482, "OPEN", "c3", "SUCCESS", nil, [2]any{7, "APPROVED"})
	gh.prs["acme/billing#483"] = ghPR(483, "CLOSED", "d4", "", nil)
	gh.mu.Unlock()
	res, err := h.Poll(context.Background(), "acme", "github", []connector.Watch{
		watchPR("github:acme/billing#482", github.EventChecks),
		watchPR("github:acme/billing#483", github.EventClosed),
		watchPR("github:acme/billing#999", allPREvents...), // gone
		{ID: "issues.assigned", Query: "issues.assigned"},  // not a PR: ignored
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(res.Events); !slices.Equal(got, []string{"github:acme/billing#482:checks:c3:success", "github:acme/billing#483:closed"}) {
		t.Fatalf("events: %v", got)
	}
	var c struct {
		PRs map[string]json.RawMessage `json:"prs"`
	}
	_ = json.Unmarshal(res.Cursor, &c)
	if len(c.PRs) != 2 || c.PRs["github:acme/billing#999"] != nil {
		t.Fatalf("cursor: %s", res.Cursor)
	}
	gh.mu.Lock()
	defer gh.mu.Unlock()
	if gh.queries != 1 {
		t.Fatalf("%d queries, want 1", gh.queries)
	}
}

func TestManifestDeclaresPREvents(t *testing.T) {
	m := github.New().Manifest()
	for _, typ := range allPREvents {
		ev, ok := m.Events[typ]
		if !ok || ev.Resource != "pr" || ev.Query != "" || len(ev.Example) == 0 || len(ev.PayloadSchema) == 0 {
			t.Errorf("%s: %+v", typ, ev)
		}
		var ex map[string]any
		if err := json.Unmarshal(ev.Example, &ex); err != nil || ex["key"] == nil {
			t.Errorf("%s example: %s", typ, ev.Example)
		}
	}
	if !slices.Contains(m.Capabilities, "poll") {
		t.Error("no poll capability")
	}
}

func TestChecksLogs(t *testing.T) {
	h, _ := setup(t)
	raw, err := h.Read(context.Background(), "acme", "github", github.ReadChecksLogs, json.RawMessage(`{"repo": "acme/billing", "sha": "a1b2c3d4"}`))
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Failed []github.FailedCheck }
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Failed) != 3 {
		t.Fatalf("failed = %+v", out.Failed)
	}
	// The end of the job's log: its last lines, ending with the failure.
	log := out.Failed[0].Log
	if out.Failed[0].Name != "test (ubuntu)" || !strings.HasSuffix(log, "FAIL: TestRounding") || strings.Contains(log, "line 250\n") || !strings.Contains(log, "line 400") {
		t.Fatalf("job log: %q…", log[:min(len(log), 80)])
	}
	// Not from Actions: its summary; an expired log: none.
	if out.Failed[1].Name != "coverage" || out.Failed[1].Summary != "Coverage\nTimed out" || out.Failed[1].Log != "" {
		t.Fatalf("codecov: %+v", out.Failed[1])
	}
	if out.Failed[2].Name != "old" || out.Failed[2].Log != "" {
		t.Fatalf("expired: %+v", out.Failed[2])
	}
	if _, err := h.Read(context.Background(), "acme", "github", github.ReadChecksLogs, json.RawMessage(`{"repo": "acme/billing", "sha": "; rm"}`)); connector.KindOf(err) != connector.ErrInvalidInput {
		t.Fatalf("bad sha: %v", err)
	}
}

func TestReviewComments(t *testing.T) {
	h, _ := setup(t)
	raw, err := h.Read(context.Background(), "acme", "github", github.ReadReviewComments, json.RawMessage(`{"repo": "acme/billing", "number": 481}`))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Reviews  []map[string]any
		Comments []map[string]any
		Omitted  int
	}
	_ = json.Unmarshal(raw, &out)
	// Plain comments come after the reviews; Minimill's own is skipped.
	if len(out.Reviews) != 2 || out.Reviews[0]["state"] != "changes_requested" || out.Reviews[1]["body"] != "Also rename it." ||
		len(out.Comments) != 1 || out.Comments[0]["line"] != float64(12) || out.Omitted != 2 { // lee can only read
		t.Fatalf("out = %s", raw)
	}
}

// TestPRGet: a PR as it is now, for workflows that check before they act.
func TestPRGet(t *testing.T) {
	h, gh := setup(t)
	gh.mu.Lock()
	// dana asked for changes, commented, then approved; a comment after
	// asking still asks.
	gh.prs["acme/billing#481"] = ghPR(481, "OPEN", "a1b2", "FAILURE", []string{"test"}, [2]any{1, "CHANGES_REQUESTED"}, [2]any{2, "COMMENTED"})
	gh.prs["acme/billing#482"] = ghPR(482, "MERGED", "c3d4", "", nil)
	gh.mu.Unlock()
	get := func(n int) map[string]any {
		t.Helper()
		raw, err := h.Read(context.Background(), "acme", "github", github.ReadPRGet, json.RawMessage(`{"repo": "acme/billing", "number": `+itoa(n)+`}`))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}
	if p := get(481); p["state"] != "open" || p["author"] != "lee" || p["head_sha"] != "a1b2" || p["checks"] != "failure" || len(p["failed_checks"].([]any)) != 1 {
		t.Fatalf("481 = %v", p)
	}
	if r := fmt.Sprint(get(481)["reviews"]); r != "map[dana:changes_requested]" {
		t.Fatalf("481 reviews = %s", r)
	}
	gh.mu.Lock()
	gh.prs["acme/billing#481"] = ghPR(481, "OPEN", "a1b2", "", nil, [2]any{1, "CHANGES_REQUESTED"}, [2]any{2, "APPROVED"}, [2]any{3, "PENDING"})
	gh.mu.Unlock()
	if r := fmt.Sprint(get(481)["reviews"]); r != "map[dana:approved]" {
		t.Fatalf("481 reviews after approving = %s", r)
	}
	if p := get(482); p["state"] != "merged" || p["checks"] != "none" || fmt.Sprint(p["reviews"]) != "map[]" {
		t.Fatalf("482 = %v", p)
	}
	if _, err := h.Read(context.Background(), "acme", "github", github.ReadPRGet, json.RawMessage(`{"repo": "acme/billing", "number": 9}`)); connector.KindOf(err) != connector.ErrNotFound {
		t.Fatalf("no such PR: %v", err)
	}
}

func TestPollReportsBranchUpdates(t *testing.T) {
	t.Run("a branch", func(t *testing.T) { pollBranch(t, `{"repo": "acme/billing", "branch": "main"}`) })
	t.Run("the default branch", func(t *testing.T) { pollBranch(t, `{"repo": "acme/billing"}`) })
}

// pollBranch polls a watch on acme/billing's main as it moves.
func pollBranch(t *testing.T, input string) {
	h, gh := setup(t)
	w := connector.Watch{ID: "branch.head#1", Query: github.QueryBranch, Input: json.RawMessage(input), Events: []string{github.EventBranchUpdated}}
	var cursor connector.Cursor
	poll := func(sha string) []connector.Event {
		t.Helper()
		gh.mu.Lock()
		gh.branches["main"] = sha
		gh.mu.Unlock()
		res, err := h.Poll(context.Background(), "acme", "github", []connector.Watch{w}, cursor)
		if err != nil {
			t.Fatal(err)
		}
		cursor = res.Cursor
		return res.Events
	}
	if evs := poll("a1"); len(evs) != 0 {
		t.Fatalf("the first poll only records: %v", ids(evs))
	}
	if evs := poll("a1"); len(evs) != 0 {
		t.Fatalf("no new commit: %v", ids(evs))
	}
	// Several commits between two polls are one event, for the newest.
	evs := poll("a4")
	if len(evs) != 1 || evs[0].ID != "acme/billing:main:a4" || evs[0].Type != github.EventBranchUpdated || !slices.Equal(evs[0].Watches, []string{w.ID}) {
		t.Fatalf("got %+v", evs)
	}
	var p map[string]any
	if err := json.Unmarshal(evs[0].Payload, &p); err != nil || p["sha"] != "a4" || p["previous_sha"] != "a1" || p["branch"] != "main" || p["repo"] != "acme/billing" || p["url"] != "https://github.com/acme/billing/commit/a4" {
		t.Fatalf("payload %s", evs[0].Payload)
	}
	if evs := poll("a4"); len(evs) != 0 {
		t.Fatalf("reported twice: %v", ids(evs))
	}
}

func TestPollReportsConflicts(t *testing.T) {
	h, gh := setup(t)
	const ref = "github:acme/billing#481"
	var cursor connector.Cursor
	poll := func(mergeable, sha, base string) []string {
		t.Helper()
		p := ghPR(481, "OPEN", sha, "", nil)
		p["mergeable"], p["baseRefOid"] = mergeable, base
		gh.mu.Lock()
		gh.prs["acme/billing#481"] = p
		gh.mu.Unlock()
		res, err := h.Poll(context.Background(), "acme", "github", []connector.Watch{watchPR(ref, github.EventConflicted)}, cursor)
		if err != nil {
			t.Fatal(err)
		}
		cursor = res.Cursor
		return ids(res.Events)
	}
	want := func(got []string, ids ...string) {
		t.Helper()
		if !slices.Equal(got, ids) {
			t.Fatalf("got %v, want %v", got, ids)
		}
	}
	// Already conflicting when first seen: reported.
	want(poll("CONFLICTING", "a1", "b1"), ref+":conflict:a1:b1")
	want(poll("CONFLICTING", "a1", "b1")) // the same conflict, once
	want(poll("UNKNOWN", "a1", "b1"))     // unknown keeps the last value
	want(poll("CONFLICTING", "a1", "b1"))
	want(poll("MERGEABLE", "a1", "b1"))
	want(poll("CONFLICTING", "a1", "b1"), ref+":conflict:a1:b1") // came back
	want(poll("CONFLICTING", "a1", "b2"), ref+":conflict:a1:b2") // the base moved
	want(poll("CONFLICTING", "a2", "b2"), ref+":conflict:a2:b2") // a new commit
}

// TestPlainCommentsAreFeedback: a comment in the PR's conversation is
// reported like a review with no verdict, and one with Minimill's marker
// is not.
func TestPlainCommentsAreFeedback(t *testing.T) {
	h, gh := setup(t)
	ctx := context.Background()
	const ref = "github:acme/billing#481"
	set := func(comments ...map[string]any) {
		p := ghPR(481, "OPEN", "a1", "SUCCESS", nil)
		p["comments"] = map[string]any{"nodes": comments}
		gh.mu.Lock()
		gh.prs["acme/billing#481"] = p
		gh.mu.Unlock()
	}
	comment := func(id int, body string) map[string]any {
		return map[string]any{"databaseId": id, "body": body, "url": "https://github.com/c", "author": map[string]any{"login": "kim"}, "createdAt": "2026-01-01T00:00:00Z"}
	}
	var cursor connector.Cursor
	poll := func() []connector.Event {
		t.Helper()
		res, err := h.Poll(ctx, "acme", "github", []connector.Watch{watchPR(ref, github.EventReview)}, cursor)
		if err != nil {
			t.Fatal(err)
		}
		cursor = res.Cursor
		return res.Events
	}
	set(comment(1, "old"))
	poll()
	set(comment(1, "old"), comment(2, "Please rename this."), comment(3, "Done.\n\n"+github.CommentMarker))
	evs := poll()
	if got := ids(evs); !slices.Equal(got, []string{ref + ":comment:2"}) {
		t.Fatalf("comments: %v", got)
	}
	if !strings.Contains(string(evs[0].Payload), `"state":"commented"`) || !strings.Contains(string(evs[0].Payload), `"author":"kim"`) {
		t.Fatalf("payload: %s", evs[0].Payload)
	}
	if evs := poll(); len(evs) != 0 {
		t.Fatalf("unchanged: %v", ids(evs))
	}
}
