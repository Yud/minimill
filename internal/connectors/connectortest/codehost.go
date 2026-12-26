package connectortest

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/lib/schema"
)

// A shared test suite for connectors that implement code_host. A
// connector's test gives it a fake of the service that the suite can
// change (CodeHostFake) and ways to poll and act (CodeHostEnv), and lists
// the events it doesn't support yet. The suite runs a scenario for each
// event the connector does support and checks the payloads against the
// interface's schemas.

// PRSpec is a PR on the fake service.
type PRSpec struct {
	Title, Author, Head, Base string
	// SHA is the head commit.
	SHA string
	// State is open, merged or closed. Draft is for an open PR.
	State string
	Draft bool
	// ReviewRequested says someone asked the account the connector uses
	// to review the PR.
	ReviewRequested bool
}

// CodeHostFake is the fake service. Every change it takes must look like
// a change on the real one: the service's own clock moves forward.
type CodeHostFake interface {
	// AddPR opens a PR and returns its number. Empty fields get defaults:
	// open, head branch "feature", base "main", author "lee".
	AddPR(PRSpec) int
	// UpdatePR changes a PR.
	UpdatePR(number int, change func(*PRSpec))
	// AddReview adds a submitted review: state is approved,
	// changes_requested or commented.
	AddReview(number int, author, state string)
	// SetBranch moves a branch to a commit, with no CI run on it yet.
	SetBranch(branch, sha string)
	// SetChecks sets how CI went on a commit: pending, success or failure.
	// The checks named in failed are the ones that failed.
	SetChecks(sha, result string, failed ...string)
	// AddTag creates a tag.
	AddTag(name, sha string)
	// Comments are the bodies of the comments on a PR, oldest first.
	Comments(number int) []string
}

// CodeHostEnv is a connector and its fake, new for each scenario.
type CodeHostEnv struct {
	Fake CodeHostFake
	Poll func(watches []connector.Watch, cursor connector.Cursor) (connector.PollResult, error)
	Act  func(name string, input json.RawMessage) (json.RawMessage, error)
}

// CodeHost is the suite for one connector.
type CodeHost struct {
	Manifest connectorsdk.Manifest
	Setup    func(t *testing.T) CodeHostEnv
	// Repo is the repo the fake serves.
	Repo string
	// PRRef is the reference of a PR, the resource a review watch names.
	PRRef func(repo string, number int) string
	// Unsupported lists the interface events (pr.opened) and actions
	// (pr.comment) the connector doesn't have yet. The suite fails when
	// one listed is implemented, and when one that isn't listed is missing.
	Unsupported []string
}

// codeHostEvents are the events the suite covers.
var codeHostEvents = []string{
	"pr.opened", "pr.ready", "pr.updated", "pr.review_requested",
	"review.submitted", "branch.checks_completed", "tag.created",
}

// Run runs the suite.
func (s CodeHost) Run(t *testing.T) {
	impl := s.m(t).Implements[connector.CodeHost]
	scenarios := map[string]func(*testing.T, *codeHostRun){
		"pr.opened":               scenarioOpened,
		"pr.ready":                scenarioReady,
		"pr.updated":              scenarioUpdated,
		"pr.review_requested":     scenarioReviewRequested,
		"review.submitted":        scenarioReview,
		"branch.checks_completed": scenarioChecks,
		"tag.created":             scenarioTag,
	}
	var skipped []string
	check := func(name string, has bool) bool {
		listed := slices.Contains(s.Unsupported, name)
		switch {
		case has && listed:
			t.Errorf("%s is implemented: take it off Unsupported", name)
		case !has && !listed:
			t.Errorf("%s isn't implemented: add it to Unsupported, or implement it", name)
		}
		if !has {
			skipped = append(skipped, name)
		}
		return has
	}
	for _, name := range codeHostEvents {
		_, has := impl.Events[name]
		if !check(name, has) {
			continue
		}
		t.Run(name, func(t *testing.T) { scenarios[name](t, s.start(t)) })
	}
	_, hasComment := impl.Actions["pr.comment"]
	if check("pr.comment", hasComment) {
		t.Run("pr.comment", func(t *testing.T) { scenarioComment(t, s.start(t)) })
	}
	if len(skipped) > 0 {
		t.Logf("not supported yet: %s", strings.Join(skipped, ", "))
	}
}

