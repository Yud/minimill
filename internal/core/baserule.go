package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/lib/expr"
)

// TestBaseRule reads a ticket with the project's tracker and applies a
// base branch rule to it, for
// the settings form's Test box. A nil rule means the project's own.
func (c *Core) TestBaseRule(ctx context.Context, project configc.RepoPath, rule *configc.BaseRule, ticket string) (corec.BaseRuleTest, error) {
	s, err := c.o.Registry.Settings(project)
	if err != nil {
		return corec.BaseRuleTest{}, err
	}
	if rule == nil {
		rule = s.BaseFromTicket
	}
	if rule == nil {
		return corec.BaseRuleTest{}, fmt.Errorf("%w: the project has no base_from_ticket rule", corec.ErrInvalid)
	}
	if ticket == "" {
		return corec.BaseRuleTest{}, fmt.Errorf("%w: name a ticket", corec.ErrInvalid)
	}
	if c.o.Connectors == nil {
		return corec.BaseRuleTest{}, errors.New("no connectors are available")
	}
	in := map[string]any{"key": ticket}
	res, err := c.resolveInterface(ctx, s, resolveRequest{iface: connector.Tracker, input: in})
	if err != nil {
		return corec.BaseRuleTest{}, err
	}
	own, _ := res.manifest.OwnOperation(connector.Tracker, "ticket.get")
	if own == "" {
		return corec.BaseRuleTest{}, fmt.Errorf("connector %s implements %s but not its ticket.get", res.name, connector.Tracker)
	}
	input, err := json.Marshal(in)
	if err != nil {
		return corec.BaseRuleTest{}, err
	}
	out, err := c.o.Connectors.Read(ctx, s.Connectors[res.name].Scope, res.name, own, input)
	if err != nil {
		return corec.BaseRuleTest{}, fmt.Errorf("reading %s with %s: %w", ticket, res.name, err)
	}
	var t map[string]any
	if err := json.Unmarshal(out, &t); err != nil {
		return corec.BaseRuleTest{}, fmt.Errorf("%s's ticket: %w", res.name, err)
	}
	m, err := expr.BaseRule(*rule).Apply(t)
	if err != nil {
		return corec.BaseRuleTest{}, fmt.Errorf("%w: %v", corec.ErrInvalid, err)
	}
	return corec.BaseRuleTest{Ticket: m.Ticket, Field: m.Field, Value: m.Value, Matched: m.Matched, Branch: m.Branch}, nil
}
