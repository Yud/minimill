package expr_test

import (
	"testing"

	"github.com/Yud/minimill/internal/lib/expr"
)

func TestBaseRuleApply(t *testing.T) {
	ticket := map[string]any{
		"key":     "MIN-40",
		"project": "Release 2.4",
		"labels":  []any{"bug", "base:release/2.5", "base:dev"},
		"status":  "Todo",
	}
	cases := []struct {
		name               string
		rule               expr.BaseRule
		matched, branch    string
		wantValueIsMissing bool
	}{
		{"group", expr.BaseRule{Field: "project", Regex: `Release (\d+\.\d+)`}, "Release 2.4", "2.4", false},
		{"template", expr.BaseRule{Field: "project", Regex: `Release (\d+)\.(\d+)`, Branch: "release/$1.$2"}, "Release 2.4", "release/2.4", false},
		{"whole match", expr.BaseRule{Field: "project", Regex: `\d+\.\d+`}, "Release 2.4", "2.4", false},
		{"list: first that matches", expr.BaseRule{Field: "labels", Regex: `^base:(.+)$`}, "base:release/2.5", "release/2.5", false},
		{"no match", expr.BaseRule{Field: "status", Regex: `^Release`}, "", "", false},
		{"missing field", expr.BaseRule{Field: "team", Regex: `.+`}, "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, err := c.rule.Apply(ticket)
			if err != nil {
				t.Fatal(err)
			}
			if m.Ticket != "MIN-40" || m.Field != c.rule.Field || m.Matched != c.matched || m.Branch != c.branch {
				t.Errorf("got %+v, want matched %q, branch %q", m, c.matched, c.branch)
			}
			if (m.Value == nil) != c.wantValueIsMissing {
				t.Errorf("value = %v", m.Value)
			}
		})
	}
	if _, err := (expr.BaseRule{Field: "project", Regex: `(`}).Apply(ticket); err == nil {
		t.Error("a bad regex gave no error")
	}
}

func TestBaseFromTicketFunction(t *testing.T) {
	ticket := map[string]any{"key": "MIN-40", "labels": []any{"base:dev"}}
	src := `{{ inputs.base or base_from_ticket(steps.ticket.output) or repo.base }}`
	tpl, err := expr.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	data := func(rule *expr.BaseRule, found func(expr.BaseMatch)) map[string]any {
		return map[string]any{
			"inputs":           map[string]any{"base": ""},
			"steps":            map[string]any{"ticket": map[string]any{"output": ticket}},
			"repo":             map[string]any{"base": "main"},
			"base_from_ticket": expr.BaseFromTicket(rule, found),
		}
	}

	var got []expr.BaseMatch
	v, err := tpl.Value(data(&expr.BaseRule{Field: "labels", Regex: `base:(.+)`}, func(m expr.BaseMatch) { got = append(got, m) }), lim)
	if err != nil || v != "dev" {
		t.Fatalf("with a rule: %v, %v", v, err)
	}
	if len(got) != 1 || got[0].Branch != "dev" || got[0].Matched != "base:dev" {
		t.Errorf("found %+v", got)
	}

	for name, rule := range map[string]*expr.BaseRule{
		"no rule":  nil,
		"no match": {Field: "labels", Regex: `release:(.+)`},
	} {
		if v, err := tpl.Value(data(rule, nil), lim); err != nil || v != "main" {
			t.Errorf("%s: %v, %v; want the repo's base", name, v, err)
		}
	}

	if _, err := tpl.Value(data(&expr.BaseRule{Field: "labels", Regex: `(`}, nil), lim); err == nil {
		t.Error("a bad regex gave no error")
	}
}