// m is the manifest as Minimill reads it.
func (s CodeHost) m(t *testing.T) connector.Manifest {
	t.Helper()
	var m connector.Manifest
	if err := json.Unmarshal(MustJSON(s.Manifest), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (s CodeHost) start(t *testing.T) *codeHostRun {
	return &codeHostRun{CodeHost: s, m: s.m(t), env: s.Setup(t)}
}

// codeHostRun is one scenario: the fake and the cursors of its watches.
type codeHostRun struct {
	CodeHost
	m       connector.Manifest
	env     CodeHostEnv
	cursor  connector.Cursor
	watches []connector.Watch
}

// watch adds a watch of an interface event, with the repo, and the branch
// "main" for an event that takes one.
func (r *codeHostRun) watch(t *testing.T, event string) {
	t.Helper()
	own := r.m.Implements[connector.CodeHost].Events[event]
	def := r.m.Events[own]
	input := map[string]any{"repo": r.Repo}
	if connector.Interfaces[connector.CodeHost].Events[event].TakesBranch() {
		input["branch"] = "main"
	}
	w := connector.Watch{ID: event, Events: []string{own}}
	if def.Query != "" {
		w.Query, w.Input = def.Query, MustJSON(input)
	}
	r.watches = append(r.watches, w)
}

// watchPR watches one PR for an event.
func (r *codeHostRun) watchPR(event string, number int) {
	own := r.m.Implements[connector.CodeHost].Events[event]
	ref := r.PRRef(r.Repo, number)
	r.watches = append(r.watches, connector.Watch{ID: ref, Resource: ref, Events: []string{own}})
}

// poll polls the watches and returns the events, which must fit the
// interface's schema for their event, as the payloads of those it names.
func (r *codeHostRun) poll(t *testing.T) []map[string]any {
	t.Helper()
	res, err := r.env.Poll(r.watches, r.cursor)
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	r.cursor = res.Cursor
	var out []map[string]any
	for _, e := range res.Events {
		name := r.m.InterfaceEventOf(e.Type)
		_, ev, _ := connector.SplitInterface(name)
		def, ok := connector.Interfaces[connector.CodeHost].Events[ev]
		if !ok {
			t.Fatalf("event %s is no code_host event", e.Type)
		}
		if err := payloads.Validate(ev, def.PayloadSchema, e.Payload); err != nil {
			t.Fatalf("%s payload %s: %v", ev, e.Payload, err)
		}
		var p map[string]any
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatal(err)
		}
		p["_event"] = ev
		p["_id"] = e.ID
		out = append(out, p)
	}
	return out
}

// payloads are the interface's payload schemas, compiled once.
var payloads schema.Cache

// expect polls and checks the events are of the given kinds, in order, by
// their number (or tag, or sha for events about a branch).
func (r *codeHostRun) expect(t *testing.T, want ...string) []map[string]any {
	t.Helper()
	evs := r.poll(t)
	var got []string
	for _, e := range evs {
		got = append(got, fmt.Sprint(e["_event"]))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	return evs
}

func scenarioOpened(t *testing.T, r *codeHostRun) {
	f := r.env.Fake
	old := f.AddPR(PRSpec{Title: "Older", Head: "older"})
	f.AddPR(PRSpec{Title: "Closed long ago", State: "closed"})
	r.watch(t, "pr.opened")
	r.expect(t) // turning it on reports what's there: nothing
	r.expect(t)

	n := f.AddPR(PRSpec{Title: "Fix rounding", Head: "fix", Draft: true})
	evs := r.expect(t, "pr.opened")
	e := evs[0]
	if int(e["number"].(float64)) != n || e["state"] != "open" || e["draft"] != true || e["author"] != "lee" || e["branch"] != "fix" || e["base"] != "main" || e["title"] != "Fix rounding" {
		t.Errorf("payload = %v", e)
	}
	r.expect(t) // once

	// Opened and merged between two checks: still opened, now merged. A
	// PR opened and closed too. Several are reported oldest first.
	m := f.AddPR(PRSpec{Head: "quick"})
	f.UpdatePR(m, func(p *PRSpec) { p.State = "merged" })
	c := f.AddPR(PRSpec{Head: "nope"})
	f.UpdatePR(c, func(p *PRSpec) { p.State = "closed" })
	evs = r.expect(t, "pr.opened", "pr.opened")
	if int(evs[0]["number"].(float64)) != m || evs[0]["state"] != "merged" || int(evs[1]["number"].(float64)) != c || evs[1]["state"] != "closed" {
		t.Errorf("states = %v, %v", evs[0], evs[1])
	}
	r.expect(t)

	// A change to an older PR isn't an opening.
	f.UpdatePR(old, func(p *PRSpec) { p.State = "merged" })
	r.expect(t)
}

func scenarioReady(t *testing.T, r *codeHostRun) {
	f := r.env.Fake
	draft := f.AddPR(PRSpec{Head: "a", Draft: true})
	other := f.AddPR(PRSpec{Head: "b", Draft: true})
	f.UpdatePR(other, func(p *PRSpec) { p.Draft = false }) // before the trigger
	r.watch(t, "pr.ready")
	r.expect(t)

	f.UpdatePR(draft, func(p *PRSpec) { p.Draft = false })
	evs := r.expect(t, "pr.ready")
	if int(evs[0]["number"].(float64)) != draft || evs[0]["draft"] != false {
		t.Errorf("payload = %v", evs[0])
	}
	r.expect(t)
}

func scenarioUpdated(t *testing.T, r *codeHostRun) {
	f := r.env.Fake
	n := f.AddPR(PRSpec{Head: "a", SHA: "a1"})
	r.watch(t, "pr.updated")
	r.expect(t)

	// Several commits between two checks are one event, for the newest.
	f.UpdatePR(n, func(p *PRSpec) { p.SHA = "a2" })
	f.UpdatePR(n, func(p *PRSpec) { p.SHA = "a3" })
	evs := r.expect(t, "pr.updated")
	if evs[0]["sha"] != "a3" || evs[0]["previous_sha"] != "a1" || int(evs[0]["number"].(float64)) != n {
		t.Errorf("payload = %v", evs[0])
	}
	r.expect(t)

	// A new PR isn't an update.
	f.AddPR(PRSpec{Head: "b", SHA: "b1"})
	r.expect(t)
}

func scenarioReviewRequested(t *testing.T, r *codeHostRun) {
	f := r.env.Fake
	f.AddPR(PRSpec{Head: "a", ReviewRequested: true}) // before the trigger
	n := f.AddPR(PRSpec{Head: "b"})
	r.watch(t, "pr.review_requested")
	r.expect(t)

	f.UpdatePR(n, func(p *PRSpec) { p.ReviewRequested = true })
	evs := r.expect(t, "pr.review_requested")
	if int(evs[0]["number"].(float64)) != n {
		t.Errorf("payload = %v", evs[0])
	}
	r.expect(t)
}

func scenarioReview(t *testing.T, r *codeHostRun) {
	f := r.env.Fake
	n := f.AddPR(PRSpec{Head: "a"})
	f.AddReview(n, "dana", "commented") // before the watch
	r.watchPR("review.submitted", n)
	r.expect(t)

	// Approved, changes requested, and comments with no verdict.
	f.AddReview(n, "dana", "approved")
	evs := r.expect(t, "review.submitted")
	if evs[0]["state"] != "approved" || evs[0]["author"] != "dana" || evs[0]["pr_author"] != "lee" {
		t.Errorf("payload = %v", evs[0])
	}
	f.AddReview(n, "dana", "changes_requested")
	if evs = r.expect(t, "review.submitted"); evs[0]["state"] != "changes_requested" {
		t.Errorf("payload = %v", evs[0])
	}
	f.AddReview(n, "kim", "commented")
	if evs = r.expect(t, "review.submitted"); evs[0]["state"] != "commented" || evs[0]["author"] != "kim" {
		t.Errorf("payload = %v", evs[0])
	}
	r.expect(t)

	// One event per person per check.
	f.AddReview(n, "dana", "commented")
	f.AddReview(n, "dana", "approved")
	f.AddReview(n, "kim", "commented")
	f.AddReview(n, "kim", "commented")
	evs = r.expect(t, "review.submitted", "review.submitted")
	got := map[string]string{fmt.Sprint(evs[0]["author"]): fmt.Sprint(evs[0]["state"]), fmt.Sprint(evs[1]["author"]): fmt.Sprint(evs[1]["state"])}
	if got["dana"] != "approved" || got["kim"] != "commented" {
		t.Errorf("per person = %v", got)
	}
	r.expect(t)
}

func scenarioChecks(t *testing.T, r *codeHostRun) {
	f := r.env.Fake
	f.SetBranch("main", "a1")
	f.SetChecks("a1", "success")
	r.watch(t, "branch.checks_completed")
	r.expect(t) // already there

	f.SetBranch("main", "a2")
	r.expect(t) // no CI yet
	f.SetChecks("a2", "pending")
	r.expect(t)
	f.SetChecks("a2", "failure", "test (ubuntu)")
	evs := r.expect(t, "branch.checks_completed")
	failed, _ := evs[0]["failed_checks"].([]any)
	if evs[0]["sha"] != "a2" || evs[0]["branch"] != "main" || evs[0]["conclusion"] != "failure" || evs[0]["repo"] != r.Repo || len(failed) != 1 || failed[0] != "test (ubuntu)" {
		t.Errorf("payload = %v", evs[0])
	}
	r.expect(t)

	f.SetBranch("main", "a3")
	f.SetChecks("a3", "success")
	evs = r.expect(t, "branch.checks_completed")
	if evs[0]["sha"] != "a3" || evs[0]["conclusion"] != "success" {
		t.Errorf("payload = %v", evs[0])
	}
	r.expect(t)
}

func scenarioTag(t *testing.T, r *codeHostRun) {
	f := r.env.Fake
	f.AddTag("v1.0.0", "a1")
	r.watch(t, "tag.created")
	r.expect(t)

	f.AddTag("v1.1.0", "a2")
	evs := r.expect(t, "tag.created")
	if evs[0]["tag"] != "v1.1.0" || evs[0]["sha"] != "a2" || evs[0]["repo"] != r.Repo {
		t.Errorf("payload = %v", evs[0])
	}
	r.expect(t)
}

func scenarioComment(t *testing.T, r *codeHostRun) {
	n := r.env.Fake.AddPR(PRSpec{Head: "a"})
	// The action under the connector's own name.
	out, err := r.env.Act(r.m.Implements[connector.CodeHost].Actions["pr.comment"], MustJSON(map[string]any{"repo": r.Repo, "number": n, "body": "Looks good."}))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(out, &got); err != nil || got.URL == "" {
		t.Fatalf("output %s: %v", out, err)
	}
	if c := r.env.Fake.Comments(n); !slices.Equal(c, []string{"Looks good."}) {
		t.Errorf("comments = %v", c)
	}
}
