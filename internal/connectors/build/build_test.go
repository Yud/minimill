package build_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/connectors/build"
)

func writeModule(t *testing.T, main string) string {
	t.Helper()
	src := t.TempDir()
	files := map[string]string{"go.mod": "module example.com/hello\n\ngo 1.21\n", "main.go": main}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return src
}

func TestBinaryBuildsOnce(t *testing.T) {
	if _, err := build.FindGo(); err != nil {
		t.Skip(err)
	}
	src := writeModule(t, "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Print(\"hello\") }\n")
	b := &build.Builder{Cache: t.TempDir()}
	bin, err := b.Binary(context.Background(), "hello", "sha256:abc", src)
	if err != nil {
		t.Fatal(err)
	}
	if bin != filepath.Join(b.Cache, "abc", "hello") {
		t.Errorf("built into %s", bin)
	}
	out, err := exec.Command(bin).Output()
	if err != nil || string(out) != "hello" {
		t.Fatalf("ran: %q %v", out, err)
	}
	// Built: the source isn't needed again.
	if err := os.RemoveAll(src); err != nil {
		t.Fatal(err)
	}
	if again, err := b.Binary(context.Background(), "hello", "sha256:abc", src); err != nil || again != bin {
		t.Errorf("again: %s %v", again, err)
	}
}

func TestBuildFailureIsKept(t *testing.T) {
	if _, err := build.FindGo(); err != nil {
		t.Skip(err)
	}
	src := writeModule(t, "package main\n\nfunc main() { undefined() }\n")
	b := &build.Builder{Cache: t.TempDir()}
	_, err := b.Binary(context.Background(), "broken", "sha256:def", src)
	if err == nil || !strings.Contains(err.Error(), "undefined") {
		t.Fatalf("want the compiler's error, got %v", err)
	}
	if b.Failed("broken", "sha256:def") == nil {
		t.Error("the failure is kept")
	}
	if _, ok := b.Built("broken", "sha256:def"); ok {
		t.Error("nothing is built")
	}
}

func TestNoGo(t *testing.T) {
	b := &build.Builder{Cache: t.TempDir(), Go: filepath.Join(t.TempDir(), "no-go")}
	if _, err := b.Binary(context.Background(), "x", "sha256:1", t.TempDir()); err == nil {
		t.Error("want an error without a go command")
	}
}

// Only the connector's folder is accepted, so go.mod can't replace a
// module with a folder outside it: that folder could change unaccepted.
func TestReplaceOutsideTheFolderFails(t *testing.T) {
	if _, err := build.FindGo(); err != nil {
		t.Skip(err)
	}
	for _, target := range []string{t.TempDir(), "../dep"} {
		src := writeModule(t, "package main\n\nfunc main() {}\n")
		mod := "module example.com/hello\n\ngo 1.21\n\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => " + target + "\n"
		if err := os.WriteFile(filepath.Join(src, "go.mod"), []byte(mod), 0o600); err != nil {
			t.Fatal(err)
		}
		b := &build.Builder{Cache: t.TempDir()}
		if _, err := b.Binary(context.Background(), "hello", "sha256:abc", src); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("replace with %s: want a problem, got %v", target, err)
		}
	}
}
