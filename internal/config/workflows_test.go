package config_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Yud/minimill/internal/config"
	contract "github.com/Yud/minimill/internal/contracts/config"
)

func fixtureTiers() []config.Tier {
	return []config.Tier{
		{Origin: contract.OriginProject, FS: os.DirFS("testdata/workflows/project"), Root: "project/.minimill"},
		{Origin: contract.OriginShared, FS: os.DirFS("testdata/workflows/shared"), Root: "~/.minimill"},
	}
}

// fixtureActions knows the connector actions ticket-to-pr uses.
var githubOutward = config.LoadOptions{Actions: func(a string) (bool, bool) {
	switch a {
	case "github.pr.open":
		return true, true
	case "jira.issue.get":
		return false, true
	}
	return false, false
}}

func TestLoadTicketToPR(t *testing.T) {
	set, problems := config.LoadWorkflow(fixtureTiers(), "ticket-to-pr", githubOutward)
	if len(problems) > 0 {
		t.Fatalf("problems:\n%v", contract.Problems(problems))
	}
	if len(set.Workflows) != 3 {
		t.Fatalf("workflows = %d, want ticket-to-pr and its two children", len(set.Workflows))
	}
	wf := set.Workflows["ticket-to-pr"]
	if wf.Source.Origin != contract.OriginProject || set.Workflows["test-and-fix"].Source.Origin != contract.OriginShared {
		t.Errorf("origins: %v, %v", wf.Source, set.Workflows["test-and-fix"].Source)
	}
	var ids []string
	for _, s := range wf.Steps {
		ids = append(ids, s.ID+":"+s.Kind)
	}
	want := "ticket:action implement:agent changed:branch tests:uses tests_result:branch security:uses security_result:branch approve:ask_human push:action pr:action"
	if got := strings.Join(ids, " "); got != want {
		t.Errorf("steps:\n got %s\nwant %s", got, want)
	}
	byID := map[string]contract.Step{}
	for _, s := range wf.Steps {
		byID[s.ID] = s
	}

	impl := byID["implement"].Agent
	if !strings.Contains(impl.Prompt, "Implement {{ steps.ticket.output.key }}") || impl.OutputSchema["required"] == nil {
		t.Errorf("prompt and schema weren't read: %+v", impl)
	}
	if c := byID["changed"].Branch[0]; c.Step != nil || c.End != "nothing_to_do" {
		t.Errorf("end-only case: %+v", c)
	}
	if r := byID["tests"].Uses.Repeat; r.Until != "output.passed" || r.Max != "{{ vars.test_rounds }}" {
		t.Errorf("repeat: %+v", r)
	}
	if c := byID["tests_result"].Branch[0].Step; c == nil || c.ID != "tests_result.case1" || c.Kind != contract.KindAskHuman {
		t.Errorf("case step: %+v", c)
	}
	approve := byID["approve"]
	if approve.Shared == nil || approve.Shared.Name != "ask-before-push" || approve.AskHuman.Choices[1] != (contract.Choice{Name: "reject", End: "rejected"}) {
		t.Errorf("pasted step: %+v %+v", approve.Shared, approve.AskHuman)
	}
	if !strings.HasSuffix(approve.Pos.File, "ticket-to-pr/workflow.yaml") || approve.Pos.Line != 58 {
		t.Errorf("a pasted step is where the workflow pastes it: %+v", approve.Pos)
	}
	if byID["pr"].End != "pr_opened" || byID["pr"].Action.With["draft"] != true {
		t.Errorf("pr: %+v", byID["pr"])
	}
	if wf.Inputs[0].Name != "ticket" || !wf.Inputs[0].Required || wf.Vars[0] != (contract.Var{Name: "test_rounds", Default: int64(3)}) {
		t.Errorf("inputs %+v vars %+v", wf.Inputs, wf.Vars)
	}
	if a := set.Agents["implementer"]; a == nil || a.Runtime != "claude-code" || !strings.HasPrefix(a.Instructions, "You are a careful") || a.Permissions["network"] != "deny" {
		t.Errorf("implementer: %+v", a)
	}
	if a := set.Agents["security-expert"]; a == nil || a.Model != "gpt-5" || a.Source.Origin != contract.OriginProject {
		t.Errorf("security-expert: %+v", a)
	}
	fix := set.Workflows["security-review-and-fix"].Steps[0].Branch[0].Step
	if !strings.Contains(fix.Agent.Prompt, "Fix these findings") {
		t.Errorf("shared/ prompt not read: %q", fix.Agent.Prompt)
	}

	// The definition survives a JSON round trip, which is how runs freeze it.
	b, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	var back config.WorkflowSet
	if err := json.Unmarshal(b, &back); err != nil || len(back.Workflows["ticket-to-pr"].Steps) != 10 {
		t.Errorf("round trip: %v", err)
	}
}

