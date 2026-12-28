package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing/fstest"

	"github.com/goccy/go-yaml"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

var agentName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

func newLoader(tiers []Tier, opts LoadOptions) *wfLoader {
	l := &wfLoader{tiers: tiers, opts: opts, set: &WorkflowSet{Workflows: map[string]*contract.Workflow{}, Versions: map[string]string{}}}
	l.schemas()
	return l
}

// Agents implements contracts/config.Registry. It reads the files as they
// are now, which is what you edit; runs use the accepted versions, and the
// Workflows page shows any difference.
func (r *Registry) Agents(project string) ([]contract.AgentInfo, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return nil, err
	}
	tiers := r.liveTiers(p)
	where := map[string][]Tier{} // agent name → the tiers that have it, in order
	for _, t := range append(tiers, r.builtinTiers()...) {
		entries, err := fs.ReadDir(t.FS, "agents")
		if err != nil {
			continue
		}
		for _, e := range entries {
			if name, ok := strings.CutSuffix(e.Name(), ".md"); ok && !e.IsDir() {
				if t.Origin == contract.OriginBuiltin && name != "chief-of-staff" {
					continue
				}
				if t.Origin != contract.OriginBuiltin && reservedDefinition("agent:"+name) {
					continue
				}
				where[name] = append(where[name], t)
			}
		}
	}
	used := r.agentUsers(p, tiers)
	settings, _ := r.Settings(p.Path) // a settings problem shows on the settings page
	if settings.Runtime == "" {
		settings.Runtime = contract.DefaultRuntime
	}
	names := make([]string, 0, len(where))
	for n := range where {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]contract.AgentInfo, 0, len(names))
	for _, name := range names {
		info := r.readAgentInfo(where[name][:1], name)
		info.UsedBy = used[name]
		info.RunsOn = info.Runtime
		if info.RunsOn == "" {
			info.RunsOn = settings.Runtime
		}
		if o := settings.Agents[name].Runtime; o != "" {
			info.RunsOn = o
		}
		if info.UsedBy == nil {
			info.UsedBy = []string{}
		}
		out = append(out, info)
	}
	return out, nil
}

func (r *Registry) readAgentInfo(tiers []Tier, name string) contract.AgentInfo {
	file := path.Join("agents", name+".md")
	l := newLoader(tiers, r.loadOptions())
	tier, data, found := l.find(file)
	if !found {
		tier = tiers[0]
	}
	info := contract.AgentInfo{Name: name, Hash: hashBytes(data)}
	if a, ok := l.agent(name, contract.Position{}); ok && a != nil {
		info.Description, info.Runtime, info.Model, info.MaxRunning = a.Description, a.Runtime, a.Model, a.MaxRunning
		info.Permissions, info.DisableTools, info.Instructions, info.Source = a.Permissions, a.DisableTools, a.Instructions, a.Source
		info.DisableExternalMCPs = a.DisableExternalMCPs
	} else {
		info.Source = contract.Source{Origin: tier.Origin, Path: path.Join(tier.Root, file)}
		// It doesn't load: give every field that can still be read,
		// so a fix keeps them.
		front, body, _ := frontMatter(data)
		info.Instructions = strings.TrimSpace(string(body))
		var doc map[string]any
		if yaml.Unmarshal(front, &doc) == nil {
			info.Description, info.Runtime, info.Model = str(doc["description"]), str(doc["runtime"]), str(doc["model"])
			if n, ok := intValue(doc["max_running"]); ok {
				info.MaxRunning = n
			}
			if p, ok := doc["permissions"].(map[string]any); ok {
				info.Permissions, _ = plainJSON(p).(map[string]any)
			}
			for _, t := range asSlice(doc["disable_tools"]) {
				info.DisableTools = append(info.DisableTools, str(t))
			}
			info.DisableExternalMCPs, _ = doc["disable_external_mcps"].(bool)
		}
	}
	if tier.Origin != contract.OriginBuiltin {
		info.Source.Path = filepath.Join(tier.Root, "agents", name+".md")
	}
	info.Problems = l.problems
	return info
}

// agentUsers maps each agent to the workflows whose steps run it, as the
// files are now.
func (r *Registry) agentUsers(_ contract.Project, tiers []Tier) map[string][]string {
	return r.stepUsers(tiers, func(s *contract.Step) []string {
		if s.Agent != nil {
			return []string{s.Agent.Agent}
		}
		return nil
	})
}

// writableTier is where agents you save go: the project's folder.
func (r *Registry) writableTier(p contract.Project, origin contract.Origin) (Tier, error) {
	for _, t := range r.liveTiers(p) {
		if t.Origin == origin && origin != contract.OriginBuiltin {
			return t, nil
		}
	}
	return Tier{}, fmt.Errorf("files are saved in the project's folder (project), not %q", origin)
}

