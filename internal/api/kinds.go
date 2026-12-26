package api

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"

	"github.com/Yud/minimill/internal/contracts/connector"
)

// The connectors Minimill has, as their manifests describe them
// labels from these, never from a list of its own.

// ConnectorKinds lists the manifests of the connectors that can be
// configured.
type ConnectorKinds func(ctx context.Context) ([]connector.Manifest, error)

type kindJSON struct {
	Name       string                     `json:"name"`
	Label      string                     `json:"label"`
	Config     []connector.ConfigField    `json:"config"`
	Credential connector.CredentialHelp   `json:"credential"`
	Auth       []connector.CredentialKind `json:"auth"`
	// Implements are the interfaces it implements.
	Implements []string `json:"implements"`
	// Nouns are what it calls its resources, by resource.
	Nouns map[string]nounJSON `json:"nouns"`
	// Events are its event types: the resource each is about, the query
	// that reports it (a ticket's event; an event with none is about a
	// resource a run linked, such as a PR), and the interface event it
	// implements. NoKey says its payload has no key: it's about no item,
	// such as a branch's update.
	Events map[string]kindEventJSON `json:"events"`
	// Operations map the interface operations it implements
	// (tracker.ticket.get) to its own (task.get).
	Operations map[string]string `json:"operations"`
	// Reads and Actions are the names of its own reads and actions: what
	// agents can do with a connector that has no events.
	Reads   []string `json:"reads"`
	Actions []string `json:"actions"`
}

type kindEventJSON struct {
	Resource  string `json:"resource,omitempty"`
	Query     string `json:"query,omitempty"`
	Interface string `json:"interface,omitempty"`
	NoKey     bool   `json:"no_key,omitempty"`
}

type nounJSON struct {
	Noun   string `json:"noun"`
	Plural string `json:"plural"`
}

type interfaceJSON struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Label       string           `json:"label"`
	Question    string           `json:"question"`
	Noun        string           `json:"noun"`
	Events      []ifaceEventJSON `json:"events"`
}

type ifaceEventJSON struct {
	// Event is the full name a trigger gives: tracker.ticket.assigned.
	Event       string `json:"event"`
	Description string `json:"description"`
}

// noKey says a payload schema lists its fields, and key isn't one.
func noKey(schema json.RawMessage) bool {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil || len(s.Properties) == 0 {
		return false
	}
	_, ok := s.Properties["key"]
	return !ok
}

func (s *Server) connectorKinds(w http.ResponseWriter, r *http.Request) {
	if s.o.ConnectorKinds == nil {
		writeError(w, http.StatusNotImplemented, "connector kinds aren't available")
		return
	}
	ms, err := s.o.ConnectorKinds(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	kinds := make([]kindJSON, 0, len(ms))
	for _, m := range ms {
		k := kindJSON{
			Name: m.Name, Label: m.Display.Label, Config: orEmpty(m.Display.Config), Credential: m.Display.Credential,
			Auth: orEmpty(m.Auth), Implements: slices.Sorted(maps.Keys(m.Implements)), Nouns: map[string]nounJSON{},
			Reads: orEmpty(slices.Sorted(maps.Keys(m.Reads))), Actions: orEmpty(slices.Sorted(maps.Keys(m.Actions))),
		}
		if k.Label == "" {
			k.Label = m.Name
		}
		for name, res := range m.Resources {
			k.Nouns[name] = nounJSON{Noun: res.Noun, Plural: res.NounPlural}
		}
		k.Events, k.Operations = map[string]kindEventJSON{}, map[string]string{}
		for typ, ev := range m.Events {
			k.Events[typ] = kindEventJSON{Resource: ev.Resource, Query: ev.Query, Interface: m.InterfaceEventOf(typ), NoKey: noKey(ev.PayloadSchema)}
		}
		for iface, impl := range m.Implements {
			for op, own := range impl.Actions {
				k.Operations[iface+"."+op] = own
			}
			for op, own := range impl.Reads {
				k.Operations[iface+"."+op] = own
			}
		}
		kinds = append(kinds, k)
	}
	slices.SortFunc(kinds, func(a, b kindJSON) int {
		if a.Label < b.Label {
			return -1
		}
		if a.Label > b.Label {
			return 1
		}
		return 0
	})
	ifaces := []interfaceJSON{}
	for _, name := range slices.Sorted(maps.Keys(connector.Interfaces)) {
		in := connector.Interfaces[name]
		ij := interfaceJSON{Name: name, Description: in.Description, Label: in.Label, Question: in.Question, Noun: in.Noun, Events: []ifaceEventJSON{}}
		for _, ev := range slices.Sorted(maps.Keys(in.Events)) {
			ij.Events = append(ij.Events, ifaceEventJSON{Event: name + "." + ev, Description: in.Events[ev].Description})
		}
		ifaces = append(ifaces, ij)
	}
	writeJSON(w, http.StatusOK, map[string]any{"connectors": kinds, "interfaces": ifaces})
}