func TestProjectOverridesShared(t *testing.T) {
	tiers := []config.Tier{
		{Origin: contract.OriginProject, FS: fstest.MapFS{
			"workflows/w/workflow.yaml":     {Data: []byte("name: w\nsteps:\n  - { id: a, uses: child }\n")},
			"workflows/child/workflow.yaml": {Data: []byte("name: child\nsteps:\n  - { id: mine, shell: make test }\n")},
		}, Root: "project"},
		{Origin: contract.OriginShared, FS: fstest.MapFS{
			"workflows/child/workflow.yaml": {Data: []byte("name: child\nsteps:\n  - { id: theirs, shell: make test }\n")},
		}, Root: "shared"},
	}
	set, problems := config.LoadWorkflow(tiers, "w", config.LoadOptions{})
	if problems != nil {
		t.Fatal(problems)
	}
	if got := set.Workflows["child"].Steps[0].ID; got != "mine" {
		t.Errorf("child step = %s, want the project's own", got)
	}
}

// load loads workflow "w" from files, given as path → content, and returns
// the problems as text.
func load(t *testing.T, files map[string]string, opts config.LoadOptions) string {
	t.Helper()
	fsys := fstest.MapFS{}
	for p, c := range files {
		fsys[p] = &fstest.MapFile{Data: []byte(c)}
	}
	_, problems := config.LoadWorkflow([]config.Tier{{Origin: contract.OriginProject, FS: fsys, Root: "p"}}, "w", opts)
	return contract.Problems(problems).Error()
}

