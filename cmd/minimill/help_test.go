package main

import (
	"maps"
	"strings"
	"testing"
)

func TestHelpFor(t *testing.T) {
	for _, c := range []struct {
		args string
		want string // the help holds it
		not  string // and doesn't hold this
	}{
		{"", "build and test connectors", "minimill connector new"},
		{"--help", "build and test connectors", "minimill connector new"},
		{"-h", "build and test connectors", "minimill connector new"},
		{"help", "build and test connectors", "minimill connector new"},
		{"stop --help", "minimill stop", "minimill start"},
		{"ui -h", "minimill ui", "minimill stop"},
		{"help stop", "minimill stop", "minimill start"},
		{"start --addr 127.0.0.1:1 --help", "--replace", "minimill stop"},
		{"connector --help", "minimill connector test", "minimill docs"},
		{"connector new my-name --help", "a copy of the SDK", "minimill connector test"},
		{"connector nope --help", "minimill connector list", "minimill docs"},
	} {
		text, asked, err := helpFor(strings.Fields(c.args))
		if err != nil || !asked {
			t.Errorf("%q: asked = %v, err = %v", c.args, asked, err)
			continue
		}
		if !strings.Contains(text, c.want) || strings.Contains(text, c.not) {
			t.Errorf("%q: got\n%s", c.args, text)
		}
	}
	if _, asked, err := helpFor([]string{"nope", "--help"}); !asked || err == nil {
		t.Errorf("nope --help: asked = %v, err = %v", asked, err)
	}
	if _, asked, _ := helpFor([]string{"stop"}); asked {
		t.Error("stop alone asks for no help")
	}
}

// TestOverviewIsComplete: the overview and the full entries name the same
// commands.
func TestOverviewIsComplete(t *testing.T) {
	overview := map[string]bool{}
	for _, line := range strings.Split(overviewText, "\n") {
		if strings.HasPrefix(line, "  ") {
			overview[strings.Fields(line)[0]] = true
		}
	}
	full := map[string]bool{}
	for _, line := range strings.Split(usageText, "\n") {
		if rest, ok := strings.CutPrefix(line, commandStart); ok {
			full[strings.Fields(rest)[0]] = true
		}
	}
	if !maps.Equal(overview, full) {
		t.Errorf("overview: %v\nentries: %v", overview, full)
	}
}

// TestNoArguments: an empty home, so a command that ran anyway would do
// nothing to a real Minimill.
func TestNoArguments(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, name := range []string{"stop", "ui", "version"} {
		if err := run([]string{name, "--hlep"}); err == nil || !strings.Contains(err.Error(), "takes no arguments") {
			t.Errorf("%s --hlep: %v", name, err)
		}
	}
	if err := run([]string{"nope"}); err == nil || !strings.Contains(err.Error(), "minimill --help") {
		t.Errorf("nope: %v", err)
	}
}
