package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockedBuffer collects a process's output while it runs.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestDaemon starts the real binary as a daemon in a scratch home, runs a
// workflow through the API, and stops it.
func TestDaemon(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary and starts the daemon")
	}
	home, _ := filepath.EvalSymlinks(t.TempDir())
	bin := filepath.Join(t.TempDir(), "minimill")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, append(env, "GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=ada@example.com", "GIT_COMMITTER_NAME=Ada", "GIT_COMMITTER_EMAIL=ada@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	remote, seed, app := filepath.Join(home, "remote.git"), filepath.Join(home, "seed"), filepath.Join(home, "work", "app")
	git(home, "init", "--quiet", "--bare", "--initial-branch=main", remote)
	git(home, "clone", "--quiet", remote, seed)
	git(seed, "commit", "--quiet", "--allow-empty", "-m", "first")
	git(seed, "push", "--quiet", "origin", "main")
	git(home, "clone", "--quiet", remote, app)
	git(app, "config", "user.name", "Ada")
	git(app, "config", "user.email", "ada@example.com")
	for name, body := range map[string]string{
		".minimill/projects.yaml": "- { path: ~/work/app }\n",
		"work/app/.minimill/workflows/hello/workflow.yaml": `
name: hello
workspace: { source: new_branch }
steps:
  - { id: write, shell: "echo hi > hi.txt" }
`,
	} {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	minimill := func(args ...string) *exec.Cmd {
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		return cmd
	}
	if out, err := minimill("workflow", "accept", "app", "hello").CombinedOutput(); err != nil {
		t.Fatalf("accept: %v\n%s", err, out)
	}

	daemon := minimill("start", "--no-ui", "--addr", "127.0.0.1:0")
	logs := &lockedBuffer{}
	daemon.Stdout, daemon.Stderr = logs, logs
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- daemon.Wait() }()
	t.Cleanup(func() {
		_ = daemon.Process.Kill()
		if t.Failed() {
			t.Logf("daemon output:\n%s", logs.String())
		}
	})

	infoPath := filepath.Join(home, ".minimill", "daemon.json")
	var info daemonInfo
	deadline := time.Now().Add(30 * time.Second)
	for {
		if b, err := os.ReadFile(infoPath); err == nil && json.Unmarshal(b, &info) == nil {
			break
		}
		select {
		case err := <-exited:
			t.Fatalf("daemon exited: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("no daemon.json within 30s")
		}
	}
	if st, _ := os.Stat(infoPath); st.Mode().Perm() != 0o600 {
		t.Errorf("daemon.json mode %v", st.Mode().Perm())
	}

	call := func(method, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, info.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+info.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := call("GET", "/api/projects", ""); code != 200 || !strings.Contains(body, `"name":"app"`) {
		t.Fatalf("projects: %d %s", code, body)
	}
	code, body := call("POST", "/api/runs", `{"project":"app","workflow":"hello"}`)
	if code != http.StatusCreated {
		t.Fatalf("start run: %d %s", code, body)
	}
	var started struct{ ID string }
	_ = json.Unmarshal([]byte(body), &started)
	var detail struct {
		Run struct{ Status, Error string }
	}
	for deadline := time.Now().Add(60 * time.Second); ; {
		_, body := call("GET", "/api/runs/"+started.ID, "")
		_ = json.Unmarshal([]byte(body), &detail)
		if s := detail.Run.Status; s == "succeeded" || s == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run still %s after 60s", detail.Run.Status)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if detail.Run.Status != "succeeded" {
		t.Fatalf("run %s: %s", detail.Run.Status, detail.Run.Error)
	}

	// minimill run export: the run's history, as an API client.
	out, err := minimill("run", "export", started.ID).CombinedOutput()
	var export struct {
		Format string
		Run    struct{ ID string }
		Steps  []struct {
			StepID   string `json:"step_id"`
			Attempts []struct {
				Files map[string]struct{ Text, Path string }
			}
		}
		Events []struct{ Type string }
	}
	if err != nil || json.Unmarshal(out, &export) != nil || export.Run.ID != started.ID || len(export.Events) == 0 || len(export.Steps) != 2 || export.Steps[1].StepID != "write" {
		t.Errorf("run export: %v\n%s", err, out)
	}
	file := filepath.Join(home, "export.json")
	if out, err := minimill("run", "export", started.ID, "--no-artifacts", "-o", file).CombinedOutput(); err != nil {
		t.Errorf("run export -o: %v\n%s", err, out)
	} else if b, _ := os.ReadFile(file); !strings.Contains(string(b), `"path": "`) {
		t.Errorf("--no-artifacts gives paths:\n%s", b)
	}
	if out, err := minimill("run", "export", "nope").CombinedOutput(); err == nil || !strings.Contains(string(out), "nope") {
		t.Errorf("export of a missing run: %v %s", err, out)
	}

	// Without a terminal to ask in, a second daemon refuses, saying how to
	// replace the first.
	out, err = minimill("start", "--no-ui", "--addr", "127.0.0.1:0").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "already running (pid") || !strings.Contains(string(out), "--replace") {
		t.Errorf("second daemon: %v\n%s", err, out)
	}

	// --replace stops the first, which exits cleanly, and takes over.
	second := minimill("start", "--no-ui", "--replace", "--addr", "127.0.0.1:0")
	logs2 := &lockedBuffer{}
	second.Stdout, second.Stderr = logs2, logs2
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}
	exited2 := make(chan error, 1)
	go func() { exited2 <- second.Wait() }()
	t.Cleanup(func() { _ = second.Process.Kill() })
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("the first daemon's exit: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("the first daemon didn't stop within 30s:\n%s", logs2.String())
	}
	for deadline := time.Now().Add(30 * time.Second); ; {
		var now daemonInfo
		if b, err := os.ReadFile(infoPath); err == nil && json.Unmarshal(b, &now) == nil && now.PID == second.Process.Pid {
			if now.Version == "" || now.StartedAt.IsZero() {
				t.Errorf("daemon.json lacks version or start time: %+v", now)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the second daemon didn't take over:\n%s", logs2.String())
		}
		time.Sleep(50 * time.Millisecond)
	}

	// minimill stop: the daemon exits cleanly and removes daemon.json.
	if out, err := minimill("stop").CombinedOutput(); err != nil || !strings.Contains(string(out), "Stopped.") {
		t.Errorf("stop: %v\n%s", err, out)
	}
	select {
	case err := <-exited2:
		if err != nil {
			t.Errorf("daemon exit: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("daemon didn't stop within 20s")
	}
	if _, err := os.Stat(infoPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("daemon.json left behind: %v", err)
	}
	if out, err := minimill("stop").CombinedOutput(); err != nil || !strings.Contains(string(out), "isn't running") {
		t.Errorf("stop without a daemon: %v %s", err, out)
	}
	if out, err := minimill("ui").CombinedOutput(); err == nil || !strings.Contains(string(out), "isn't running") {
		t.Errorf("ui without a daemon: %v %s", err, fmt.Sprint(string(out)))
	}
}

func TestConfirm(t *testing.T) {
	for in, want := range map[string]bool{"y\n": true, "YES\n": true, " yes ": true, "\n": false, "n\n": false, "": false, "sure\n": false} {
		var out strings.Builder
		if got := confirm(strings.NewReader(in), &out, "Stop it? [y/N] "); got != want || out.String() != "Stop it? [y/N] " {
			t.Errorf("confirm(%q) = %v (asked %q), want %v", in, got, out.String(), want)
		}
	}
}

// TestCommandEnv: workspace commands find this minimill first, and go
// where Minimill found it, even off the daemon's PATH; other variables
// pass as they are.
func TestCommandEnv(t *testing.T) {
	env := map[string]string{"PATH": "/usr/bin:/bin", "HOME": "/home/you"}
	getenv := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	goAt := "/opt/homebrew/bin/go"
	findGo := func() (string, error) {
		if goAt == "" {
			return "", errors.New("no go")
		}
		return goAt, nil
	}
	get := commandEnv("/opt/minimill/bin", getenv, findGo)
	if v, _ := get("PATH"); v != "/opt/minimill/bin:/usr/bin:/bin:/opt/homebrew/bin" {
		t.Errorf("PATH = %q", v)
	}
	goAt = "/usr/bin/go"
	if v, _ := get("PATH"); v != "/opt/minimill/bin:/usr/bin:/bin" {
		t.Errorf("PATH with go on it = %q", v)
	}
	goAt = ""
	delete(env, "PATH")
	if v, ok := get("PATH"); !ok || v != "/opt/minimill/bin" {
		t.Errorf("no PATH, no go: %q %v", v, ok)
	}
	if v, ok := get("HOME"); !ok || v != "/home/you" {
		t.Errorf("HOME = %q %v", v, ok)
	}
	if _, ok := get("TERM"); ok {
		t.Error("TERM isn't set, but came through")
	}
}

// TestSelfDir: `minimill` in selfDir runs this binary, also when it has
// another name, as bin/minimill-dev under `make dev` has.
func TestSelfDir(t *testing.T) {
	bin := t.TempDir()
	named := filepath.Join(bin, "minimill")
	if dir, cleanup, err := selfDir(named); err != nil || dir != bin {
		t.Errorf("named minimill: %q %v", dir, err)
	} else {
		cleanup()
	}
	dev := filepath.Join(bin, "minimill-dev")
	dir, cleanup, err := selfDir(dev)
	if err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(dir, "minimill")); err != nil || target != dev {
		t.Errorf("minimill-dev: the link is %q %v", target, err)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("cleanup left %s: %v", dir, err)
	}
}
