package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/goccy/go-yaml"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// topLevel is the order new top-level keys are written in.
var topLevel = []string{"version", "runtime", "git", "connectors", "env", "agents", "workflows", "limits", "base", "commands", "setup"}

// ProjectSettings returns a project's own settings file and the settings
// that apply to it. A moved project's settings can still be read.
func (r *Registry) ProjectSettings(project string) (contract.ProjectSettings, error) {
	p, err := r.Project(project)
	if err != nil {
		return contract.ProjectSettings{}, err
	}
	file := r.ProjectSettingsFile(p)
	out := contract.ProjectSettings{StrictUnavailable: r.StrictUnavailable, Project: p.Name, File: file, Settings: map[string]any{}}
	data, err := os.ReadFile(file)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return out, err
	default:
		out.Hash, out.YAML = hashBytes(data), string(data)
		if yf, _ := parseYAML(file, data, r.folder); yf != nil {
			if m, ok := plainJSON(yf.doc).(map[string]any); ok {
				out.Settings = m
			}
		}
	}
	s, err := r.Settings(p.Path)
	var ps contract.Problems
	switch {
	case errors.As(err, &ps):
		out.Problems = ps
	case err != nil:
		return out, err
	default:
		out.Effective = &s
		out.Detected = detected(string(p.Path), s.Repo.Commands)
	}
	return out, nil
}

// SaveProjectSettings replaces a project's settings with settings, keeping
// the file's comments and key order. hash is the version you edited, or
// empty to create the file. Invalid settings are returned as Problems and
// nothing is written; ErrChanged if the file changed since.
func (r *Registry) SaveProjectSettings(project string, settings map[string]any, hash string) (contract.ProjectSettings, error) {
	return r.writeProjectSettings(project, hash, func(old []byte) ([]byte, error) {
		if _, ok := settings["version"]; !ok && len(settings) > 0 {
			settings = maps.Clone(settings)
			settings["version"] = formatVersion
		}
		return renderSettings(old, settings)
	})
}

// ImportProjectSettings replaces a project's settings with a settings file
// as written, such as one exported from another project.
func (r *Registry) ImportProjectSettings(project string, data []byte, hash string) (contract.ProjectSettings, error) {
	return r.writeProjectSettings(project, hash, func([]byte) ([]byte, error) { return data, nil })
}

func (r *Registry) writeProjectSettings(project, hash string, render func(old []byte) ([]byte, error)) (contract.ProjectSettings, error) {
	r.projectsMu.Lock()
	defer r.projectsMu.Unlock()
	p, err := r.Project(project)
	if err != nil {
		return contract.ProjectSettings{}, err
	}
	file := r.ProjectSettingsFile(p)
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return contract.ProjectSettings{}, err
	}
	current := ""
	if err == nil {
		current = hashBytes(old)
	}
	if current != hash {
		if hash == "" {
			return contract.ProjectSettings{}, fmt.Errorf("%s: %w", file, contract.ErrExists)
		}
		return contract.ProjectSettings{}, fmt.Errorf("%s: %w", file, contract.ErrChanged)
	}
	data, err := render(old)
	if err != nil {
		return contract.ProjectSettings{}, err
	}
	if problems := r.checkProjectFile(file, old, data); problems != nil {
		return contract.ProjectSettings{}, problems
	}
	_, before := r.allFiles(nil)
	if err := r.ensureProjectDir(p); err != nil {
		return contract.ProjectSettings{}, err
	}
	if err := writeFile(file, data); err != nil {
		return contract.ProjectSettings{}, err
	}
	// A secret this file shares with a folder config only shows up next
	// to the other files, and base_from_ticket's field is checked against
	// the tracker the layered settings give: if the new version adds such
	// a problem, put the old one back.
	_, after := r.allFiles(nil)
	var mine contract.Problems
	for _, pr := range after.Errors() {
		if !slices.Contains(before, pr) {
			mine = append(mine, pr)
		}
	}
	if mine == nil {
		if yf, _ := parseYAML(file, data, r.folder); yf != nil {
			mine = r.checkBaseField(p.Path, yf)
		}
	}
	if mine != nil {
		if old == nil {
			_ = os.Remove(file)
		} else {
			_ = writeFile(file, old)
		}
		return contract.ProjectSettings{}, mine
	}
	return r.ProjectSettings(p.Name)
}

