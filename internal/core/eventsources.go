package core

import (
	"context"
	"strings"

	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// eventSource is a connector that reports the event a trigger names, for
// one project: the connector's own event type for it, and the type's
// declaration. A trigger on a connector's own event (asana.task.assigned)
// has at most one; a trigger on an interface event (tracker.ticket.assigned)
// has one per configured connector implementing it.
type eventSource struct {
	name     string
	conn     configc.Connector
	manifest connector.Manifest
	own      string
	def      connector.EventDef
}

// eventSources lists the connectors configured for a project that report
// a trigger's event.
func (c *Core) eventSources(ctx context.Context, repo configc.RepoPath, event string) []eventSource {
	if c.o.Connectors == nil || repo == "" {
		return nil
	}
	s, err := c.o.Registry.Settings(repo)
	if err != nil {
		return nil
	}
	names := []string{}
	if _, _, ok := connector.SplitInterface(event); ok {
		names = sortedKeys(s.Connectors)
	} else if name, _, ok := strings.Cut(event, "."); ok {
		if _, configured := s.Connectors[name]; configured {
			names = append(names, name)
		}
	}
	var out []eventSource
	for _, name := range names {
		m, err := c.o.Connectors.Manifest(ctx, s.Connectors[name].Scope, name)
		if err != nil {
			c.o.Logger.Warn("no manifest", "connector", name, "err", err)
			continue
		}
		own := m.OwnEvent(event)
		if own == "" {
			continue
		}
		out = append(out, eventSource{name: name, conn: s.Connectors[name], manifest: m, own: own, def: m.Events[own]})
	}
	return out
}

// triggerMatches says a trigger's event is an event's type, or the
// interface event the type implements.
func triggerMatches(on string, m connector.Manifest, typ string) bool {
	return on == typ || (on != "" && on == m.InterfaceEventOf(typ))
}
