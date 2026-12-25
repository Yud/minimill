package agents

import (
	"strings"
	"testing"
)

func TestInstructionsNameWaitAndAsk(t *testing.T) {
	got := (&mcpSession{}).instructions()
	for _, tool := range []string{"wait_for", "ask_human"} {
		if !strings.Contains(got, tool) {
			t.Errorf("step instructions don't mention %s: %q", tool, got)
		}
	}
}

func TestInstructionsNameUnavailableTools(t *testing.T) {
	got := (&mcpSession{off: map[string]bool{"ask_human": true}}).instructions()
	if strings.Contains(got, "call ask_human") || !strings.Contains(got, "wait_for") || !strings.Contains(got, "unavailable in this session: ask_human") {
		t.Errorf("instructions = %q", got)
	}
}

func TestInstructionsIncludeNotes(t *testing.T) {
	got := (&mcpSession{notes: []string{"Note one.", "Note two."}}).instructions()
	if !strings.HasSuffix(got, " Note one. Note two.") || !strings.Contains(got, "set_output") {
		t.Errorf("instructions = %q", got)
	}
}
