package host_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/connectortest"
	"github.com/Yud/minimill/internal/connectors/host"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// A connector that implements tracker: the host
// holds it to the interface's schemas as well as its own.

// tracker is a fake tracker. Its reads return out; its polls, events.
type tracker struct {
	*fake
	out    map[string]any
	events []connectorsdk.Event
}

func (t *tracker) Read(context.Context, string, json.RawMessage) (any, error) { return t.out, nil }
func (t *tracker) Poll(context.Context, []connectorsdk.Watch, json.RawMessage) (connectorsdk.PollResult, error) {
	return connectorsdk.PollResult{Events: t.events, Cursor: json.RawMessage(`{}`)}, nil
}

const goodTicket = `{"key": "T-1", "url": "https://t.example/T-1", "summary": "Fix it"}`

func trackerManifest() connector.Manifest {
	return connector.Manifest{
		Name: "trk", Version: "1.0.0", Protocol: connector.ProtocolVersion,
		Reads:   map[string]connector.Operation{"item.get": {}},
		Queries: map[string]connector.Operation{"mine": {}},
		Events: map[string]connector.EventDef{
			"trk.item.assigned": {Query: "mine", Example: json.RawMessage(goodTicket)},
		},
		Implements: map[string]connector.Implementation{connector.Tracker: {
			Version: 1,
			Reads:   map[string]string{"ticket.get": "item.get"},
			Events:  map[string]string{"ticket.assigned": "trk.item.assigned"},
		}},
		Auth:         []connector.CredentialKind{connector.CredentialToken},
		Capabilities: []string{"poll"},
	}
}

func newTrackerHost(t *testing.T, tr *tracker) *host.Host {
	t.Helper()
	valid := &sync.Map{}
	valid.Store("tok", true)
	tr.fake = &fake{manifest: trackerManifest(), valid: valid}
	sec := &connectortest.Secrets{}
	sec.Set("acme", "ref:trk", "tok")
	h := host.New(host.Options{
		Supervisor: &connectortest.Supervisor{Connectors: map[string]func() connectorsdk.Connector{"trk": func() connectorsdk.Connector { return tr }}},
		Secrets:    sec,
		Bindings: &connectortest.Bindings{ByScope: map[base.Scope]map[string]host.Binding{
			"acme": {"trk": {Credential: &host.CredentialSpec{Kind: connector.CredentialToken, Ref: "ref:trk"}}},
		}},
		CallTimeout: 5 * time.Second, MaxBackoff: 10 * time.Millisecond,
	})
	t.Cleanup(h.Close)
	return h
}

// A knowledge vault may map all four operations or only the reads.
func TestKnowledgeImplementation(t *testing.T) {
	vault := func(actions bool) connector.Manifest {
		agent := connector.Operation{Agent: true}
		m := connector.Manifest{
			Name: "docs", Version: "1.0.0", Protocol: connector.ProtocolVersion,
			Reads: map[string]connector.Operation{"find": agent, "page": agent},
			Implements: map[string]connector.Implementation{connector.Knowledge: {
				Version: 1,
				Reads:   map[string]string{"search": "find", "page.get": "page"},
			}},
			Auth: []connector.CredentialKind{connector.CredentialToken},
		}
		if actions {
			m.Actions = map[string]connector.Operation{"make": {Agent: true, Outward: true}, "replace": {Agent: true, Outward: true}}
			impl := m.Implements[connector.Knowledge]
			impl.Actions = map[string]string{"page.create": "make", "page.update": "replace"}
			m.Implements[connector.Knowledge] = impl
		}
		return m
	}
	for _, actions := range []bool{true, false} {
		if err := host.ValidateManifest(vault(actions)); err != nil {
			t.Errorf("actions %v: %v", actions, err)
		}
	}
	in := connector.Interfaces[connector.Knowledge]
	if len(in.Events) != 0 || len(in.Reads) != 2 || len(in.Actions) != 2 {
		t.Errorf("interface = %+v", in)
	}
	m := vault(true)
	m.Implements[connector.Knowledge].Actions["page.delete"] = "make"
	if err := host.ValidateManifest(m); err == nil || !strings.Contains(err.Error(), "no action page.delete") {
		t.Errorf("a delete: %v", err)
	}
}

