// Package schemadiff finds breaking changes between two versions of the
// file schemas: a removed field, a new required field, or a narrower type,
// enum, pattern or limit. A breaking change is allowed only with a new file
// version and a changelog entry.
package schemadiff

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Schemas are JSON schemas by file name, such as workflow.json.
type Schemas map[string][]byte

// Break is one breaking change.
type Break struct {
	// Kind is the kind of file: the schema's file name without .json.
	Kind string
	// Field is the field's path without list positions, such as steps.agent.
	Field string
	// What says what changed.
	What string
}

func (b Break) String() string { return fmt.Sprintf("%s: field %s: %s", b.Kind, b.Field, b.What) }

// node is what the schemas say about one field, merged over every place
// that describes it (a $ref, an if/then branch, a oneOf case).
type node struct {
	types      map[string]bool
	untyped    bool // no place gives the type
	patterns   map[string]bool
	enums      map[string]bool
	closed     bool // additionalProperties: false
	mins, maxs map[string]float64
}

func newNode() *node {
	return &node{types: map[string]bool{}, patterns: map[string]bool{}, enums: map[string]bool{},
		mins: map[string]float64{}, maxs: map[string]float64{}, untyped: true}
}

// shape is a flattened schema: its fields by path, and which are required.
type shape struct {
	nodes    map[string]*node
	required map[string]bool
}

var (
	minKeys = []string{"minimum", "exclusiveMinimum", "minLength", "minItems", "minProperties"}
	maxKeys = []string{"maximum", "exclusiveMaximum", "maxLength", "maxItems", "maxProperties"}
)

type walker struct {
	docs map[string]map[string]any
	out  *shape
}

func parse(s Schemas) (map[string]map[string]any, error) {
	docs := map[string]map[string]any{}
	for name, data := range s {
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		docs[name] = m
	}
	return docs, nil
}

// resolve follows a $ref such as "#/$defs/step" or
// "workflow.json#/$defs/step". file is the schema the ref is in.
func (w *walker) resolve(file, ref string) (string, map[string]any) {
	f, ptr, _ := strings.Cut(ref, "#")
	if f == "" {
		f = file
	}
	var cur any = w.docs[f]
	for _, p := range strings.Split(strings.TrimPrefix(ptr, "/"), "/") {
		if p == "" {
			continue
		}
		m, _ := cur.(map[string]any)
		cur = m[p]
	}
	m, _ := cur.(map[string]any)
	return f, m
}

func (w *walker) node(path string) *node {
	n := w.out.nodes[path]
	if n == nil {
		n = newNode()
		w.out.nodes[path] = n
	}
	return n
}

