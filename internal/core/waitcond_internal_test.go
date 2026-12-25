package core

import "testing"

// The reference of a ticket is made from what the tracker's ticket.get
// returns, for a web address or a key alike: the tracker reads both and
// returns the same fields. Linear names a ticket by its id, which isn't its
// key, so the key MIN-62 alone wouldn't be a reference its watch accepts.
func TestFillRef(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, pattern string
		ticket        map[string]any
		ref, missing  string
	}{
		{"linear", "linear:{id}", map[string]any{"key": "MIN-62", "id": "9c2f7a52-3b1e-4d0a-8f67-2a1b3c4d5e6f", "url": "https://linear.app/acme/issue/MIN-62/x"}, "linear:9c2f7a52-3b1e-4d0a-8f67-2a1b3c4d5e6f", ""},
		{"jira", "jira:{key}", map[string]any{"key": "ACME-7", "url": "https://acme.atlassian.net/browse/ACME-7"}, "jira:ACME-7", ""},
		{"asana", "asana:{key}", map[string]any{"key": "1209876543", "url": "https://app.asana.com/0/1/1209876543"}, "asana:1209876543", ""},
		{"linear without an id", "linear:{id}", map[string]any{"key": "MIN-62"}, "linear:", "id"},
	} {
		ref, missing := fillRef(c.pattern, c.ticket)
		if ref != c.ref || missing != c.missing {
			t.Errorf("%s: fillRef = %q, missing %q; want %q, %q", c.name, ref, missing, c.ref, c.missing)
		}
	}
}