// checkProjectFile checks a project's settings before they're written.
func (r *Registry) checkProjectFile(file string, old, data []byte) contract.Problems {
	yf, problems := parseYAML(file, data, r.folder)
	if problems.Errors() != nil {
		return problems.Errors()
	}
	doc, _ := yf.doc.(map[string]any)
	if r.StrictUnavailable != "" && doc["strict"] == true {
		previous, _ := parseYAML(file, old, r.folder)
		var before map[string]any
		if previous != nil {
			before, _ = previous.doc.(map[string]any)
		}
		if before["strict"] != true {
			return contract.Problems{{Position: yf.pos([]string{"strict"}), Field: "strict", Message: r.StrictUnavailable}}
		}
	}
	if doc["repos"] != nil {
		return contract.Problems{{Position: yf.pos([]string{"repos"}), Field: "repos",
			Message: "a project's settings are already about one repo: put its settings at the top level"}}
	}
	return append(r.checkRefs(configFile{yamlFile: yf}), checkBaseRegex(yf)...).Errors()
}

func writeFile(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// renderSettings writes settings as YAML, keeping old's comments and the
// order of its keys; new keys follow, top-level ones in topLevel's order.
func renderSettings(old []byte, settings map[string]any) ([]byte, error) {
	if len(settings) == 0 {
		return nil, nil
	}
	cm := yaml.CommentMap{}
	var order *ordered
	if len(bytes.TrimSpace(old)) > 0 {
		var prev yaml.MapSlice
		if err := yaml.UnmarshalWithOptions(old, &prev, yaml.CommentToMap(cm), yaml.UseOrderedMap()); err == nil {
			order = orderOf(prev)
		}
	}
	return yaml.MarshalWithOptions(toYAML(settings, order, true), yaml.WithComment(cm), yaml.IndentSequence(true))
}

// ordered is the key order of a mapping in the old file, and of the
// mappings inside it.
type ordered struct {
	keys []string
	sub  map[string]*ordered
}

func orderOf(m yaml.MapSlice) *ordered {
	o := &ordered{sub: map[string]*ordered{}}
	for _, it := range m {
		k := fmt.Sprint(it.Key)
		o.keys = append(o.keys, k)
		if inner, ok := it.Value.(yaml.MapSlice); ok {
			o.sub[k] = orderOf(inner)
		}
	}
	return o
}

// toYAML turns JSON values into YAML ones, with mappings in order.
func toYAML(v any, order *ordered, top bool) any {
	switch v := v.(type) {
	case map[string]any:
		var keys []string
		if order != nil {
			for _, k := range order.keys {
				if _, ok := v[k]; ok {
					keys = append(keys, k)
				}
			}
		}
		var rest []string
		for k := range v {
			if !slices.Contains(keys, k) {
				rest = append(rest, k)
			}
		}
		rank := func(k string) int {
			if i := slices.Index(topLevel, k); top && i >= 0 {
				return i
			}
			return len(topLevel)
		}
		sort.Slice(rest, func(i, j int) bool {
			if a, b := rank(rest[i]), rank(rest[j]); a != b {
				return a < b
			}
			return rest[i] < rest[j]
		})
		out := yaml.MapSlice{}
		for _, k := range append(keys, rest...) {
			var sub *ordered
			if order != nil {
				sub = order.sub[k]
			}
			out = append(out, yaml.MapItem{Key: k, Value: toYAML(v[k], sub, false)})
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = toYAML(x, nil, false)
		}
		return out
	case float64:
		// JSON has no integers: 2 arrives as 2.0, and is written as 2.
		if v == math.Trunc(v) && math.Abs(v) < 1<<53 {
			return int64(v)
		}
		return v
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		f, _ := v.Float64()
		return f
	}
	return v
}
