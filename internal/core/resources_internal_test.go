package core

import (
	"encoding/json"
	"testing"

	"github.com/Yud/minimill/internal/contracts/connector"
)

func TestManifestCreated(t *testing.T) {
	t.Parallel()
	m := connector.Manifest{
		Resources: map[string]connector.Resource{"mr": {Ref: "gitlab:{project...}!{iid}", Title: "MR !{number}"}},
		Actions:   map[string]connector.Operation{"mr.open": {Creates: "mr"}, "note.add": {}},
	}
	out := json.RawMessage(`{"number": 12, "url": "https://gitlab.com/acme/app/-/merge_requests/12", "resource": "gitlab:acme/app!12", "created": false}`)
	r, ok := manifestCreated(m, "mr.open", out)
	if !ok || r.Title != "MR !12" || r.Ref != "gitlab:acme/app!12" || r.URL != "https://gitlab.com/acme/app/-/merge_requests/12" {
		t.Fatalf("created = %+v, %v", r, ok)
	}
	// A field the title needs is missing: the ref stands in.
	if r, _ := manifestCreated(m, "mr.open", json.RawMessage(`{"url": "https://gitlab.com/x", "resource": "gitlab:acme/app!12"}`)); r.Title != "gitlab:acme/app!12" {
		t.Fatalf("title = %q", r.Title)
	}
	for name, c := range map[string]struct {
		op  string
		out string
	}{
		"an action that creates nothing": {"note.add", string(out)},
		"no resource":                    {"mr.open", `{"url": "https://gitlab.com/x"}`},
		"an http link":                   {"mr.open", `{"url": "http://gitlab.com/x", "resource": "gitlab:acme/app!12"}`},
	} {
		if r, ok := manifestCreated(m, c.op, json.RawMessage(c.out)); ok {
			t.Errorf("%s: recorded %+v", name, r)
		}
	}
}
