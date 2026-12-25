package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/config"
	contract "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// The route step's checks.

const routeParent = `name: w
workspace: { source: new_branch }
outcomes: { shipped: succeeded, dropped: failed }
steps:
  - id: follow
    route:
      on:
        - event: code_host.checks.completed
          if: "event.payload.conclusion == 'failure'"
          run: fix
          with: { sha: "{{ event.payload.sha }}" }
        - event: code_host.pr.merged
          run: merged
        - every: 1h
          run: check
      done_when: [merged, abandoned]
`

var routeChildren = map[string]string{
	"workflows/fix/workflow.yaml":    "name: fix\ninputs: { sha: { type: string, required: true } }\noutcomes: { fixed: succeeded, not_needed: succeeded }\nsteps:\n  - { id: a, shell: make, end: fixed }\n",
	"workflows/merged/workflow.yaml": "name: merged\noutcomes: { merged: succeeded }\nsteps:\n  - end: merged\n",
	"workflows/check/workflow.yaml":  "name: check\noutcomes: { merged: succeeded, abandoned: succeeded, not_yet: succeeded }\nsteps:\n  - end: not_yet\n",
}

func routeFiles(parent string, override map[string]string) map[string]string {
	files := map[string]string{"workflows/w/workflow.yaml": parent}
	for k, v := range routeChildren {
		files[k] = v
	}
	for k, v := range override {
		files[k] = v
	}
	return files
}

func events(name string) (json.RawMessage, bool) {
	ev, ok := connector.Interfaces["code_host"].Events[strings.TrimPrefix(name, "code_host.")]
	if !ok || !strings.HasPrefix(name, "code_host.") {
		return nil, false
	}
	return ev.PayloadSchema, true
}

func TestRouteChecks(t *testing.T) {
	cases := []struct {
		name     string
		parent   string
		override map[string]string
		want     string // a substring of the problems; "" for none
	}{
		{"valid", routeParent, nil, ""},
		{"branch on the route's outcome", routeParent + `  - id: wrap
    branch:
      - when: steps.follow.outcome == 'merged'
        end: shipped
      - when: steps.follow.outcome in ['abandoned', 'timed_out', 'marked_done']
        end: dropped
`, nil, ""},
		{"done_when no child declares", strings.Replace(routeParent, "[merged, abandoned]", "[merged, cancelled]", 1), nil,
			`cancelled isn't an outcome of any child here (fix has fixed, not_needed; merged has merged; check has abandoned, merged, not_yet)`},
		{"a child renames its outcome", routeParent, map[string]string{
			"workflows/check/workflow.yaml": "name: check\noutcomes: { merged: succeeded, cancelled: succeeded }\nsteps:\n  - end: cancelled\n",
		}, "abandoned isn't an outcome of any child here"},
		{"reserved outcome in done_when", strings.Replace(routeParent, "[merged, abandoned]", "[merged, timed_out]", 1), nil,
			"timed_out isn't a child's outcome: the route step ends with it on its own"},
		{"child declares a reserved outcome", routeParent, map[string]string{
			"workflows/check/workflow.yaml": "name: check\noutcomes: { merged: succeeded, abandoned: succeeded, marked_done: succeeded }\nsteps:\n  - end: merged\n",
		}, "declares the outcome marked_done, which a route step keeps for itself"},
		{"typo in a branch on the route", routeParent + "  - id: wrap\n    branch:\n      - when: steps.follow.outcome == 'merge'\n        end: shipped\n", nil,
			`steps.follow.outcome is never "merge": follow can end with merged, abandoned, timed_out, marked_done`},
		{"comparison on a step without outcomes", routeParent + "  - { id: s, shell: make }\n  - id: wrap\n    branch:\n      - when: steps.s.outcome == 'x'\n        end: shipped\n", nil,
			"steps.s.outcome is always empty: s is a shell step"},
		{"comparison on a missing step", routeParent + "  - id: wrap\n    branch:\n      - when: steps.nope.outcome == 'x'\n        end: shipped\n", nil,
			"there's no step nope in this workflow"},
		{"comparison in a template", routeParent + "  - { id: a, action: github.pr.open, with: { title: \"{{ 'y' if steps.follow.outcome == 'gone' }}\" } }\n", nil,
			`steps.follow.outcome is never "gone"`},
		{"unhandled outcome warns", routeParent + "  - id: wrap\n    branch:\n      - when: steps.follow.outcome == 'merged'\n        end: shipped\n", nil,
			"warning: no case handles follow ending with abandoned, timed_out, marked_done, and there's no else"},
		{"with else, no warning", routeParent + "  - id: wrap\n    branch:\n      - when: steps.follow.outcome == 'merged'\n        end: shipped\n      - else: true\n        end: dropped\n", nil, ""},
		{"child input missing", strings.Replace(routeParent, "          with: { sha: \"{{ event.payload.sha }}\" }\n", "", 1), nil,
			`workflow fix needs input "sha"`},
		{"unknown event", strings.Replace(routeParent, "code_host.pr.merged", "code_host.pr.exploded", 1), nil,
			`unknown event "code_host.pr.exploded"`},
		{"if: reads a field the event lacks", strings.Replace(routeParent, "event.payload.conclusion", "event.payload.conclsion", 1), nil,
			"event.payload has no field conclsion in code_host.checks.completed's payload; it has base, branch, conclusion, failed_checks, key, number, repo, sha, title, url"},
		{"with: reads a field the event lacks", strings.Replace(routeParent, "event.payload.sha", "event.payload.commit", 1), nil,
			"steps[0].route.on[0].with.sha: event.payload has no field commit"},
		{"if: reads a field event lacks", strings.Replace(routeParent, "event.payload.conclusion", "event.body", 1), nil,
			"event has no field body; it has id, links, payload, resource, type"},
		{"a method on a field is fine", strings.Replace(routeParent, "event.payload.conclusion ==", "event.payload.conclusion.lower() ==", 1), nil, ""},
		{"timer too often", strings.Replace(routeParent, "every: 1h", "every: 10s", 1), nil, "10s is too often"},
		{"timer with if", strings.Replace(routeParent, "every: 1h", "every: 1h\n          if: x", 1), nil, "a timer has no event to test"},
		{"case needs event or every", strings.Replace(routeParent, "        - every: 1h\n", "        - if: x\n", 1), nil, "steps[0].route.on[2]"},
		{"route in a branch case", "name: w\nworkspace: { source: new_branch }\nsteps:\n  - id: b\n    branch:\n      - when: x\n        route: { on: [{ every: 1h, run: check }], done_when: [merged] }\n", nil,
			"branch[0].route: unknown field"},
		{"a child with a route step", "name: w\nworkspace: { source: new_branch }\nsteps:\n  - { id: a, uses: inner }\n", map[string]string{
			"workflows/inner/workflow.yaml": "name: inner\nsteps:\n  - id: r\n    route: { on: [{ every: 1h, run: check }], done_when: [merged] }\n",
		}, "workflow inner has a route step (r), so it can't run as a child"},
		{"uses outcome typo", "name: w\nworkspace: { source: new_branch }\nsteps:\n  - { id: c, uses: check }\n  - id: b\n    branch:\n      - when: steps.c.outcome == 'merge'\n        shell: make\n", nil,
			`steps.c.outcome is never "merge": c can end with abandoned, merged, not_yet`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := load(t, routeFiles(c.parent, c.override), config.LoadOptions{Events: events})
			switch {
			case c.want == "" && got != "":
				t.Errorf("want no problems, got:\n%s", got)
			case c.want != "" && !strings.Contains(got, c.want):
				t.Errorf("want %q in:\n%s", c.want, got)
			}
		})
	}
}

