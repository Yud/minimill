package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/contracts/store"
	"github.com/Yud/minimill/internal/core"
)

// jiraEvents are the events the fake jira declares: two reported by the
// issues.assigned query, one only by resource watches.
var jiraEvents = map[string]connector.EventDef{
	"jira.issue.assigned": {Query: "issues.assigned"},
	"jira.issue.changed":  {Query: "issues.assigned"},
	"jira.issue.closed":   {},
}

const pollerTriggers = `
- { id: trg_pick, workflow: pick, project: app, on: { event: jira.issue.assigned }, work_item: { key: "{{ event.payload.key }}", create: true }, inputs: { ticket: x } }
- { id: trg_off, enabled: false, workflow: note, project: app, on: { event: jira.issue.changed }, inputs: { ticket: x } }
- { id: trg_closed, workflow: note, project: app, on: { event: jira.issue.closed }, inputs: { ticket: x } }
`

// newPollerEnv sets up the router env with a jira that declares events,
// configured both in your home folder and, nearer the project, in work/.
func newPollerEnv(t *testing.T, every time.Duration, poll func(n int, cursor connector.Cursor) (connector.PollResult, error)) *env {
	t.Helper()
	n := 0
	return newEnvWith(t, map[string]string{
		"work/app/.minimill/workflows/pick/workflow.yaml": fmt.Sprintf(echoWorkflow, "pick", "true"),
		"work/app/.minimill/workflows/note/workflow.yaml": fmt.Sprintf(echoWorkflow, "note", "true"),
		".minimill/triggers.yaml":                         pollerTriggers,
		".minimill.yaml":                                  "connectors:\n  jira:\n    config: { base_url: \"https://outer.atlassian.net\" }\n",
	}, false, func(e *env) {
		e.pollEvery = every
		e.conns.events = jiraEvents
		e.conns.pollFn = func(_ base.Scope, _ []connector.Watch, cursor connector.Cursor) (connector.PollResult, error) {
			n++
			return poll(n, cursor)
		}
	})
}

// waitPolls waits until the fake has been polled n times.
func (e *env) waitPolls(n int) []fakePoll {
	e.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ps := e.conns.pollsSoFar(); len(ps) >= n {
			return ps
		}
	}
	e.t.Fatalf("polled %d time(s), want %d", len(e.conns.pollsSoFar()), n)
	return nil
}

// storedCursor waits until the scope's stored cursor is want.
func (e *env) storedCursor(want string) {
	e.t.Helper()
	var got json.RawMessage
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		got, _ = e.st.ReadModel().Cursor(context.Background(), core.EventScope(e.scope(), "jira"), "poll")
		if string(got) == want {
			return
		}
	}
	e.t.Fatalf("stored cursor = %s, want %s", got, want)
}

// status waits until the poller reports a poll of the scope, and returns it.
func (e *env) status(cond func(core.PollStatus) bool) core.PollStatus {
	e.t.Helper()
	var last []core.PollStatus
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		last = e.core.PollStatuses()
		if len(last) == 1 && cond(last[0]) {
			return last[0]
		}
	}
	e.t.Fatalf("poll status = %+v", last)
	return core.PollStatus{}
}