func TestImplementationIsChecked(t *testing.T) {
	if err := host.ValidateManifest(trackerManifest()); err != nil {
		t.Fatalf("a good one: %v", err)
	}
	for name, tc := range map[string]struct {
		edit func(*connector.Manifest)
		want string
	}{
		"an unknown interface": {func(m *connector.Manifest) {
			m.Implements["chat"] = connector.Implementation{Version: 1}
		}, "no such interface"},
		"a newer version": {func(m *connector.Manifest) {
			m.Implements[connector.Tracker] = connector.Implementation{Version: 9}
		}, "version 9"},
		"a read it doesn't have": {func(m *connector.Manifest) {
			m.Implements[connector.Tracker].Reads["ticket.get"] = "nope"
		}, "the connector has no read nope"},
		"an operation the interface doesn't have": {func(m *connector.Manifest) {
			m.Implements[connector.Tracker].Reads["ticket.delete"] = "item.get"
		}, "the interface has no read ticket.delete"},
		"an example that doesn't fit": {func(m *connector.Manifest) {
			m.Events["trk.item.assigned"] = connector.EventDef{Query: "mine", Example: json.RawMessage(`{"key": "T-1"}`)}
		}, "example doesn't fit the interface"},
		"a PR event without its base branch": {func(m *connector.Manifest) {
			m.Events["trk.pr.merged"] = connector.EventDef{Example: json.RawMessage(`{"key": "trk:1", "repo": "acme/app", "number": 1, "url": "https://t.example/pr/1", "branch": "fix"}`)}
			m.Implements[connector.CodeHost] = connector.Implementation{Version: 1, Events: map[string]string{"pr.merged": "trk.pr.merged"}}
		}, "'base'"},
		"an interface's name":    {func(m *connector.Manifest) { m.Name = "tracker" }, "is an interface's"},
		"git without a username": {func(m *connector.Manifest) { m.Git = &connector.Git{Hosts: []string{"x"}} }, "username is required"},
		"creates an unknown resource": {func(m *connector.Manifest) {
			m.Actions = map[string]connector.Operation{"item.open": {Creates: "item"}}
		}, `creates "item", which isn't one of its resources`},
		"creates a resource without a title": {func(m *connector.Manifest) {
			m.Resources = map[string]connector.Resource{"item": {Ref: "trk:{key}"}}
			m.Actions = map[string]connector.Operation{"item.open": {Creates: "item"}}
		}, "which has no title"},
		"a read that creates": {func(m *connector.Manifest) {
			m.Resources = map[string]connector.Resource{"item": {Ref: "trk:{key}", Title: "Item {key}"}}
			m.Reads["item.get"] = connector.Operation{Creates: "item"}
		}, "only actions do"},
	} {
		m := trackerManifest()
		tc.edit(&m)
		if err := host.ValidateManifest(m); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestInterfaceSchemasHold(t *testing.T) {
	ctx := context.Background()
	tr := &tracker{out: map[string]any{"key": "T-1", "url": "https://t.example/T-1", "summary": "Fix it", "description": ""}}
	h := newTrackerHost(t, tr)
	if _, err := h.Read(ctx, "acme", "trk", "item.get", json.RawMessage(`{"key": "T-1"}`)); err != nil {
		t.Fatalf("a ticket that fits: %v", err)
	}
	// The connector's own schema says nothing; the interface's needs a
	// key.
	_, err := h.Read(ctx, "acme", "trk", "item.get", json.RawMessage(`{}`))
	wantKind(t, err, connector.ErrInvalidInput)
	// An output without the interface's fields breaks the contract.
	tr.out = map[string]any{"key": "T-1"}
	_, err = h.Read(ctx, "acme", "trk", "item.get", json.RawMessage(`{"key": "T-1"}`))
	wantKind(t, err, connector.ErrProtocol)
	if !strings.Contains(err.Error(), "interface tracker") {
		t.Fatalf("error = %v", err)
	}
}

func TestEventsThatBreakTheInterfaceAreDropped(t *testing.T) {
	tr := &tracker{events: []connectorsdk.Event{
		{ID: "good", Type: "trk.item.assigned", Payload: json.RawMessage(goodTicket)},
		{ID: "bad", Type: "trk.item.assigned", Payload: json.RawMessage(`{"key": "T-2"}`)},
	}}
	h := newTrackerHost(t, tr)
	res, err := h.Poll(context.Background(), "acme", "trk", []connector.Watch{{ID: "mine", Query: "mine", Events: []string{"trk.item.assigned"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || res.Events[0].ID != "good" {
		t.Fatalf("events = %+v", res.Events)
	}
	if len(res.Rejected) != 1 || !strings.Contains(res.Rejected[0], "event bad") {
		t.Fatalf("rejected = %q", res.Rejected)
	}
}
