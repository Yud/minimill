package config

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"
	stdatomic "sync/atomic"

	"github.com/goccy/go-yaml"
	"github.com/santhosh-tekuri/jsonschema/v6"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// Change is one entry of the format changelog: a breaking change to a kind
// of file.
type Change struct {
	// Kind is the kind of file: workflow, agent, shared_step,
	// folder_config, projects or triggers (the schema's file name).
	Kind string `yaml:"kind"`
	// Version is the format version that made the change. A file older
	// than this is affected.
	Version int `yaml:"version"`
	// Field is the field's path without list positions, such as
	// steps.agent. A short path matches any field that ends with it.
	Field string `yaml:"field"`
	// What says what changed.
	What string `yaml:"what"`
	// Fix says how to fix an old file.
	Fix string `yaml:"fix"`
	// NewMeaning is true if the field still loads but means something
	// else now. Older files that use it get a warning.
	NewMeaning bool `yaml:"new_meaning"`
}

// changelog is the changelog the loader quotes. New sets it from
// Options.Changelog.
var changelog stdatomic.Pointer[[]Change]

// parseChangelog reads the changelog data: a mapping with a changes list.
func parseChangelog(data []byte) ([]Change, error) {
	var f struct {
		Changes []Change `yaml:"changes"`
	}
	if err := yaml.UnmarshalWithOptions(data, &f, yaml.Strict()); err != nil {
		return nil, fmt.Errorf("format changelog: %w", err)
	}
	for i, c := range f.Changes {
		if c.Kind == "" || c.Version < 2 || c.Field == "" || c.What == "" {
			return nil, fmt.Errorf("format changelog: entry %d needs a kind, a version of 2 or more, a field and what changed", i+1)
		}
	}
	return f.Changes, nil
}

// schemaKind is the kind of file a schema is for.
func schemaKind(s *jsonschema.Schema) string {
	if s == nil {
		return ""
	}
	loc, _, _ := strings.Cut(s.Location, "#")
	return strings.TrimSuffix(path.Base(loc), ".json")
}

// fileVersion is the format version a file says it has: 1 without one.
func fileVersion(doc any) int64 {
	m, _ := doc.(map[string]any)
	if n, ok := m["version"].(json.Number); ok {
		if v, err := n.Int64(); err == nil {
			return v
		}
	}
	return 1
}

// plainField drops list positions: [2].repo and steps[0].agent become repo
// and steps.agent.
func plainField(loc []string) string {
	var parts []string
	for _, p := range loc {
		if !isIndex(p) {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ".")
}

func (c Change) matches(field string) bool {
	return field == c.Field || strings.HasSuffix(field, "."+c.Field)
}

// changesFor returns the entries for a kind of file that are newer than the
// file's version and match field.
func changesFor(kind string, version int64, field string) []Change {
	list := changelog.Load()
	if list == nil || field == "" {
		return nil
	}
	var out []Change
	for _, c := range *list {
		if c.Kind == kind && int64(c.Version) > version && c.matches(field) {
			out = append(out, c)
		}
	}
	return out
}

// quote renders entries to append to an error or warning.
func quote(cs []Change) string {
	var b strings.Builder
	for _, c := range cs {
		fmt.Fprintf(&b, "; changed in format version %d: %s", c.Version, c.What)
		if c.Fix != "" {
			fmt.Fprintf(&b, " To fix: %s", c.Fix)
		}
	}
	return b.String()
}

// meaningWarnings warns about each field an older file uses that has a new
// meaning in a newer format.
func (yf *yamlFile) meaningWarnings(kind string) contract.Problems {
	list := changelog.Load()
	if list == nil || kind == "" {
		return nil
	}
	version := fileVersion(yf.doc)
	var out contract.Problems
	for _, c := range *list {
		if c.Kind != kind || !c.NewMeaning || int64(c.Version) <= version {
			continue
		}
		for _, loc := range findField(yf.doc, nil, c) {
			out = append(out, contract.Problem{Position: yf.pos(loc), Field: fieldPath(loc), Warning: true,
				Message: fmt.Sprintf("this file is format version %d, and this field means something else now%s", version, quote([]Change{c}))})
		}
	}
	return out
}

// findField returns the locations in v of the fields c matches.
func findField(v any, loc []string, c Change) [][]string {
	var out [][]string
	switch n := v.(type) {
	case map[string]any:
		for k, child := range n {
			l := at(loc, k)
			if c.matches(plainField(l)) {
				out = append(out, l)
			}
			out = append(out, findField(child, l, c)...)
		}
	case []any:
		for i, child := range n {
			out = append(out, findField(child, at(loc, fmt.Sprint(i)), c)...)
		}
	}
	return out
}
