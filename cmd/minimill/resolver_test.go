package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/Yud/minimill/internal/config"
	"github.com/Yud/minimill/internal/connectors/builtin"
	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/connector"
	secretsc "github.com/Yud/minimill/internal/contracts/secrets"
	"github.com/Yud/minimill/internal/proc"
	"github.com/Yud/minimill/internal/secrets"
)

// A credential added to a project's settings while the daemon runs
// resolves without a restart, and only for that project.
func TestResolverReadsConfigWhenUsed(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("work/a/.git/HEAD", "")
	write("work/b/.git/HEAD", "")
	write(".minimill/projects.yaml", "- { path: ~/work/a }\n- { path: ~/work/b }\n")
	reg, err := config.New(config.Options{Home: home, CanonicalRef: func(ref string) (string, error) {
		c, err := secrets.Canonical(secretsc.Ref(ref))
		return string(c), err
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MM_TEST_TOKEN", "s3cret")
	logger := slog.New(slog.DiscardHandler)
	res, err := newResolver(reg, nil, &proc.Supervisor{Logger: logger}, logger)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, b := base.Scope(filepath.Join(home, "work/a")), base.Scope(filepath.Join(home, "work/b"))
	if _, err := res.Resolve(ctx, a, "env://MM_TEST_TOKEN"); err == nil {
		t.Fatal("nothing declares it yet")
	}

	write(".minimill/projects/a.yaml", "connectors:\n  github:\n    credential: { kind: token, ref: \"env://MM_TEST_TOKEN\" }\n")
	s, err := res.Resolve(ctx, a, "env://MM_TEST_TOKEN")
	if err != nil {
		t.Fatalf("declared now: %v", err)
	}
	if s.Reveal() != "s3cret" {
		t.Fatal("wrong value")
	}
	if _, err := res.Resolve(ctx, b, "env://MM_TEST_TOKEN"); err == nil {
		t.Fatal("project b doesn't declare it")
	}
}

// The workspace manager asks for a clone's credential by the checkout's
// path: an HTTPS github.com remote gets the project's github token, other
// remotes get none, and a path no project has is an error.
func TestGitCredentials(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	for rel, body := range map[string]string{
		"work/app/.git/HEAD":          "",
		".minimill/projects.yaml":     "- { path: ~/work/app }\n",
		".minimill/projects/app.yaml": "connectors:\n  github:\n    credential: { kind: token, ref: \"env://MM_TEST_GH\" }\n",
	} {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := config.New(config.Options{Home: home, CanonicalRef: func(ref string) (string, error) {
		c, err := secrets.Canonical(secretsc.Ref(ref))
		return string(c), err
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MM_TEST_GH", "ghtoken")
	logger := slog.New(slog.DiscardHandler)
	res, err := newResolver(reg, nil, &proc.Supervisor{Logger: logger}, logger)
	if err != nil {
		t.Fatal(err)
	}
	creds := gitCredentials(reg, res, func(_ context.Context, _ base.Scope, name string) (connector.Manifest, error) {
		m, ok := builtin.Manifest(name)
		if !ok {
			return connector.Manifest{}, fmt.Errorf("no connector %s", name)
		}
		return m, nil
	})
	ctx := context.Background()
	checkout := filepath.Join(home, "work", "app")

	a, err := creds(ctx, checkout, "https://github.com/acme/app.git")
	if err != nil || a.Username != "x-access-token" || a.Token.Reveal() != "ghtoken" {
		t.Fatalf("https github.com: %+v, %v", a, err)
	}
	if a, err := creds(ctx, checkout, "git@github.com:acme/app.git"); err != nil || a.Token.Reveal() != "" {
		t.Errorf("ssh: %+v, %v", a, err)
	}
	if _, err := creds(ctx, filepath.Join(home, "work", "other"), "https://github.com/acme/app.git"); err == nil {
		t.Error("a checkout no project has: no error")
	}
}