func TestWorkflowChecks(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string // a substring of the problems; "" for none
	}{
		{"valid", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: make }\n"}, ""},
		{"name must match folder", map[string]string{"workflows/w/workflow.yaml": "name: other\nsteps:\n  - { id: a, shell: make }\n"}, `p/workflows/w/workflow.yaml:1:1: name: is "other", but the folder is "w"`},
		{"not found", map[string]string{}, "workflow w not found in p"},
		{"schema: unknown field", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: make, bogus: 1 }\n"}, "steps[0].bogus: unknown field"},
		{"two kinds", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: make, action: x.y }\n"}, "has shell and action"},
		{"no kind", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a }\n"}, "a step needs a kind"},
		{"no id", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { shell: make }\n"}, "a step needs an id"},
		{"end needs no id", map[string]string{"workflows/w/workflow.yaml": "name: w\noutcomes: { done: succeeded }\nsteps:\n  - end: done\n"}, ""},
		{"duplicate id", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: make }\n  - { id: a, shell: make }\n"}, `id "a" is already used at line 3`},
		{"reserved id", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: prepare, shell: make }\n"}, `"prepare" is reserved`},
		{"field of another kind", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: make, prompt: hi }\n"}, "steps[0].prompt: isn't a field of shell steps"},
		{"unknown outcome", map[string]string{"workflows/w/workflow.yaml": "name: w\noutcomes: { done: succeeded }\nsteps:\n  - { id: a, shell: make, end: finished }\n"}, `outcome "finished" isn't in the workflow's outcomes (done)`},
		{"shell uses untrusted names", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: \"echo {{ inputs.title }} {{ repo.path }}\" }\n"}, "may use only repo.* and vars.*, not inputs"},
		{"shell env is fine", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: 'echo \"$T\" {{ vars.x }}', env: { T: \"{{ inputs.title }}\" } }\n"}, ""},
		{"template syntax error", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, action: x.y, with: { k: \"{{ broken \" } }\n"}, "steps[0].with.k:"},
		{"bad condition", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - id: b\n    branch:\n      - when: \"{{ x }}\"\n        shell: make\n"}, "write a condition without {{ }}"},
		{"else not last", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - id: b\n    branch:\n      - { else: true, shell: make }\n      - { when: x, shell: make }\n"}, "the else case must come last"},
		{"case does nothing", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - id: b\n    branch:\n      - { when: x }\n"}, "a case needs something to do"},
		{"prompt file missing", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt_file: prompts/nope.md }\n"}, "p/workflows/w/prompts/nope.md: not found"},
		{"prompt file escapes", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt_file: ../../secret }\n"}, "must be a relative path inside the workflow's folder"},
		{"prompt file template error", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt_file: p.md }\n", "workflows/w/p.md": "ok\n{% if x %}\n"}, "p.md: line"},
		{"no prompt", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev }\n"}, "needs a prompt or a prompt_file"},
		{"agent", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi }\n", "agents/dev.md": "---\nname: dev\nruntime: codex\n---\nYou write code.\n"}, ""},
		{"agent not found", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi }\n"}, "agent dev not found in p"},
		{"agent without front matter", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi }\n", "agents/dev.md": "You write code.\n"}, "p/agents/dev.md:1: an agent file starts with front matter"},
		{"agent front matter problem has the file's line", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi }\n", "agents/dev.md": "---\nname: dev\nruntime: codex\nmodle: x\n---\nYou write code.\n"}, "p/agents/dev.md:4:1: modle: unknown field"},
		{"agent name must match file", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi }\n", "agents/dev.md": "---\nname: developer\nruntime: codex\n---\nYou write code.\n"}, `p/agents/dev.md:2:1: name: is "developer", but the file is dev.md`},
		{"agent without instructions", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi }\n", "agents/dev.md": "---\nname: dev\nruntime: codex\n---\n"}, "has no instructions"},
		{"bad output schema", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi, output_schema: s.json }\n", "workflows/w/s.json": `{"type": 5}`}, "s.json isn't a valid JSON Schema"},
		{"child not found", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, uses: nope }\n"}, "workflow nope not found"},
		{"cycle", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, uses: x }\n",
			"workflows/x/workflow.yaml": "name: x\nsteps:\n  - { id: b, uses: w }\n",
		}, "workflow w uses itself: w → x → w"},
		{"with unknown input", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, uses: x, with: { nope: 1 } }\n",
			"workflows/x/workflow.yaml": "name: x\nsteps:\n  - { id: b, shell: make }\n",
		}, `workflow x has no input "nope"`},
		{"with missing required input", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, uses: x }\n",
			"workflows/x/workflow.yaml": "name: x\ninputs: { n: { type: number, required: true } }\nsteps:\n  - { id: b, shell: make }\n",
		}, `workflow x needs input "n"`},
		{"with wrong type", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, uses: x, with: { n: abc } }\n",
			"workflows/x/workflow.yaml": "name: x\ninputs: { n: { type: number } }\nsteps:\n  - { id: b, shell: make }\n",
		}, "with.n: must be a number"},
		{"child sets workspace", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, uses: x }\n",
			"workflows/x/workflow.yaml": "name: x\nworkspace: { source: new_branch }\nsteps:\n  - { id: b, shell: make }\n",
		}, "warning: workflow x sets workspace: new_branch, which is ignored here"},
		{"repeat max must be a template", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, uses: x, repeat: { until: output.ok, max: three } }\n",
			"workflows/x/workflow.yaml": "name: x\nsteps:\n  - { id: b, shell: make }\n",
		}, "max is a number or a template"},
		{"enum without values", map[string]string{"workflows/w/workflow.yaml": "name: w\ninputs: { p: { type: enum } }\nsteps:\n  - { id: a, shell: make }\n"}, "an enum input needs values"},
		{"enum default not a value", map[string]string{"workflows/w/workflow.yaml": "name: w\ninputs: { p: { type: enum, values: [a, b], default: c } }\nsteps:\n  - { id: a, shell: make }\n"}, `"c" isn't one of a, b`},
		{"abort listed", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, ask_human: { message: ok?, choices: [yes, abort] } }\n"}, "abort is always offered"},
		{"bad duration", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: make, timeout: 0s }\n"}, `"0s" isn't a duration`},
		{"unknown connector action", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, action: jira.issue.delete }\n"}, `unknown action "jira.issue.delete": no connector provides it`},
		{"unknown git action", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, action: git.force_push }\n"}, `unknown git action "git.force_push"`},
		{"stall_timeout on a shell step", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: 'true', stall_timeout: 1m }\n"}, `stall_timeout`},
		{"creates on an end step", map[string]string{"workflows/w/workflow.yaml": "name: w\noutcomes: { done: succeeded }\nsteps:\n  - { end: done, notify: { title: hi } }\n"}, `an end step does nothing`},
		{"creates: an http link", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: 'true', creates: [{ title: r, url: 'http://example.com' }] }\n"}, `isn't an https link`},
		{"creates: needs a url", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: 'true', creates: [{ title: r }] }\n"}, `url`},
		{"creates: url and file", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: 'true', creates: [{ title: r, url: 'https://example.com', file: a.png }] }\n"}, `url or file, not both`},
		{"creates: a file outside the workspace", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: 'true', creates: [{ title: r, file: ../a.png }] }\n"}, `inside the workspace`},
		{"creates: an absolute file", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: 'true', creates: [{ title: r, file: /etc/passwd }] }\n"}, `inside the workspace`},
		{"creates: text that isn't one expression", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: 'true', creates: out.png }\n"}, `creates`},
		{"creates: files, a list expression, and a branch case", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: 'true', creates: [{ title: Eval, file: out/eval.csv }] }\n  - { id: b, shell: 'true', creates: '{{ steps.a.output.files }}' }\n  - id: c\n    branch:\n      - { when: 'true', shell: 'true', creates: [{ title: Shot, file: 'shots/{{ run.id }}.png' }] }\n"}, ``},
		{"notify: a bad template", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: 'true', notify: { title: '{{ steps.a.output' } }\n"}, `notify.title`},
		{"creates and notify", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - id: a\n    shell: 'true'\n    creates: [{ title: 'Log {{ steps.a.output.exit_code }}', url: 'https://example.com/{{ run.id }}' }]\n    notify: { title: done, body: '**ok**', link: 'https://example.com' }\n"}, ``},
		{"git.push input", map[string]string{"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, action: git.push, with: { force: true } }\n"}, `git.push takes only message, not "force"`},
		{"shared step: outcome must be declared", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, step: gate }\n",
			"steps/gate.yaml":           "step:\n  ask_human: { message: ok?, choices: [{ no: { end: rejected } }] }\n",
		}, "shared step gate ends with it"},
		{"shared step: no nesting", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, step: gate }\n",
			"steps/gate.yaml":           "step:\n  step: other\n",
		}, "can't paste in another shared step"},
		{"shared step: only id, name and with", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, step: gate, end: x }\n",
			"steps/gate.yaml":           "step:\n  shell: make\n",
		}, "takes only id, name and with"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := load(t, c.files, githubOutward)
			if c.want == "" && got != "" {
				t.Errorf("unexpected problems:\n%s", got)
			}
			if c.want != "" && !strings.Contains(got, c.want) {
				t.Errorf("problems:\n%s\nwant one containing %q", got, c.want)
			}
		})
	}
}

