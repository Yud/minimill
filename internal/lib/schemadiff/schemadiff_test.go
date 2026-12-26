package schemadiff

import (
	"strings"
	"testing"
)

const base = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["name"],
  "properties": {
    "name": { "type": "string", "pattern": "^[a-z]+$" },
    "mode": { "enum": ["a", "b"] },
    "count": { "type": "integer", "minimum": 1 },
    "steps": { "type": "array", "items": { "$ref": "#/$defs/step" } }
  },
  "$defs": { "step": { "type": "object", "properties": { "id": { "type": "string" }, "agent": { "type": "string" } } } }
}`

func diff(t *testing.T, cur string) []string {
	t.Helper()
	bs, err := Diff(Schemas{"w.json": []byte(base)}, Schemas{"w.json": []byte(cur)})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range bs {
		out = append(out, b.String())
	}
	return out
}

func TestDiff(t *testing.T) {
	cases := []struct {
		name string
		edit func(string) string
		want string // a substring of the one break; "" for none
	}{
		{"same", func(s string) string { return s }, ""},
		{"new optional field", func(s string) string {
			return strings.Replace(s, `"mode":`, `"extra": { "type": "string" }, "mode":`, 1)
		}, ""},
		{"removed field through a ref", func(s string) string {
			return strings.Replace(s, `, "agent": { "type": "string" }`, ``, 1)
		}, "field steps.agent: removed"},
		{"new required field", func(s string) string {
			return strings.Replace(s, `["name"]`, `["name", "mode"]`, 1)
		}, "field mode: is now required"},
		{"narrower type", func(s string) string {
			return strings.Replace(s, `"name": { "type": "string"`, `"name": { "type": "integer"`, 1)
		}, "field name: type string is no longer accepted"},
		{"wider type", func(s string) string {
			return strings.Replace(s, `"type": "integer", "minimum": 1`, `"type": "number", "minimum": 1`, 1)
		}, ""},
		{"changed pattern", func(s string) string {
			return strings.Replace(s, `^[a-z]+$`, `^[a-z]{3}$`, 1)
		}, "field name: pattern"},
		{"fewer enum values", func(s string) string { return strings.Replace(s, `["a", "b"]`, `["a"]`, 1) }, "value b is no longer accepted"},
		{"more enum values", func(s string) string { return strings.Replace(s, `["a", "b"]`, `["a", "b", "c"]`, 1) }, ""},
		{"higher minimum", func(s string) string { return strings.Replace(s, `"minimum": 1`, `"minimum": 2`, 1) }, "minimum is now 2"},
		{"lower minimum", func(s string) string { return strings.Replace(s, `"minimum": 1`, `"minimum": 0`, 1) }, ""},
		{"new maximum", func(s string) string { return strings.Replace(s, `"minimum": 1`, `"minimum": 1, "maximum": 9`, 1) }, "maximum is now 9"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := diff(t, c.edit(base))
			switch {
			case c.want == "" && len(got) > 0:
				t.Errorf("unexpected: %v", got)
			case c.want != "" && (len(got) != 1 || !strings.Contains(got[0], c.want)):
				t.Errorf("got %v, want one with %q", got, c.want)
			}
		})
	}
}

func TestUnexplained(t *testing.T) {
	b := []Break{{Kind: "workflow", Field: "steps.agent", What: "removed"}}
	entry := func(kind string, version int, field string) []Entry {
		return []Entry{{Kind: kind, Version: version, Field: field}}
	}
	cases := []struct {
		name     string
		released []Entry
		current  []Entry
		bad      bool
	}{
		{"no entry", nil, nil, true},
		{"entry for the field", nil, entry("workflow", 2, "agent"), false},
		{"entry for another field", nil, entry("workflow", 2, "other"), true},
		{"entry for another kind", nil, entry("agent", 2, "agent"), true},
		{"entry from before the release", entry("workflow", 2, "agent"), entry("workflow", 2, "agent"), true},
		{"entry after the release", entry("workflow", 2, "x"), append(entry("workflow", 2, "x"), entry("workflow", 3, "steps.agent")...), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := len(Unexplained(b, c.released, c.current)) > 0; got != c.bad {
				t.Errorf("unexplained = %v, want %v", got, c.bad)
			}
		})
	}
	if a := Advice(b[0], nil); !strings.Contains(a, "steps.agent") || !strings.Contains(a, "version: 2") {
		t.Errorf("advice:\n%s", a)
	}
}
