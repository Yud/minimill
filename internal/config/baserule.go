package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	contract "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// A project's base branch rule: base_from_ticket: { field, regex, branch }.

// checkBaseRegex reports a base_from_ticket regex that doesn't compile.
func checkBaseRegex(yf *yamlFile) contract.Problems {
	doc, _ := yf.doc.(map[string]any)
	rule, _ := doc["base_from_ticket"].(map[string]any)
	re, ok := rule["regex"].(string)
	if !ok {
		return nil
	}
	if _, err := regexp.Compile(re); err != nil {
		loc := []string{"base_from_ticket", "regex"}
		return contract.Problems{{Position: yf.pos(loc), Field: fieldPath(loc), Message: fmt.Sprintf("not a valid regex: %v", err)}}
	}
	return nil
}

// checkBaseField reports a base_from_ticket field that isn't a text field
// or a list of text in the tickets of the project's tracker: the
// interface's ticket.get output, plus the fields of the configured
// connectors that implement it (the one interfaces.tracker names, if it
// names one). It's checked when the settings are saved, not at every
// read, so a tracker removed later doesn't stop the project's runs.
func (r *Registry) checkBaseField(path contract.RepoPath, yf *yamlFile) contract.Problems {
	if r.opts.TicketSchema == nil {
		return nil
	}
	s, err := r.Settings(path)
	if err != nil || s.BaseFromTicket == nil {
		return nil // other problems are reported by themselves
	}
	var trackers []string
	schemas := map[string]json.RawMessage{}
	for _, name := range sortedKeys(s.Connectors) {
		if schema, ok := r.opts.TicketSchema(name); ok {
			trackers = append(trackers, name)
			schemas[name] = schema
		}
	}
	if chosen := s.Interfaces[connector.Tracker]; slices.Contains(trackers, chosen) {
		trackers = []string{chosen}
	}
	fields := ticketFields(connector.Interfaces[connector.Tracker].Reads["ticket.get"].OutputSchema)
	for _, name := range trackers {
		maps.Copy(fields, ticketFields(schemas[name]))
	}
	field := s.BaseFromTicket.Field
	if _, ok := fields[field]; ok {
		return nil
	}
	whose := "the tracker's tickets"
	if len(trackers) > 0 {
		whose = strings.Join(trackers, " and ") + "'s tickets"
	}
	loc := []string{"base_from_ticket", "field"}
	return contract.Problems{{Position: yf.pos(loc), Field: fieldPath(loc),
		Message: fmt.Sprintf("%s isn't a text field or a list of text in %s; these are: %s", field, whose, strings.Join(slices.Sorted(maps.Keys(fields)), ", "))}}
}

// ticketFields returns the properties of a ticket's JSON Schema that are
// text, or lists of text: name → whether it's a list.
func ticketFields(schema json.RawMessage) map[string]bool {
	var s struct {
		Properties map[string]struct {
			Type  any `json:"type"`
			Items *struct {
				Type any `json:"type"`
			} `json:"items"`
		} `json:"properties"`
	}
	out := map[string]bool{}
	if json.Unmarshal(schema, &s) != nil {
		return out
	}
	for name, p := range s.Properties {
		switch {
		case hasType(p.Type, "string"):
			out[name] = false
		case hasType(p.Type, "array") && p.Items != nil && hasType(p.Items.Type, "string"):
			out[name] = true
		}
	}
	return out
}

// hasType says a JSON Schema type, a name or a list of names, includes
// want.
func hasType(t any, want string) bool {
	switch t := t.(type) {
	case string:
		return t == want
	case []any:
		return slices.Contains(t, any(want))
	}
	return false
}