func TestPollerPollsWhatTriggersNeed(t *testing.T) {
	t.Parallel()
	e := newPollerEnv(t, time.Hour, func(n int, _ connector.Cursor) (connector.PollResult, error) {
		if n == 1 {
			return connector.PollResult{Events: []connector.Event{assigned("ev1", "ACME-1")}, Cursor: connector.Cursor(`{"n":1}`)}, nil
		}
		return connector.PollResult{Cursor: connector.Cursor(fmt.Sprintf(`{"n":%d}`, n))}, nil
	})
	// The first poll comes at start: in the nearest folder config that
	// configures jira, with one watch for the query both trigger events
	// come from. The trigger that's off is watched too; the event no query
	// reports isn't.
	first := e.waitPolls(1)[0]
	if want := base.Scope(filepath.Join(e.home, "work")); first.Scope != want {
		t.Fatalf("polled %s, want %s", first.Scope, want)
	}
	watches, _ := json.Marshal(first.Watches)
	if string(watches) != `[{"id":"issues.assigned","query":"issues.assigned","events":["jira.issue.assigned","jira.issue.changed"]}]` {
		t.Fatalf("watches = %s", watches)
	}
	if first.Cursor != "" {
		t.Fatalf("first cursor = %q, want none", first.Cursor)
	}
	if d := e.decisions("ev1", 1)["trg_pick"]; d.Outcome != store.DecisionStarted {
		t.Fatalf("decision = %+v", d)
	}
	st := e.status(func(s core.PollStatus) bool { return !s.LastPoll.IsZero() })
	if st.Connector != "jira" || st.Failures != 0 || st.Every != time.Hour || st.NextPoll.Before(time.Now().Add(50*time.Minute)) {
		t.Fatalf("status = %+v", st)
	}

	// Polling now, before its turn, passes the cursor the last poll left.
	e.core.PollNow("jira")
	if c := e.waitPolls(2)[1].Cursor; c != `{"n":1}` {
		t.Fatalf("second cursor = %q", c)
	}
	// After a restart, polling resumes from the stored cursor. The poll
	// is seen before its cursor is stored, so wait for that first.
	e.storedCursor(`{"n":2}`)
	e.core.Shutdown(time.Second)
	e.start()
	if c := e.waitPolls(3)[2].Cursor; c != `{"n":2}` {
		t.Fatalf("cursor after restart = %q", c)
	}
}

func TestPollerBacksOff(t *testing.T) {
	t.Parallel()
	e := newPollerEnv(t, time.Hour, func(n int, _ connector.Cursor) (connector.PollResult, error) {
		switch n {
		case 1:
			return connector.PollResult{}, errors.New("jira is down")
		case 2:
			return connector.PollResult{}, &connector.Error{Kind: connector.ErrRateLimited, Message: "slow down", RetryAfter: 5 * time.Hour}
		}
		return connector.PollResult{Cursor: connector.Cursor(`{}`)}, nil
	})
	st := e.status(func(s core.PollStatus) bool { return s.Failures == 1 })
	if !strings.Contains(st.LastError, "jira is down") || st.NextPoll.Before(time.Now().Add(50*time.Minute)) {
		t.Fatalf("after a failure: %+v", st)
	}
	e.core.PollNow("")
	st = e.status(func(s core.PollStatus) bool { return s.Failures == 2 })
	if st.NextPoll.Before(time.Now().Add(4 * time.Hour)) {
		t.Fatalf("retry_after not waited for: %+v", st)
	}
	e.core.PollNow("jira")
	st = e.status(func(s core.PollStatus) bool { return s.Failures == 0 && s.LastError == "" })
	if len(e.conns.pollsSoFar()) != 3 {
		t.Fatalf("polls = %d", len(e.conns.pollsSoFar()))
	}
}

// A folder config's poll_every sets its scope's interval.
func TestPollerFollowsPollEvery(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, map[string]string{
		"work/app/.minimill/workflows/pick/workflow.yaml": fmt.Sprintf(echoWorkflow, "pick", "true"),
		".minimill/triggers.yaml":                         "- { workflow: pick, project: app, on: { event: jira.issue.assigned }, work_item: { key: k }, inputs: { ticket: x } }\n",
		"work/.minimill.yaml":                             "connectors:\n  jira:\n    config: { base_url: \"https://example.atlassian.net\" }\n    poll_every: 3h\n",
	}, false, func(e *env) {
		e.pollEvery = time.Minute
		e.conns.events = jiraEvents
	})
	st := e.status(func(s core.PollStatus) bool { return !s.LastPoll.IsZero() })
	if st.Every != 3*time.Hour || st.EverySeconds != 3*3600 || st.NextPoll.Before(time.Now().Add(2*time.Hour)) {
		t.Fatalf("status = %+v", st)
	}
}

