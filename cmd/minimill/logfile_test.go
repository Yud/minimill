package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogFileRotatesAndIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "minimill.log")
	lf, err := openLogFile(path, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	for _, s := range []string{"aaaaaaaa\n", "bbbbbbbb\n", "cccccccc\n", "dddddddd\n"} {
		lf.Write([]byte(s))
	}
	for p, want := range map[string]string{path: "dddddddd\n", path + ".1": "cccccccc\n", path + ".2": "bbbbbbbb\n"} {
		if got, _ := os.ReadFile(p); string(got) != want {
			t.Errorf("%s = %q, want %q", p, got, want)
		}
	}
	if _, err := os.Stat(path + ".3"); err == nil {
		t.Error("kept more files than asked")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
	}
}

// The login link holds a token. It goes to the terminal only.
func TestTeeLogKeepsTokenOut(t *testing.T) {
	dir := t.TempDir()
	var term bytes.Buffer
	logOut, closeLog := teeLog(dir, &term)
	logOut.Write([]byte("level=INFO msg=hello\n"))
	const token = "secret-token-value"
	// What openGUI prints when no browser opens: to the terminal writer, not the logger's.
	term.WriteString("Open this link: http://127.0.0.1:1/?token=" + token + "\n")
	closeLog()
	got, err := os.ReadFile(logPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "hello") || !strings.Contains(term.String(), "hello") {
		t.Errorf("log %q, terminal %q", got, term.String())
	}
	if strings.Contains(string(got), token) {
		t.Errorf("token in the log file: %q", got)
	}
}

func TestLogsCmd(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var out bytes.Buffer
	if err := logsCmd(context.Background(), nil, &out); err == nil {
		t.Error("no log file should be an error")
	}
	os.MkdirAll(filepath.Join(home, ".minimill", "logs"), 0o700)
	os.WriteFile(filepath.Join(home, ".minimill", "logs", "minimill.log"), []byte("one\ntwo\n"), 0o600)
	if err := logsCmd(context.Background(), nil, &out); err != nil || out.String() != "one\ntwo\n" {
		t.Errorf("got %q, %v", out.String(), err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	if err := logsCmd(ctx, []string{"-f"}, &out); err != nil || out.String() != "one\ntwo\n" {
		t.Errorf("-f: got %q, %v", out.String(), err)
	}
}