// SaveAgent implements contracts/config.Registry.
func (r *Registry) SaveAgent(project string, e contract.AgentEdit) (contract.AgentInfo, error) {
	p, err := r.usableProject(project)
	if err != nil {
		return contract.AgentInfo{}, err
	}
	if !agentName.MatchString(e.Name) {
		return contract.AgentInfo{}, contract.Problems{{Field: "name", Message: "use lowercase letters, digits, - and _, starting with a letter"}}
	}
	t, err := r.writableTier(p, e.Origin)
	if err != nil {
		return contract.AgentInfo{}, err
	}
	u, _ := unitFor("agent", e.Name)
	file := filepath.Join(t.Root, "agents", e.Name+".md")
	old, err := os.ReadFile(file)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return contract.AgentInfo{}, err
	}
	switch {
	case e.Hash == "" && exists:
		return contract.AgentInfo{}, fmt.Errorf("agent %s in %s: %w", e.Name, t.Root, contract.ErrExists)
	case e.Hash != "" && (!exists || hashBytes(old) != e.Hash):
		return contract.AgentInfo{}, fmt.Errorf("agent %s was changed on disk since you opened it; nothing was saved: %w", e.Name, contract.ErrChanged)
	}
	content, err := renderAgent(e, agentPermissions(old))
	if err != nil {
		return contract.AgentInfo{}, err
	}
	// Validate before writing, as the loader will read it.
	l := newLoader([]Tier{{Origin: e.Origin, FS: fstest.MapFS{u.rel: {Data: content}}, Root: t.Root}}, r.loadOptions())
	a, _ := l.agent(e.Name, contract.Position{})
	if errs := l.problems.Errors(); errs != nil || a == nil {
		return contract.AgentInfo{}, errs
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return contract.AgentInfo{}, err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, content, 0o644); err != nil {
		return contract.AgentInfo{}, err
	}
	if err := os.Rename(tmp, file); err != nil {
		return contract.AgentInfo{}, err
	}
	// Saved from the GUI: accepted, since you made the edit.
	if err := r.accepted.accept(t, u, hashBytes(content)); err != nil {
		return contract.AgentInfo{}, err
	}
	all, err := r.Agents(project)
	if err != nil {
		return contract.AgentInfo{}, err
	}
	for _, in := range all {
		if in.Name == e.Name {
			return in, nil
		}
	}
	return contract.AgentInfo{}, fmt.Errorf("agent %s was saved but isn't listed", e.Name)
}

// agentPermissions is the permissions in an agent file's front matter, or
// nil: saving keeps them as they are.
func agentPermissions(file []byte) any {
	front, _, ok := frontMatter(file)
	if !ok {
		return nil
	}
	var doc map[string]any
	if yaml.Unmarshal(front, &doc) != nil {
		return nil
	}
	return doc["permissions"]
}

// renderAgent writes an agent file: front matter, then the instructions.
func renderAgent(e contract.AgentEdit, perms any) ([]byte, error) {
	front := yaml.MapSlice{{Key: "version", Value: formatVersion}, {Key: "name", Value: e.Name}}
	if e.Description != "" {
		front = append(front, yaml.MapItem{Key: "description", Value: e.Description})
	}
	if e.Runtime != "" {
		front = append(front, yaml.MapItem{Key: "runtime", Value: e.Runtime})
	}
	if e.Model != "" {
		front = append(front, yaml.MapItem{Key: "model", Value: e.Model})
	}
	if e.MaxRunning > 0 {
		front = append(front, yaml.MapItem{Key: "max_running", Value: e.MaxRunning})
	}
	if len(e.DisableTools) > 0 {
		front = append(front, yaml.MapItem{Key: "disable_tools", Value: e.DisableTools})
	}
	if e.DisableExternalMCPs {
		front = append(front, yaml.MapItem{Key: "disable_external_mcps", Value: true})
	}
	if perms != nil {
		front = append(front, yaml.MapItem{Key: "permissions", Value: perms})
	}
	y, err := yaml.Marshal(front)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("---\n")
	b.Write(y)
	b.WriteString("---\n")
	b.WriteString(strings.TrimSpace(strings.ReplaceAll(e.Instructions, "\r\n", "\n")))
	b.WriteString("\n")
	return b.Bytes(), nil
}

// DeleteAgent implements contracts/config.Registry.
func (r *Registry) DeleteAgent(project string, origin contract.Origin, name, hash string) error {
	p, err := r.usableProject(project)
	if err != nil {
		return err
	}
	t, err := r.writableTier(p, origin)
	if err != nil {
		return err
	}
	u, err := unitFor("agent", name)
	if err != nil || !agentName.MatchString(name) {
		return fmt.Errorf("agent %q: not an agent name", name)
	}
	file := filepath.Join(t.Root, "agents", name+".md")
	cur, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("agent %s isn't in %s: %w", name, t.Root, contract.ErrChanged)
	}
	if err != nil {
		return err
	}
	if hashBytes(cur) != hash {
		return fmt.Errorf("agent %s was changed on disk since you looked at it; nothing was deleted: %w", name, contract.ErrChanged)
	}
	// Workflows lose it only if no other copy is left (an override of a
	// built-in can go: the built-in takes over).
	other := false
	for _, ot := range r.liveTiers(p) {
		if ot.Root == t.Root {
			continue
		}
		if _, err := fs.Stat(ot.FS, u.rel); err == nil {
			other = true
		}
	}
	if !other {
		if users := r.agentUsers(p, r.liveTiers(p))[name]; len(users) > 0 {
			return &contract.InUseError{Kind: "agent", Name: name, Workflows: users}
		}
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	return r.accepted.accept(t, u, "")
}
