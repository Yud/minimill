package config_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/config"
)

func TestStrictIsAProjectSetting(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/api }\n- { path: ~/work/web }\n",
		"work/api/.git/":          "",
		"work/web/.git/":          "",
	})
	if s, err := f.reg.Settings(f.path("work/api")); err != nil || s.Strict {
		t.Fatalf("off by default: %v, %v", s.Strict, err)
	}
	ps, err := f.reg.ProjectSettings("api")
	if err != nil {
		t.Fatal(err)
	}
	ps, err = f.reg.SaveProjectSettings("api", map[string]any{"strict": true}, ps.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if !ps.Effective.Strict {
		t.Error("strict: true saved, but not on")
	}
	if s, _ := f.reg.Settings(f.path("work/web")); s.Strict {
		t.Error("another project is strict too")
	}
	if _, err := f.reg.SaveProjectSettings("api", map[string]any{"strict": "yes"}, ps.Hash); err == nil {
		t.Error("strict: yes was saved")
	}
}

func TestKeepRunData(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/api }\n",
		"work/api/.git/":          "",
	})
	check := func(value any, days int, forever bool) {
		t.Helper()
		ps, err := f.reg.ProjectSettings("api")
		if err != nil {
			t.Fatal(err)
		}
		settings := map[string]any{}
		if value != nil {
			settings["keep_run_data"] = value
		}
		ps, err = f.reg.SaveProjectSettings("api", settings, ps.Hash)
		if err != nil {
			t.Fatalf("keep_run_data: %v: %v", value, err)
		}
		if got := ps.Effective; got.KeepRunDays != days || got.KeepRunForever != forever {
			t.Errorf("keep_run_data %v: %d days, forever %v", value, got.KeepRunDays, got.KeepRunForever)
		}
	}
	check(nil, contract.DefaultKeepRunDays, false)
	check(10, 10, false)
	check("forever", 0, true)
	check(1, 1, false)
	for _, bad := range []any{0, -3, 1.5, "soon", true} {
		ps, _ := f.reg.ProjectSettings("api")
		if _, err := f.reg.SaveProjectSettings("api", map[string]any{"keep_run_data": bad}, ps.Hash); err == nil {
			t.Errorf("keep_run_data: %v was saved", bad)
		}
	}
}

func TestStrictInAFolderConfig(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/api }\n",
		"work/api/.git/":          "",
		"work/.minimill.yaml":     "strict: true\n",
	})
	if _, err := f.reg.Settings(f.path("work/api")); err == nil || !strings.Contains(err.Error(), "strict is a project's setting") {
		t.Fatalf("want a problem with a folder config's strict, got %v", err)
	}
}

// A runtime's login is a secret reference, declared like a connector's
// credential, and an inner config replaces it as a whole.
func TestRuntimeLogin(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/config.yaml": "runtimes:\n  claude-code:\n    login: { kind: api_key, ref: \"env://ANTHROPIC_KEY\" }\n",
		"work/a/.minimill.yaml": "runtimes:\n  claude-code:\n    login: { kind: oauth_token, ref: \"env://CLAUDE_TOKEN\" }\n",
		"work/a/backend/.git/":  "",
		"work/b/.git/":          "",
	})
	s, err := f.reg.Settings(f.path("work/a/backend"))
	if err != nil {
		t.Fatal(err)
	}
	want := contract.RuntimeLogin{Kind: "oauth_token", Ref: "env://CLAUDE_TOKEN", Scope: base.Scope(f.path("work/a"))}
	if l := s.Runtimes["claude-code"].Login; l == nil || *l != want {
		t.Errorf("inner login: %+v", l)
	}
	s, _ = f.reg.Settings(f.path("work/b"))
	want = contract.RuntimeLogin{Kind: "api_key", Ref: "env://ANTHROPIC_KEY", Scope: base.Everywhere}
	if l := s.Runtimes["claude-code"].Login; l == nil || *l != want {
		t.Errorf("your settings' login: %+v", l)
	}
	d, err := f.reg.Declared(f.path("work/a/backend"))
	if err != nil {
		t.Fatal(err)
	}
	if got := d[base.Scope(f.path("work/a"))]; !slices.Equal(got, []string{"env://CLAUDE_TOKEN"}) {
		t.Errorf("declared: %v", got)
	}
}

func TestRuntimeLoginNeedsKind(t *testing.T) {
	f := newFixture(t, map[string]string{
		".minimill/config.yaml": "runtimes:\n  claude-code:\n    login: { ref: \"env://CLAUDE_TOKEN\" }\n",
		"work/b/.git/":          "",
	})
	if _, err := f.reg.Settings(f.path("work/b")); err == nil || !strings.Contains(err.Error(), "kind") {
		t.Errorf("a login without a kind: %v", err)
	}
}

func TestStrictUnavailable(t *testing.T) {
	f := newFixture(t, map[string]string{".minimill/projects.yaml": "- { path: ~/work/api }\n", "work/api/.git/": ""})
	strict := map[string]any{"strict": true}
	ps, err := f.reg.SaveProjectSettings("api", strict, "")
	if err != nil {
		t.Fatal(err)
	}
	f.reg.StrictUnavailable = "Not available on Linux yet."
	ps, err = f.reg.SaveProjectSettings("api", strict, ps.Hash)
	if err != nil || ps.StrictUnavailable != f.reg.StrictUnavailable || !ps.Effective.Strict {
		t.Fatalf("keeping strict: %+v, %v", ps, err)
	}
	yaml := ps.YAML
	ps, err = f.reg.SaveProjectSettings("api", map[string]any{}, ps.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.reg.SaveProjectSettings("api", strict, ps.Hash); err == nil || !strings.Contains(err.Error(), f.reg.StrictUnavailable) {
		t.Fatalf("enabling strict: %v", err)
	}
	if _, err = f.reg.ImportProjectSettings("api", []byte(yaml), ps.Hash); err == nil || !strings.Contains(err.Error(), f.reg.StrictUnavailable) {
		t.Fatalf("importing strict: %v", err)
	}
}
