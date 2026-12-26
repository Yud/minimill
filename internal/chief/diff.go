package chief

import (
	"fmt"
	"sort"
	"strings"

	udiff "github.com/aymanbagabas/go-udiff"
	"github.com/goccy/go-yaml"

	configc "github.com/Yud/minimill/internal/contracts/config"
)

// A proposal's diff is a unified diff (one section per file, with
// a/ and b/ headers, as git writes it) from what's there now to what
// applying it would save, so the GUI shows it the way it shows a run's
// diff.

// changeSetDiff is a change set's diff, each folder's files under its
// name, the workflow first, then the agents (agents holds those as they
// are now).
func changeSetDiff(changes []configc.WorkflowChange, current map[string][]configc.WorkflowFile, agents map[string]*configc.AgentInfo) string {
	var b strings.Builder
	for _, ch := range changes {
		if ch.Edit != nil {
			b.WriteString(prefixed("agents", agentDiff(agents[ch.Name], *ch.Edit)))
			continue
		}
		var next []configc.WorkflowFile
		if !ch.Delete {
			next = ch.Files
		}
		b.WriteString(prefixed(ch.Name, workflowDiff(current[ch.Name], next)))
	}
	return b.String()
}

// prefixed puts a folder's diff under its name: a/x becomes a/<name>/x.
func prefixed(name, diff string) string {
	if diff == "" {
		return ""
	}
	r := strings.NewReplacer(" a/", " a/"+name+"/", " b/", " b/"+name+"/", "--- a/", "--- a/"+name+"/", "+++ b/", "+++ b/"+name+"/")
	var out []string
	for _, l := range strings.SplitAfter(diff, "\n") {
		if strings.HasPrefix(l, "diff --git ") || strings.HasPrefix(l, "--- a/") || strings.HasPrefix(l, "+++ b/") {
			l = r.Replace(l)
		}
		out = append(out, l)
	}
	return strings.Join(out, "")
}

// workflowDiff compares a workflow's folder now (nil for a new one) with
// the proposed one.
func workflowDiff(cur, next []configc.WorkflowFile) string {
	old := map[string]string{}
	for _, f := range cur {
		old[f.Path] = f.Content
	}
	now := map[string]string{}
	for _, f := range next {
		now[f.Path] = f.Content
	}
	var paths []string
	for p := range old {
		paths = append(paths, p)
	}
	for p := range now {
		if _, ok := old[p]; !ok {
			paths = append(paths, p)
		}
	}
	sort.Slice(paths, func(i, j int) bool {
		// workflow.yaml first, like the editor's tabs.
		if (paths[i] == "workflow.yaml") != (paths[j] == "workflow.yaml") {
			return paths[i] == "workflow.yaml"
		}
		return paths[i] < paths[j]
	})
	var b strings.Builder
	for _, p := range paths {
		a, okA := old[p]
		n, okN := now[p]
		b.WriteString(fileDiff(p, a, n, okA, okN))
	}
	return b.String()
}

// fileDiff is one file's section, or "" when it's the same.
func fileDiff(path, old, next string, existed, exists bool) string {
	if existed && exists && old == next {
		return ""
	}
	from, to := "a/"+path, "b/"+path
	if !existed {
		from = "/dev/null"
	}
	if !exists {
		to = "/dev/null"
	}
	d := udiff.Unified(from, to, withNewline(old), withNewline(next))
	if d == "" {
		return ""
	}
	head := fmt.Sprintf("diff --git a/%s b/%s\n", path, path)
	switch {
	case !existed:
		head += "new file mode 100644\n"
	case !exists:
		head += "deleted file mode 100644\n"
	}
	return head + d
}

func withNewline(s string) string {
	if s != "" && !strings.HasSuffix(s, "\n") {
		return s + "\n"
	}
	return s
}

// agentText writes an agent's fields as its file would hold them, to
// compare two versions.
func agentText(description, runtime, model string, maxRunning int, disableTools []string, disableExternalMCPs bool, instructions string) string {
	var b strings.Builder
	b.WriteString("---\n")
	if description != "" {
		fmt.Fprintf(&b, "description: %s\n", description)
	}
	if runtime != "" {
		fmt.Fprintf(&b, "runtime: %s\n", runtime)
	}
	if model != "" {
		fmt.Fprintf(&b, "model: %s\n", model)
	}
	if maxRunning > 0 {
		fmt.Fprintf(&b, "max_running: %d\n", maxRunning)
	}
	if len(disableTools) > 0 {
		fmt.Fprintf(&b, "disable_tools: [%s]\n", strings.Join(disableTools, ", "))
	}
	if disableExternalMCPs {
		b.WriteString("disable_external_mcps: true\n")
	}
	b.WriteString("---\n")
	b.WriteString(instructions)
	return b.String()
}

// agentDiff compares an agent now (nil for a new one) with the proposed
// one.
func agentDiff(cur *configc.AgentInfo, next configc.AgentEdit) string {
	path := next.Name + ".md"
	to := agentText(next.Description, next.Runtime, next.Model, next.MaxRunning, next.DisableTools, next.DisableExternalMCPs, next.Instructions)
	if cur == nil {
		return fileDiff(path, "", to, false, true)
	}
	from := agentText(cur.Description, cur.Runtime, cur.Model, cur.MaxRunning, cur.DisableTools, cur.DisableExternalMCPs, cur.Instructions)
	return fileDiff(path, from, to, true, true)
}

// settingsDiff compares the project's settings now with the proposed
// ones, both written the same way, so only what changed shows.
func settingsDiff(project string, cur, next map[string]any) string {
	path := project + ".yaml"
	text := func(m map[string]any) string {
		if len(m) == 0 {
			return ""
		}
		b, err := yaml.MarshalWithOptions(m, yaml.IndentSequence(true))
		if err != nil {
			return fmt.Sprintf("# can't show: %v\n", err)
		}
		return string(b)
	}
	from := text(cur)
	return fileDiff(path, from, text(next), from != "", true)
}
