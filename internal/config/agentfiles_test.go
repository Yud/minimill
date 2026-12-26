package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

func agentInfo(t *testing.T, f fixture, name string) contract.AgentInfo {
	t.Helper()
	all, err := f.reg.Agents("backend")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range all {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("no agent %s in %+v", name, all)
	return contract.AgentInfo{}
}

// TestAgents: listed with the workflows that use them; created, edited
// (permissions kept) and deleted from the GUI, which accepts its own
// edits; a stale or clashing save changes nothing; an agent workflows need
// can't be deleted unless another copy is left.
func TestAgents(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	dev := agentInfo(t, f, "dev")
	if dev.Runtime != "claude-code" || dev.Source.Origin != contract.OriginShared || dev.Instructions != "You write code." ||
		len(dev.UsedBy) != 1 || dev.UsedBy[0] != "fix" || dev.Hash == "" || dev.Overrides != nil {
		t.Fatalf("dev: %+v", dev)
	}

	// Create one in the project.
	made, err := f.reg.SaveAgent("backend", contract.AgentEdit{Origin: contract.OriginProject, Name: "reviewer", Description: "Reviews", Runtime: "claude-code", Instructions: "You review.\r\n"})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(f.home, "work/a/backend/.minimill/agents/reviewer.md")
	if b, _ := os.ReadFile(file); string(b) != "---\nversion: 1\nname: reviewer\ndescription: Reviews\nruntime: claude-code\n---\nYou review.\n" {
		t.Errorf("file:\n%s", b)
	}
	if made.Source.Origin != contract.OriginProject || len(made.UsedBy) != 0 {
		t.Errorf("made: %+v", made)
	}
	if cs, _ := f.reg.Changes("backend"); len(cs) != 0 {
		t.Errorf("a GUI edit is accepted: %+v", cs)
	}
	if _, err := f.reg.SaveAgent("backend", contract.AgentEdit{Origin: contract.OriginProject, Name: "reviewer", Runtime: "codex", Instructions: "x"}); !errors.Is(err, contract.ErrExists) {
		t.Errorf("creating twice: %v", err)
	}

	// Edit it: the permissions the file has are kept.
	f.write(t, "work/a/backend/.minimill/agents/reviewer.md", "---\nname: reviewer\nruntime: claude-code\npermissions: { network: false }\n---\nYou review.\n")
	cur := agentInfo(t, f, "reviewer")
	if _, err := f.reg.SaveAgent("backend", contract.AgentEdit{Origin: contract.OriginProject, Name: "reviewer", Runtime: "codex", Instructions: "Be strict.", Hash: made.Hash}); !errors.Is(err, contract.ErrChanged) {
		t.Errorf("a stale edit: %v", err)
	}
	edited, err := f.reg.SaveAgent("backend", contract.AgentEdit{Origin: contract.OriginProject, Name: "reviewer", Runtime: "codex", Model: "gpt-5", DisableTools: []string{"notion.write", "minimill.ask_human"}, Instructions: "Be strict.", Hash: cur.Hash})
	if err != nil {
		t.Fatal(err)
	}
	if edited.Runtime != "codex" || edited.Model != "gpt-5" || edited.Instructions != "Be strict." || edited.Permissions["network"] != false ||
		len(edited.DisableTools) != 2 || edited.DisableTools[0] != "notion.write" || edited.DisableTools[1] != "minimill.ask_human" {
		t.Errorf("edited: %+v", edited)
	}

	// Invalid: nothing written.
	if _, err := f.reg.SaveAgent("backend", contract.AgentEdit{Origin: contract.OriginProject, Name: "Bad Name", Runtime: "codex", Instructions: "x"}); err == nil {
		t.Error("a bad name was saved")
	}
	var ps contract.Problems
	if _, err := f.reg.SaveAgent("backend", contract.AgentEdit{Origin: contract.OriginProject, Name: "empty", Runtime: "codex"}); !errors.As(err, &ps) || !strings.Contains(err.Error(), "no instructions") {
		t.Errorf("no instructions: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.home, "work/a/backend/.minimill/agents/empty.md")); err == nil {
		t.Error("an invalid agent was written")
	}

	// A project copy of dev overrides yours; deleting it is fine (yours
	// takes over), deleting yours then isn't (fix needs it).
	mine, err := f.reg.SaveAgent("backend", contract.AgentEdit{Origin: contract.OriginProject, Name: "dev", Runtime: "claude-code", Instructions: "You write project code."})
	if err != nil {
		t.Fatal(err)
	}
	if mine.Overrides == nil || mine.Overrides.Origin != contract.OriginShared || mine.UsedBy[0] != "fix" {
		t.Errorf("override: %+v", mine)
	}
	if err := f.reg.DeleteAgent("backend", contract.OriginProject, "dev", "sha256:stale"); !errors.Is(err, contract.ErrChanged) {
		t.Errorf("a stale delete: %v", err)
	}
	if err := f.reg.DeleteAgent("backend", contract.OriginProject, "dev", mine.Hash); err != nil {
		t.Fatal(err)
	}
	var inUse *contract.InUseError
	if err := f.reg.DeleteAgent("backend", contract.OriginShared, "dev", dev.Hash); !errors.As(err, &inUse) || inUse.Workflows[0] != "fix" {
		t.Errorf("deleting an agent fix needs: %v", err)
	}
	if err := f.reg.DeleteAgent("backend", contract.OriginProject, "reviewer", edited.Hash); err != nil {
		t.Fatal(err)
	}
	if cs, _ := f.reg.Changes("backend"); len(cs) != 0 {
		t.Errorf("deletions from the GUI are accepted: %+v", cs)
	}
	if err := f.reg.DeleteAgent("backend", contract.OriginBuiltin, "dev", dev.Hash); err == nil {
		t.Error("a built-in can't be deleted")
	}
}

// TestLimits: limits.agents from your settings and each folder config,
// with where each is set; max_running from an agent's file, kept when the
// agent is saved from the GUI.
func TestLimits(t *testing.T) {
	files := map[string]string{}
	for k, v := range runFiles {
		files[k] = v
	}
	files[".minimill/config.yaml"] += "limits: { agents: 3 }\n"
	files["work/a/.minimill.yaml"] += "limits: { agents: 1 }\n"
	files[".minimill/agents/dev.md"] = "---\nname: dev\nruntime: claude-code\nmax_running: 2\n---\nYou write code.\n"
	f := accepted(t, files, "fix")
	s, err := f.reg.Settings(contract.RepoPath(filepath.Join(f.home, "work/a/backend")))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.AgentLimits) != 2 || s.AgentLimits[0].Max != 3 || s.AgentLimits[1].Max != 1 || string(s.AgentLimits[1].Scope) != filepath.Join(f.home, "work/a") {
		t.Errorf("limits: %+v", s.AgentLimits)
	}
	if snap := snapshotFix(t, f); snap.Agents["dev"].MaxRunning != 2 {
		t.Errorf("max_running: %+v", snap.Agents["dev"])
	}
	dev := agentInfo(t, f, "dev")
	saved, err := f.reg.SaveAgent("backend", contract.AgentEdit{Origin: contract.OriginShared, Name: "dev", Runtime: "claude-code", Instructions: "You write code.", MaxRunning: dev.MaxRunning, Hash: dev.Hash})
	if err != nil || saved.MaxRunning != 2 {
		t.Errorf("saved: %+v, %v", saved, err)
	}
	f.write(t, "work/a/.minimill.yaml", runFiles["work/a/.minimill.yaml"]+"limits: { agents: 0 }\n")
	if _, err := f.reg.Settings(contract.RepoPath(filepath.Join(f.home, "work/a/backend"))); err == nil {
		t.Error("a limit of 0 was accepted")
	}
}

// disable_external_mcps reads as written, false when left out, and saving
// writes it only when it's on.
func TestAgentDisableExternalMCPs(t *testing.T) {
	f := accepted(t, runFiles, "fix")
	for _, tc := range []struct {
		name, line string
		want       bool
	}{{"on", "disable_external_mcps: true\n", true}, {"off", "disable_external_mcps: false\n", false}, {"missing", "", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f.write(t, "work/a/backend/.minimill/agents/mcp.md", "---\nname: mcp\n"+tc.line+"---\nYou work.\n")
			if got := agentInfo(t, f, "mcp"); got.DisableExternalMCPs != tc.want || len(got.Problems) > 0 {
				t.Errorf("%+v, want disable_external_mcps %v", got, tc.want)
			}
		})
	}

	file := filepath.Join(f.home, "work/a/backend/.minimill/agents/mcp.md")
	saved, err := f.reg.SaveAgent("backend", contract.AgentEdit{Origin: contract.OriginProject, Name: "mcp", Instructions: "You work.",
		DisableTools: []string{"linear"}, DisableExternalMCPs: true, Hash: agentInfo(t, f, "mcp").Hash})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "---\nversion: 1\nname: mcp\ndisable_tools:\n- linear\ndisable_external_mcps: true\n---\nYou work.\n" {
		t.Errorf("file:\n%s", b)
	}
	if !saved.DisableExternalMCPs {
		t.Errorf("saved: %+v", saved)
	}
	if _, err := f.reg.SaveAgent("backend", contract.AgentEdit{Origin: contract.OriginProject, Name: "mcp", Instructions: "You work.", Hash: saved.Hash}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); strings.Contains(string(b), "disable_external_mcps") {
		t.Errorf("off is left out:\n%s", b)
	}
}