// TestSaveChildChecksParents: saving a child that drops an outcome its
// parent's route step ends on is refused, naming the parent; the parent's
// own problems don't block an unrelated save.
func TestSaveChildChecksParents(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	files["work/a/backend/.minimill/workflows/ship/workflow.yaml"] = `name: ship
workspace: { source: new_branch }
steps:
  - id: follow
    route:
      on:
        - { every: 1h, run: check }
      done_when: [merged]
  - id: wrap
    branch:
      - { when: "steps.follow.outcome == 'merged'", shell: make }
`
	files["work/a/backend/.minimill/workflows/check/workflow.yaml"] = "name: check\noutcomes: { merged: succeeded, not_yet: succeeded }\nsteps:\n  - end: not_yet\n"
	f := accepted(t, files, "ship")

	doc, err := f.reg.Workflow("backend", "check")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.UsedBy) != 1 || doc.UsedBy[0] != "ship" {
		t.Fatalf("used by: %v", doc.UsedBy)
	}
	broken := "name: check\noutcomes: { done: succeeded, not_yet: succeeded }\nsteps:\n  - end: not_yet\n"
	_, err = f.reg.SaveWorkflow("backend", "check", contract.WorkflowEdit{Origin: contract.OriginProject, Hash: doc.Hash, Files: []contract.WorkflowFile{{Path: "workflow.yaml", Content: broken}}})
	if err == nil || !strings.Contains(err.Error(), "this change breaks workflow ship, which uses check") || !strings.Contains(err.Error(), "merged isn't an outcome of any child here") {
		t.Fatalf("save: %v", err)
	}
	fine := "name: check\noutcomes: { merged: succeeded, not_yet: succeeded, later: succeeded }\nsteps:\n  - end: not_yet\n"
	if _, err := f.reg.SaveWorkflow("backend", "check", contract.WorkflowEdit{Origin: contract.OriginProject, Hash: doc.Hash, Files: []contract.WorkflowFile{{Path: "workflow.yaml", Content: fine}}}); err != nil {
		t.Fatalf("save a compatible change: %v", err)
	}
	// A route child loads without a workspace of its own.
	snap, err := f.reg.RouteChild("backend", "", "check", nil)
	if err != nil || snap.Workflow != "check" || snap.Workflows["check"] == nil {
		t.Fatalf("route child: %v %+v", err, snap)
	}
}