// walk adds the schema s, found in file, as the field at path. depth stops
// a reference loop.
func (w *walker) walk(file string, s map[string]any, path string, depth int) {
	if s == nil || depth > 40 {
		return
	}
	if ref, ok := s["$ref"].(string); ok {
		f, target := w.resolve(file, ref)
		w.walk(f, target, path, depth+1)
	}
	n := w.node(path)
	switch t := s["type"].(type) {
	case string:
		n.types[t], n.untyped = true, false
	case []any:
		for _, v := range t {
			if s, ok := v.(string); ok {
				n.types[s] = true
			}
		}
		n.untyped = false
	}
	if p, ok := s["pattern"].(string); ok {
		n.patterns[p] = true
	}
	if v, ok := s["const"]; ok {
		n.enums[fmt.Sprint(v)] = true
	}
	if vs, ok := s["enum"].([]any); ok {
		for _, v := range vs {
			n.enums[fmt.Sprint(v)] = true
		}
	}
	if b, ok := s["additionalProperties"].(bool); ok && !b {
		n.closed = true
	}
	for _, k := range minKeys {
		if v, ok := s[k].(float64); ok {
			n.mins[k] = max(n.mins[k], v)
		}
	}
	for _, k := range maxKeys {
		if v, ok := s[k].(float64); ok {
			if old, seen := n.maxs[k]; !seen || v < old {
				n.maxs[k] = v
			}
		}
	}
	props, _ := s["properties"].(map[string]any)
	for name, sub := range props {
		w.walk(file, asMap(sub), join(path, name), depth+1)
	}
	if req, ok := s["required"].([]any); ok {
		for _, r := range req {
			if name, ok := r.(string); ok {
				w.out.required[join(path, name)] = true
			}
		}
	}
	if sub := asMap(s["items"]); sub != nil {
		w.walk(file, sub, path, depth+1)
	}
	if sub := asMap(s["additionalProperties"]); sub != nil {
		w.walk(file, sub, join(path, "*"), depth+1)
	}
	for _, k := range []string{"allOf", "anyOf", "oneOf"} {
		list, _ := s[k].([]any)
		for _, sub := range list {
			w.walk(file, asMap(sub), path, depth+1)
		}
	}
	for _, k := range []string{"if", "then", "else"} {
		w.walk(file, asMap(s[k]), path, depth+1)
	}
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func flatten(docs map[string]map[string]any, file string) *shape {
	w := &walker{docs: docs, out: &shape{nodes: map[string]*node{}, required: map[string]bool{}}}
	w.walk(file, docs[file], "", 0)
	return w.out
}

// Diff returns the breaking changes from old to cur, sorted. A kind of file
// that is new, or has no schema any more, isn't compared.
func Diff(old, cur Schemas) ([]Break, error) {
	od, err := parse(old)
	if err != nil {
		return nil, err
	}
	cd, err := parse(cur)
	if err != nil {
		return nil, err
	}
	var out []Break
	for file := range od {
		if cd[file] == nil {
			continue
		}
		kind := strings.TrimSuffix(file, ".json")
		add := func(field, what string) { out = append(out, Break{Kind: kind, Field: field, What: what}) }
		o, c := flatten(od, file), flatten(cd, file)
		for path, on := range o.nodes {
			cn := c.nodes[path]
			switch {
			case cn == nil:
				add(path, "removed")
			case path == "":
				compare("(the file)", on, cn, add)
			default:
				compare(path, on, cn, add)
			}
		}
		for path := range c.required {
			if !o.required[path] {
				add(path, "is now required")
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		return a.Kind+"\x00"+a.Field+"\x00"+a.What < b.Kind+"\x00"+b.Field+"\x00"+b.What
	})
	return slices.Compact(out), nil
}

func compare(path string, o, c *node, add func(field, what string)) {
	switch {
	case o.untyped && !c.untyped:
		add(path, "now has a type ("+setList(c.types)+"), and it had none")
	case !o.untyped && !c.untyped:
		for _, t := range sortedKeys(o.types) {
			if !c.types[t] && !(t == "integer" && c.types["number"]) {
				add(path, fmt.Sprintf("type %s is no longer accepted", t))
			}
		}
	}
	for _, p := range sortedKeys(c.patterns) {
		if !o.patterns[p] {
			add(path, fmt.Sprintf("pattern %q is new or changed", p))
		}
	}
	if len(o.enums) > 0 {
		for _, v := range sortedKeys(o.enums) {
			if len(c.enums) > 0 && !c.enums[v] {
				add(path, fmt.Sprintf("value %s is no longer accepted", v))
			}
		}
	} else if len(c.enums) > 0 {
		add(path, "now accepts only "+setList(c.enums))
	}
	if c.closed && !o.closed {
		add(path, "no longer accepts other fields")
	}
	for _, k := range minKeys {
		if cv, ok := c.mins[k]; ok && cv > o.mins[k] {
			add(path, fmt.Sprintf("%s is now %v", k, cv))
		}
	}
	for _, k := range maxKeys {
		if cv, ok := c.maxs[k]; ok {
			if ov, had := o.maxs[k]; !had || cv < ov {
				add(path, fmt.Sprintf("%s is now %v", k, cv))
			}
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func setList(m map[string]bool) string { return strings.Join(sortedKeys(m), ", ") }

// Entry is the part of a changelog entry that matters here.
type Entry struct {
	Kind    string `yaml:"kind"`
	Version int    `yaml:"version"`
	Field   string `yaml:"field"`
}

func (e Entry) matches(field string) bool {
	return field == e.Field || strings.HasSuffix(field, "."+e.Field)
}

// Version is a kind's current format version: the newest version in the
// changelog, or 1.
func Version(kind string, changelog []Entry) int {
	v := 1
	for _, e := range changelog {
		if e.Kind == kind {
			v = max(v, e.Version)
		}
	}
	return v
}

// Unexplained returns the breaks that the changelog doesn't excuse. A break
// is excused when its kind's version went up since the release and the
// changelog has an entry for the field at a version after the release's.
func Unexplained(breaks []Break, released, current []Entry) []Break {
	var out []Break
	for _, b := range breaks {
		was := Version(b.Kind, released)
		explained := false
		for _, e := range current {
			if e.Kind == b.Kind && e.Version > was && e.matches(b.Field) {
				explained = true
			}
		}
		if !explained {
			out = append(out, b)
		}
	}
	return out
}

// Advice tells what to do about an unexplained break.
func Advice(b Break, released []Entry) string {
	next := Version(b.Kind, released) + 1
	return fmt.Sprintf(`%s
  Old %s files may stop loading. To make this change:
  1. Raise the %s format version to %d (formatVersion in internal/config/yamlfile.go).
  2. Add an entry to shipped/docs/changelog.yaml:
       - kind: %s
         version: %d
         field: %s
         what: <what changed>
         fix: <how to fix an old file>
  3. Add sample files for version %d in internal/config/testdata/formats/%s/v%d.
  Or undo the change. See "Breaking changes to a file format" in guides/backend.md.`,
		b, b.Kind, b.Kind, next, b.Kind, next, b.Field, next, b.Kind, next)
}
