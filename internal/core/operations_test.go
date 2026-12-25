package core

import (
	"encoding/json"
	"testing"

	"github.com/Yud/minimill/internal/contracts/connector"
)

// TestOperations checks the actions and reads the connector page lists:
// sorted by name, with their descriptions and schemas.
func TestOperations(t *testing.T) {
	t.Parallel()
	in := json.RawMessage(`{"type":"object"}`)
	acts := operations(map[string]connector.Operation{
		"pr.open":    {Description: "Open a PR.", InputSchema: in, OutputSchema: in},
		"pr.comment": {Description: "Comment."},
	})
	if len(acts) != 2 || acts[0].Name != "pr.comment" || acts[0].Description != "Comment." ||
		acts[1].Name != "pr.open" || string(acts[1].InputSchema) != string(in) || string(acts[1].OutputSchema) != string(in) {
		t.Errorf("actions = %+v", acts)
	}
	if got := operations(nil); got == nil || len(got) != 0 {
		t.Errorf("no reads = %#v, want an empty list", got)
	}
}
