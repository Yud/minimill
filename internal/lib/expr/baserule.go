package expr

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/nikolalohinski/gonja/v2/exec"
)

// BaseRule is a project's rule for finding a run's base branch in a
// ticket field.
type BaseRule struct {
	// Field is a text field or a list of text in the ticket.
	Field string
	// Regex is matched against the field, or each item of a list.
	Regex string
	// Branch is a template with $1, $2… for the regex's groups. Empty
	// means the first group, or the whole match when there is none.
	Branch string
}

// BaseMatch is what a rule found in a ticket.
type BaseMatch struct {
	// Ticket is the ticket's key.
	Ticket string
	Field  string
	// Value is the field's value as the ticket has it; nil if it has
	// none.
	Value any
	// Matched is the text the regex matched in: the field, or a list's
	// first item that matches. Empty if nothing matched.
	Matched string
	// Branch is the branch the rule gives; empty if it gives none.
	Branch string
}

// Apply applies the rule to a ticket, such as tracker.ticket.get's output.
// A field that's missing or doesn't match gives no branch; only a regex
// that doesn't compile is an error.
func (r BaseRule) Apply(ticket any) (BaseMatch, error) {
	re, err := regexp.Compile(r.Regex)
	if err != nil {
		return BaseMatch{}, fmt.Errorf("regex: %w", err)
	}
	t, _ := ticket.(map[string]any)
	m := BaseMatch{Field: r.Field, Value: t[r.Field]}
	m.Ticket, _ = t["key"].(string)
	var texts []string
	switch v := m.Value.(type) {
	case string:
		texts = []string{v}
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				texts = append(texts, s)
			}
		}
	case []string:
		texts = v
	}
	for _, s := range texts {
		idx := re.FindStringSubmatchIndex(s)
		if idx == nil {
			continue
		}
		var branch string
		switch {
		case r.Branch != "":
			branch = string(re.ExpandString(nil, r.Branch, s, idx))
		case re.NumSubexp() > 0:
			if idx[2] >= 0 {
				branch = s[idx[2]:idx[3]]
			}
		default:
			branch = s[idx[0]:idx[1]]
		}
		m.Matched, m.Branch = s, strings.TrimSpace(branch)
		return m, nil
	}
	return m, nil
}

// BaseFromTicket is the function base_from_ticket(ticket), to put in a
// render's data under that name: it applies rule, or nil for none, and
// gives the branch, or none when there's no rule or no match. found, if
// set, is called with every branch it gives.
func BaseFromTicket(rule *BaseRule, found func(BaseMatch)) func(*exec.Value) (any, error) {
	return func(v *exec.Value) (any, error) {
		if rule == nil {
			return nil, nil
		}
		m, err := rule.Apply(plain(v.ToGoSimpleType(false)))
		if err != nil {
			return nil, fmt.Errorf("base_from_ticket(): %w", err)
		}
		if m.Branch == "" {
			return nil, nil
		}
		if found != nil {
			found(m)
		}
		return m.Branch, nil
	}
}