// Projects that log in to the same account (each set up with the same
// token, as the GUI does per project) are polled once together; one with
// another token is polled on its own. Each scope gets the events, its own
// cursor and status, and its triggers decide.
func TestPollerPollsAnAccountOnce(t *testing.T) {
	t.Parallel()
	jira := func(ref string) string {
		return "connectors:\n  jira:\n    config: { base_url: \"https://acme.atlassian.net\" }\n    credential: { kind: token, ref: \"" + ref + "\" }\n"
	}
	trig := func(id, project string) string {
		return "- { id: " + id + ", workflow: pick, project: " + project + ", on: { event: jira.issue.assigned }, work_item: { key: \"{{ event.payload.key }}\", create: true }, inputs: { ticket: x } }\n"
	}
	var mu sync.Mutex
	polled := map[base.Scope]int{}
	files := map[string]string{
		".minimill/projects.yaml":      "- { path: ~/work/app }\n- { path: ~/work/app2 }\n- { path: ~/work/app3 }\n",
		".minimill/triggers.yaml":      trig("trg_a", "app") + trig("trg_b", "app2") + trig("trg_c", "app3"),
		".minimill/projects/app.yaml":  jira("env://MM_JIRA"),
		".minimill/projects/app2.yaml": jira("env://MM_JIRA"),
		".minimill/projects/app3.yaml": jira("env://MM_OTHER"),
	}
	for _, p := range []string{"app", "app2", "app3"} {
		files["work/"+p+"/.git/HEAD"] = "ref: refs/heads/main\n"
		files["work/"+p+"/.minimill/workflows/pick/workflow.yaml"] = fmt.Sprintf(echoWorkflow, "pick", "true")
	}
	e := newEnvWith(t, files, false, func(e *env) {
		e.pollEvery = time.Hour
		e.conns.events = jiraEvents
		e.conns.pollFn = func(scope base.Scope, _ []connector.Watch, _ connector.Cursor) (connector.PollResult, error) {
			mu.Lock()
			polled[scope]++
			mu.Unlock()
			return connector.PollResult{Events: []connector.Event{assigned("ev1", "ACME-1")}, Cursor: connector.Cursor(`{"n":1}`)}, nil
		}
	})
	scope := func(p string) base.Scope { return base.Scope(filepath.Join(e.home, "work", p)) }

	// Two polls at start: the shared account once, the other on its own.
	e.waitPolls(2)
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	got := map[base.Scope]int{}
	for k, v := range polled {
		got[k] = v
	}
	mu.Unlock()
	if len(got) != 2 || got[scope("app")]+got[scope("app2")] != 1 || got[scope("app3")] != 1 {
		t.Fatalf("polls by scope = %v, want app or app2 once, and app3 once", got)
	}

	// Every scope received the event, and its trigger decided on it.
	for _, p := range []string{"app", "app2", "app3"} {
		key := core.EventScope(scope(p), "jira")
		var ds []store.Decision
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && len(ds) == 0; time.Sleep(20 * time.Millisecond) {
			ds, _ = e.st.ReadModel().Decisions(context.Background(), key, "ev1")
		}
		if len(ds) != 1 {
			t.Errorf("%s: decisions %+v, want its trigger's one", p, ds)
		}
		var cur json.RawMessage
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && string(cur) != `{"n":1}`; time.Sleep(20 * time.Millisecond) {
			cur, _ = e.st.ReadModel().Cursor(context.Background(), key, "poll")
		}
		if string(cur) != `{"n":1}` {
			t.Errorf("%s: cursor %s", p, cur)
		}
	}
	// Each scope shows as polled.
	sts := e.core.PollStatuses()
	if len(sts) != 3 {
		t.Fatalf("statuses = %+v", sts)
	}
	for _, s := range sts {
		if s.LastPoll.IsZero() || s.LastError != "" {
			t.Errorf("status %s: %+v", s.Scope, s)
		}
	}
}
