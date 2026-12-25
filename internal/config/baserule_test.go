package config_test

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/config"
	contract "github.com/Yud/minimill/internal/contracts/config"
)

// ticketSchemas stands in for the connectors' manifests: tracky is a
// tracker whose tickets add a project and a list of objects.
func ticketSchemas(name string) (json.RawMessage, bool) {
	if name != "tracky" {
		return nil, false
	}
	return json.RawMessage(`{"type": "object", "properties": {
		"project": {"type": "string"},
		"watchers": {"type": "array", "items": {"type": "object"}}
	}}`), true
}

func TestSaveBaseFromTicket(t *testing.T) {
	f := newFixtureOpts(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/api }\n",
		"work/api/.git/":          "",
	}, config.Options{TicketSchema: ticketSchemas})
	save := func(rule map[string]any, connectors ...string) (contract.ProjectSettings, error) {
		t.Helper()
		ps, err := f.reg.ProjectSettings("api")
		if err != nil {
			t.Fatal(err)
		}
		settings := map[string]any{"base_from_ticket": rule}
		if len(connectors) > 0 {
			conns := map[string]any{}
			for _, c := range connectors {
				conns[c] = map[string]any{}
			}
			settings["connectors"] = conns
		}
		return f.reg.SaveProjectSettings("api", settings, ps.Hash)
	}
	problem := func(err error, field, says string) {
		t.Helper()
		var probs contract.Problems
		if !errors.As(err, &probs) || probs[0].Field != field || !strings.Contains(probs[0].Message, says) {
			t.Errorf("want a problem with %s saying %q, got %v", field, says, err)
		}
	}

	// Every tracker's tickets have labels.
	ps, err := save(map[string]any{"field": "labels", "regex": "base:(.+)"})
	if err != nil {
		t.Fatal(err)
	}
	if r := ps.Effective.BaseFromTicket; r == nil || r.Field != "labels" || r.Regex != "base:(.+)" || r.Branch != "" {
		t.Errorf("effective: %+v", r)
	}

	// project is tracky's own field: only with tracky configured.
	_, err = save(map[string]any{"field": "project", "regex": `Release (\d+)`, "branch": "release/$1"})
	problem(err, "base_from_ticket.field", "project isn't a text field or a list of text in the tracker's tickets")
	ps, err = save(map[string]any{"field": "project", "regex": `Release (\d+)`, "branch": "release/$1"}, "tracky", "other")
	if err != nil {
		t.Fatal(err)
	}
	if r := ps.Effective.BaseFromTicket; r == nil || r.Branch != "release/$1" {
		t.Errorf("effective: %+v", r)
	}

	// Not text, unknown, or a bad regex: refused, and the file is as it was.
	before, _ := os.ReadFile(f.settingsFile(t, "api"))
	_, err = save(map[string]any{"field": "watchers", "regex": ".+"}, "tracky")
	problem(err, "base_from_ticket.field", "in tracky's tickets; these are: ")
	_, err = save(map[string]any{"field": "labels", "regex": "base:(.+"})
	problem(err, "base_from_ticket.regex", "not a valid regex")
	_, err = save(map[string]any{"field": "labels"})
	if err == nil {
		t.Error("a rule without a regex was saved")
	}
	if after, _ := os.ReadFile(f.settingsFile(t, "api")); string(after) != string(before) {
		t.Errorf("a refused save changed the file:\n%s", after)
	}
}

func TestBaseFromTicketIsAProjectSetting(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/api }\n",
		"work/api/.git/":          "",
		"work/.minimill.yaml":     "base_from_ticket: { field: labels, regex: 'base:(.+)' }\n",
	})
	if _, err := f.reg.Settings(f.path("work/api")); err == nil || !strings.Contains(err.Error(), "a project's setting") {
		t.Fatalf("want a problem with a folder config's base_from_ticket, got %v", err)
	}
}
