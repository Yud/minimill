package config

import "testing"

// TestNeedsWorkspace checks which steps need a workspace.
func TestNeedsWorkspace(t *testing.T) {
	cases := map[string]struct {
		step Step
		want bool
	}{
		"agent":             {Step{Kind: KindAgent, Agent: &AgentStep{Agent: "a"}}, true},
		"shell":             {Step{Kind: KindShell, Shell: &ShellStep{Command: "make"}}, true},
		"git.push":          {Step{Kind: KindAction, Action: &ActionStep{Name: "git.push"}}, true},
		"unknown git":       {Step{Kind: KindAction, Action: &ActionStep{Name: "git.fetch"}}, true},
		"connector":         {Step{Kind: KindAction, Action: &ActionStep{Name: "tracker.ticket.get", With: map[string]any{"key": "{{ inputs.ticket }}"}}}, false},
		"connector, path":   {Step{Kind: KindAction, Action: &ActionStep{Name: "x.y", With: map[string]any{"dir": "{{ repo.path }}"}}}, true},
		"connector, slug":   {Step{Kind: KindAction, Action: &ActionStep{Name: "x.y", With: map[string]any{"repo": "{{repo.slug}}"}}}, true},
		"connector, name":   {Step{Kind: KindAction, Action: &ActionStep{Name: "x.y", With: map[string]any{"n": "{{ repo.name }}"}}}, false},
		"connector, file":   {Step{Kind: KindAction, Action: &ActionStep{Name: "x.y"}, Creates: []Created{{Title: "t", File: "out.md"}}}, true},
		"connector, url":    {Step{Kind: KindAction, Action: &ActionStep{Name: "x.y"}, Creates: []Created{{Title: "t", URL: "{{ steps.x.output.url }}"}}}, false},
		"ask_human":         {Step{Kind: KindAskHuman, AskHuman: &AskHumanStep{Message: "ok?", Show: []string{"{{ steps.a.output }}"}}}, false},
		"ask_human, diff":   {Step{Kind: KindAskHuman, AskHuman: &AskHumanStep{Message: "ok?", Show: []string{"diff_stat"}}}, true},
		"branch":            {Step{Kind: KindBranch, Branch: Cases{{When: "true", Step: &Step{Kind: KindShell, Shell: &ShellStep{Command: "{{ repo.path }}"}}}}}, false},
		"branch, reads":     {Step{Kind: KindBranch, Branch: Cases{{When: "repo.branch == 'x'"}}}, true},
		"uses":              {Step{Kind: KindUses, Uses: &UsesStep{Workflow: "child"}}, false},
		"route":             {Step{Kind: KindRoute, Route: &RouteStep{}}, false},
		"end":               {Step{Kind: KindEnd, End: "done"}, false},
		"an unknown kind":   {Step{Kind: "teleport"}, true},
		"a kind, no fields": {Step{Kind: KindUses}, true},
	}
	for name, c := range cases {
		if got := c.step.NeedsWorkspace(); got != c.want {
			t.Errorf("%s: NeedsWorkspace = %v, want %v", name, got, c.want)
		}
	}
}

func TestPreparesAt(t *testing.T) {
	ticket := Step{ID: "ticket", Kind: KindAction, Action: &ActionStep{Name: "tracker.ticket.get"}}
	work := Step{ID: "work", Kind: KindShell, Shell: &ShellStep{Command: "make"}}
	child := &Workflow{Name: "child", Steps: []Step{ticket, work}}
	wfs := map[string]*Workflow{"child": child}
	root := &Workflow{Name: "root", Steps: []Step{ticket, {ID: "tests", Kind: KindUses, Uses: &UsesStep{Workflow: "child"}}, work}}
	if got := PreparesAt(root, wfs); got != "tests" {
		t.Errorf("root prepares at %q", got)
	}
	if got := PreparesAt(child, wfs); got != "work" {
		t.Errorf("child prepares at %q", got)
	}
	if got := PreparesAt(&Workflow{Steps: []Step{ticket}}, wfs); got != "" {
		t.Errorf("no step needs it, but it prepares at %q", got)
	}
}
