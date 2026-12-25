package workspaces

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMirrorDir(t *testing.T) {
	for _, c := range []struct{ remote, want string }{
		{"git@github.com:Yud/minimill.git", "github.com/Yud/minimill.git"},
		{"https://github.com/Yud/minimill", "github.com/Yud/minimill.git"},
		{"https://token@github.com/Yud/minimill.git", "github.com/Yud/minimill.git"},
		{"ssh://git@gitlab.example.com:2222/group/sub/repo.git", "gitlab.example.com/group/sub/repo.git"},
	} {
		got, err := mirrorDir("/r", c.remote)
		if err != nil || got != filepath.Join("/r", c.want) {
			t.Errorf("%s: %s, %v; want %s", c.remote, got, err, c.want)
		}
	}
	local, err := mirrorDir("/r", "/srv/git/thing.git")
	if err != nil || !strings.HasPrefix(local, "/r/local/thing-") || !strings.HasSuffix(local, ".git") {
		t.Errorf("local: %s, %v", local, err)
	}
	for _, bad := range []string{"https://github.com/", "https://github.com/../../etc", "nonsense"} {
		if got, err := mirrorDir("/r", bad); err == nil {
			t.Errorf("%s: accepted as %s", bad, got)
		}
	}
}

func TestAskpass(t *testing.T) {
	p := filepath.Join(t.TempDir(), "askpass")
	if err := writeAskpass(p); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); strings.Contains(string(b), "tok") {
		t.Fatal("the script holds a secret")
	}
	for prompt, want := range map[string]string{
		"Username for 'https://github.com': ":                "x-access-token",
		"Password for 'https://x-access-token@github.com': ": "tok",
	} {
		cmd := exec.Command(p, prompt)
		cmd.Env = []string{"MINIMILL_GIT_USERNAME=x-access-token", "MINIMILL_GIT_PASSWORD=tok"}
		out, err := cmd.Output()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("%q: %q, %v", prompt, out, err)
		}
	}
}
