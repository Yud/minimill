package config

import (
	"bytes"
	"path"
	"strings"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// loadAgent finds agents/<name>.md in tiers and reads it: YAML front matter
// between --- lines, then the instructions.
func (l *wfLoader) agent(name string, at contract.Position) (*contract.Agent, bool) {
	file := path.Join("agents", name+".md")
	tier, data, ok := l.find(file)
	if !ok {
		l.add(at, "agent", "agent %s not found in %s. Use Import to add it", name, l.where())
		return nil, false
	}
	where := path.Join(tier.Root, file)
	if tier.Origin != contract.OriginBuiltin && reservedDefinition("agent:"+name) {
		l.add(contract.Position{File: where}, "name", "agent %s is reserved by Minimill", name)
		return nil, false
	}
	l.set.Versions["agent:"+name] = hashBytes(data)
	front, body, ok := frontMatter(data)
	if !ok {
		l.add(contract.Position{File: where, Line: 1}, "", "an agent file starts with front matter between --- lines")
		return nil, false
	}
	yf, problems := parseYAML(where, front, l.agentSchema)
	for i := range problems {
		if problems[i].Line > 0 {
			problems[i].Line++ // the front matter starts on line 2
		}
	}
	if problems != nil {
		l.problems = append(l.problems, problems...)
		return nil, false
	}
	for _, w := range yf.warnings {
		if w.Line > 0 {
			w.Line++
		}
		l.problems = append(l.problems, w)
	}
	doc, _ := yf.doc.(map[string]any)
	a := &contract.Agent{
		Name:         str(doc["name"]),
		Description:  str(doc["description"]),
		Runtime:      str(doc["runtime"]),
		Model:        str(doc["model"]),
		Instructions: strings.TrimSpace(string(body)),
		Source:       contract.Source{Origin: tier.Origin, Path: where},
	}
	if n, ok := intValue(doc["max_running"]); ok {
		a.MaxRunning = n
	}
	if p, ok := doc["permissions"].(map[string]any); ok {
		a.Permissions = plainJSON(p).(map[string]any)
	}
	for _, t := range asSlice(doc["disable_tools"]) {
		a.DisableTools = append(a.DisableTools, str(t))
	}
	a.DisableExternalMCPs, _ = doc["disable_external_mcps"].(bool)
	if a.Name != name {
		p := yf.pos([]string{"name"})
		p.Line++
		l.add(p, "name", "is %q, but the file is %s.md; they must match", a.Name, name)
	}
	if a.Instructions == "" {
		l.add(contract.Position{File: where}, "", "the agent has no instructions after its front matter")
	}
	return a, true
}

// frontMatter splits "---\n<yaml>\n---\n<body>".
func frontMatter(data []byte) (front, body []byte, ok bool) {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(data, []byte("---\n")) {
		return nil, nil, false
	}
	rest := data[4:]
	end := bytes.Index(rest, []byte("\n---\n"))
	switch {
	case end >= 0:
		return rest[:end+1], rest[end+5:], true
	case bytes.HasSuffix(rest, []byte("\n---")):
		return rest[:len(rest)-3], nil, true
	}
	return nil, nil, false
}

// agents loads every agent the set's steps name.
func (l *wfLoader) agents(set *WorkflowSet) map[string]*contract.Agent {
	out := map[string]*contract.Agent{}
	visit := func(s *contract.Step) {
		if s == nil || s.Agent == nil {
			return
		}
		if _, seen := out[s.Agent.Agent]; seen {
			return
		}
		if a, ok := l.agent(s.Agent.Agent, s.Pos); ok {
			out[s.Agent.Agent] = a
		} else {
			out[s.Agent.Agent] = nil
		}
	}
	for _, name := range sortedKeys(set.Workflows) {
		for i := range set.Workflows[name].Steps {
			s := &set.Workflows[name].Steps[i]
			visit(s)
			for j := range s.Branch {
				visit(s.Branch[j].Step)
			}
		}
	}
	for k, v := range out {
		if v == nil {
			delete(out, k)
		}
	}
	return out
}
