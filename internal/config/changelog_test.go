package config_test

import (
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/config"
)

const testChangelog = `changes:
  - kind: workflow
    version: 2
    field: steps.bogus
    what: bogus was removed.
    fix: Delete bogus.
  - kind: workflow
    version: 2
    field: steps.shell
    what: shell now runs in the repo folder.
    new_meaning: true
`

// useChangelog makes a Registry, which sets the changelog the loader quotes,
// and clears it after the test.
func useChangelog(t *testing.T, data string) {
	t.Helper()
	if _, err := config.New(config.Options{Home: t.TempDir(), Changelog: []byte(data)}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { config.New(config.Options{Home: t.TempDir()}) })
}

func TestChangelog(t *testing.T) {
	useChangelog(t, testChangelog)
	wf := func(version, step string) map[string]string {
		return map[string]string{"workflows/w/workflow.yaml": version + "name: w\nsteps:\n  - { id: a, " + step + " }\n"}
	}
	cases := []struct {
		name    string
		files   map[string]string
		want    []string
		notWant []string
	}{
		{"old file quotes the change", wf("", "shell: make, bogus: 1"),
			[]string{"steps[0].bogus: unknown field", "changed in format version 2: bogus was removed. To fix: Delete bogus."}, nil},
		{"other field is plain", wf("", "shell: make, other: 1"),
			[]string{"steps[0].other: unknown field"}, []string{"changed in format version"}},
		{"old file that fits loads silently", wf("", "action: x.y"), nil, []string{"format version", "warning"}},
		{"new meaning warns an old file", wf("", "shell: make"),
			[]string{"warning", "steps[0].shell", "means something else now", "shell now runs in the repo folder"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := load(t, c.files, config.LoadOptions{})
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("problems:\n%s\nwant one containing %q", got, w)
				}
			}
			for _, w := range c.notWant {
				if strings.Contains(got, w) {
					t.Errorf("problems:\n%s\nwant none containing %q", got, w)
				}
			}
		})
	}
}

func TestChangelogInvalid(t *testing.T) {
	_, err := config.New(config.Options{Home: t.TempDir(), Changelog: []byte("changes:\n  - { kind: workflow, version: 1, field: a, what: b }\n")})
	if err == nil {
		t.Fatal("an entry at version 1 should be refused")
	}
	config.New(config.Options{Home: t.TempDir()})
}