func TestAgentTools(t *testing.T) {
	opts := config.LoadOptions{AgentTools: func(name string) bool {
		return name == "github.checks.logs" || name == "code_host.checks.logs"
	}}
	agent := "---\nname: dev\ndisable_tools: [github.write, other, minimill.pause]\n---\nYou fix CI.\n"
	cases := []struct {
		name  string
		files map[string]string
		want  string // a substring of the problems; "" for none
	}{
		{"known", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi, tools: [code_host.checks.logs] }\n",
			"agents/dev.md":             agent,
		}, ""},
		{"unknown on a step", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi, tools: [github.pr.nuke] }\n",
			"agents/dev.md":             agent,
		}, `steps[0].tools[0]: unknown tool "github.pr.nuke"`},
		{"the agent's old tools list", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi }\n",
			"agents/dev.md":             "---\nname: dev\ntools: [github.checks.logs]\n---\nYou fix CI.\n",
		}, "tools: unknown field"},
		{"a malformed disabled tool", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi }\n",
			"agents/dev.md":             "---\nname: dev\ndisable_tools: [a.b.c]\n---\nYou fix CI.\n",
		}, "disable_tools"},
		{"on a shell step", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, shell: make, tools: [github.checks.logs] }\n",
		}, "steps[0].tools: isn't a field of shell steps"},
		{"empty list", map[string]string{
			"workflows/w/workflow.yaml": "name: w\nsteps:\n  - { id: a, agent: dev, prompt: hi, tools: [] }\n",
			"agents/dev.md":             agent,
		}, "steps[0].tools"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := load(t, c.files, opts)
			if c.want == "" && got != "" {
				t.Errorf("unexpected problems:\n%s", got)
			}
			if c.want != "" && !strings.Contains(got, c.want) {
				t.Errorf("problems:\n%s\nwant one containing %q", got, c.want)
			}
		})
	}
}

// Outward actions without an ask_human step before them are the workflow
// author's choice: they load without a warning.
func TestNoApprovalWarning(t *testing.T) {
	cases := map[string]string{
		"no approval":           "steps:\n  - { id: push, action: git.push }\n",
		"code changed after":    "steps:\n  - { id: ok, ask_human: { message: ok? } }\n  - { id: fix, shell: make fmt }\n  - { id: pr, action: github.pr.open }\n",
		"outward inside a case": "steps:\n  - id: b\n    branch:\n      - { when: x, action: github.pr.open }\n",
	}
	for name, steps := range cases {
		if got := load(t, map[string]string{"workflows/w/workflow.yaml": "name: w\n" + steps}, githubOutward); got != "" {
			t.Errorf("%s: want no problems, got:\n%s", name, got)
		}
	}
}
