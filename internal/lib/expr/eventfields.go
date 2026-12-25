package expr

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// eventFields are what a template sees as event: the router builds it
// (internal/core/router.go, eventData).
var eventFields = []string{"id", "links", "payload", "resource", "type"}

// EventPathProblems checks the fields a template or condition reads
// under event against the event's payload schema: event.payload.x needs
// x among the schema's properties, and so on down while the schema
// declares an object's properties. Where it doesn't (a string, an array,
// an object with no declared properties), the rest of the path isn't
// checked. One message per unknown field.
func EventPathProblems(event string, payload json.RawMessage, src string, isCondition bool) []string {
	var paths [][]string
	if isCondition {
		e, err := ParseExpr(src)
		if err != nil {
			return nil // reported by the parse check
		}
		paths = e.Paths("event")
	} else {
		t, err := Parse(src)
		if err != nil {
			return nil
		}
		paths = t.Paths("event")
	}
	var schema any
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &schema); err != nil {
			schema = nil
		}
	}
	var out []string
	for _, p := range paths {
		if !slices.Contains(eventFields, p[0]) {
			out = append(out, fmt.Sprintf("event has no field %s; it has %s", p[0], strings.Join(eventFields, ", ")))
			continue
		}
		if p[0] != "payload" || schema == nil {
			continue
		}
		node := schema
		for i, name := range p[1:] {
			props, open := properties(node)
			if open {
				break
			}
			next, ok := props[name]
			if !ok {
				at := "event." + strings.Join(p[:i+1], ".")
				out = append(out, fmt.Sprintf("%s has no field %s in %s's payload; it has %s", at, name, event, strings.Join(slices.Sorted(maps.Keys(props)), ", ")))
				break
			}
			node = next
		}
	}
	return out
}

// properties returns the properties a schema declares for an object.
// open is true when it doesn't say which fields there are: no
// properties, additional properties allowed by a schema of their own, or
// a branch of anyOf/oneOf/allOf that is open.
func properties(node any) (props map[string]any, open bool) {
	m, ok := node.(map[string]any)
	if !ok {
		return nil, true
	}
	props = map[string]any{}
	declared := false
	if p, ok := m["properties"].(map[string]any); ok {
		declared = true
		for k, v := range p {
			props[k] = v
		}
	}
	if ap, ok := m["additionalProperties"].(map[string]any); ok && len(ap) > 0 {
		return nil, true
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf"} {
		branches, _ := m[key].([]any)
		for _, b := range branches {
			bp, bopen := properties(b)
			if bopen {
				return nil, true
			}
			declared = true
			for k, v := range bp {
				if _, have := props[k]; !have {
					props[k] = v
				}
			}
		}
	}
	if !declared {
		return nil, true
	}
	return props, false
}
