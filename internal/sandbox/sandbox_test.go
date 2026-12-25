package sandbox_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/sandbox"
	"github.com/Yud/minimill/internal/sandbox"
)

func TestProfile(t *testing.T) {
	t.Parallel()
	s := &sandbox.Seatbelt{Home: "/nohome/you", Private: "/nohome/you/.minimill"}
	p, err := s.Profile(contract.Policy{Write: []string{"/nohome/you/.minimill/workspaces/p/r", "/work/ws", `/work/a "b"`}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"(deny file-write*)",
		`(subpath "/work/ws")`,
		`(subpath "/work/a \"b\"")`,
		`(deny file-read* file-write*`,
		`(subpath "/nohome/you/.ssh")`,
		`(subpath "/nohome/you/.config/gh")`,
		`(subpath "/nohome/you/.aws")`,
		`(subpath "/nohome/you/.netrc")`,
		`(subpath "/nohome/you/.docker/config.json")`,
		`(subpath "/nohome/you/Library/Keychains")`,
		`(global-name "com.apple.SecurityServer")`,
		"(deny file-read-data file-read-xattr file-write*\n  (subpath \"/nohome/you/.minimill\"))",
		"(allow file-read-data file-read-xattr file-write*\n  (subpath \"/nohome/you/.minimill/workspaces/p/r\"))",
		`(literal "/work/ws/.git")`,
		`(literal "/work/ws/.git/config")`,
		`(literal "/work/ws/.git/commondir")`,
		`(subpath "/work/ws/.git/hooks")`,
		`(subpath "/work/ws/.git/info")`,
		`(literal "/nohome/you/.minimill/workspaces/p/r/.git/config")`,
		"(deny network-outbound)",
		`(remote ip "localhost:*")`,
	} {
		if !strings.Contains(p, want) {
			t.Errorf("profile lacks %s:\n%s", want, p)
		}
	}
	// The write allowance comes after the blanket deny, and the hidden
	// files after both, so they win.
	if i, j, k := strings.Index(p, "(deny file-write*)"), strings.Index(p, "/work/ws"), strings.Index(p, "/nohome/you/.ssh"); i > j || j > k {
		t.Errorf("rules out of order:\n%s", p)
	}
	// Minimill's folder is hidden after the write allowance, the workspace
	// inside it opened again after that, and .git's config closed last.
	if i, j, k := strings.Index(p, "(deny file-read-data"), strings.Index(p, "(allow file-read-data"), strings.Index(p, "/work/ws/.git/config"); i < strings.Index(p, "/work/ws") || i > j || j > k {
		t.Errorf("rules out of order:\n%s", p)
	}
	if strings.Count(p, "(allow file-read-data file-read-xattr file-write*\n  (subpath \"/work/ws\")") != 0 {
		t.Errorf("a folder outside Minimill's was opened for reading again:\n%s", p)
	}
	if !strings.Contains(p, "(deny file-read-data file-read-xattr)\n") || !strings.Contains(p, `(subpath "/nohome/you/.local/bin")`) || strings.Contains(p, `(subpath "/nohome/you")`) {
		t.Errorf("reads aren't limited:\n%s", p)
	}
	if _, err := s.Profile(contract.Policy{Write: []string{"/work/ws"}, Read: []string{"x"}}); err == nil {
		t.Error("a relative read path was accepted")
	}

	if _, err := s.Profile(contract.Policy{}); err == nil {
		t.Error("a policy with no folder to write to was accepted")
	}
	if _, err := s.Profile(contract.Policy{Write: []string{"ws"}}); err == nil {
		t.Error("a relative path was accepted")
	}

	// An isolated process connects only to its ports.
	p, err = s.Profile(contract.Policy{Write: []string{"/work/tmp"}, Isolated: true, Ports: []int{4100}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p, `(remote ip "localhost:4100")`) || strings.Contains(p, `"localhost:*"`) ||
		strings.Contains(p, "(remote unix-socket)") || !strings.Contains(p, "(deny mach-lookup)\n") {
		t.Errorf("isolated profile:\n%s", p)
	}
	if _, err := s.Profile(contract.Policy{Write: []string{"/work/tmp"}, Isolated: true, Ports: []int{0}}); err == nil {
		t.Error("port 0 was accepted")
	}
}

func TestWrap(t *testing.T) {
	t.Parallel()
	s := &sandbox.Seatbelt{Home: "/nohome/you"}
	in := base.ProcSpec{Path: "/bin/sh", Args: []string{"-c", "true"}, Env: []string{"A=1"}, Dir: "/work/ws", Name: "x"}
	out, err := s.Wrap(in, contract.Policy{Write: []string{"/work/ws"}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Path != "/usr/bin/sandbox-exec" || len(out.Args) != 5 || out.Args[0] != "-p" || out.Args[2] != "/bin/sh" || out.Args[4] != "true" {
		t.Errorf("wrapped = %s %q", out.Path, out.Args)
	}
	if out.Dir != in.Dir || out.Name != in.Name || !slices.Contains(out.Env, "A=1") || !slices.Contains(out.Env, "GIT_CONFIG_GLOBAL=/dev/null") {
		t.Errorf("wrapped spec lost fields: %+v", out)
	}
	if len(in.Args) != 2 {
		t.Errorf("Wrap changed its input: %q", in.Args)
	}

	// With the forwarding proxy, the proxy variables replace any the
	// process had.
	s.Proxy = "http://127.0.0.1:9"
	in.Env = []string{"A=1", "https_proxy=http://elsewhere", "NO_PROXY=*", "GIT_CONFIG_GLOBAL=/x", "GIT_CONFIG_COUNT=0", "SDKROOT=/sdk"}
	out, err = s.Wrap(in, contract.Policy{Write: []string{"/work/ws"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"A=1", "GIT_CONFIG_GLOBAL=/x", "GIT_CONFIG_COUNT=0", "SDKROOT=/sdk", "HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "https_proxy=http://127.0.0.1:9", "http_proxy=http://127.0.0.1:9", "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost"}
	if strings.Join(out.Env, " ") != strings.Join(want, " ") {
		t.Errorf("env = %q, want %q", out.Env, want)
	}
	if len(in.Env) != 6 || in.Env[1] != "https_proxy=http://elsewhere" {
		t.Errorf("Wrap changed its input: %q", in.Env)
	}

	// A project's strict processes share its cache folder. A variable the
	// process already has stays.
	s.Private = filepath.Join(t.TempDir(), ".minimill")
	in.Env = []string{"GOCACHE=/mine"}
	out, err = s.Wrap(in, contract.Policy{Write: []string{"/work/ws"}, Project: "prj_a"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(out.Env, "npm_config_cache="+filepath.Join(s.Private, "cache", "prj_a", "npm")) || !slices.Contains(out.Env, "GOCACHE=/mine") {
		t.Errorf("cache env = %q", out.Env)
	}
	if _, err := s.Wrap(in, contract.Policy{Write: []string{"/work/ws"}, Project: "../x"}); err == nil {
		t.Error("a project id that leaves the cache folder was accepted")
	}

	// An isolated process gets no forwarding proxy.
	in.Env = []string{"A=1"}
	out, err = s.Wrap(in, contract.Policy{Write: []string{"/work/ws"}, Isolated: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(out.Env, " ") != "A=1" {
		t.Errorf("isolated env = %q", out.Env)
	}
}

func TestExplain(t *testing.T) {
	t.Parallel()
	s := &sandbox.Seatbelt{Home: "/nohome/you", Private: "/nohome/you/.minimill"}
	for out, want := range map[string]string{
		"ok\nls: /nohome/you/.ssh: Operation not permitted\n":                           sandbox.RuleHidden + " (~/.ssh)",
		"cat: /nohome/you/.config/gh/hosts.yml: Operation not permitted":                sandbox.RuleHidden + " (~/.config/gh)",
		"sh: /nohome/you/notes.txt: Operation not permitted":                            sandbox.RuleWrite,
		"security: SecKeychainSearchCopyNext: The specified item could not be found":    sandbox.RuleKeychain,
		"open /nohome/you/Library/Keychains/login.keychain-db: operation not permitted": sandbox.RuleKeychain,
		"cat: /nohome/you/.minimill/daemon.json: Operation not permitted":               sandbox.RuleMinimill,
		"error: could not lock config file .git/config: Operation not permitted":        sandbox.RuleGit,
		"dial tcp 192.0.2.1:443: connect: operation not permitted":                      sandbox.RuleNetwork,
		"Error: connect EPERM 192.0.2.1:443":                                            sandbox.RuleNetwork,
		"FAIL: TestSomething\nexit status 1":                                            "",
		"":                                                                              "",
	} {
		if got := s.Explain(out); got != want {
			t.Errorf("Explain(%q) = %q, want %q", out, got, want)
		}
	}
}

// The profile does what it says under the real Seatbelt.
func TestSeatbelt(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("Seatbelt is macOS only")
	}
	home, tmp, dots := t.TempDir(), t.TempDir(), t.TempDir()
	ws := filepath.Join(home, ".minimill", "workspaces", "p", "r")
	for _, f := range []string{".ssh/id_test", ".config/gh/hosts.yml", ".netrc", ".claude/settings.json", ".zshrc", ".gitconfig", "other-repo/.env", "mytools/tool", "node/bin/npm", "node/lib/npm.js", "node/notes.txt", ".local/bin/tool", ".codex/auth.json", "notes.txt", ".npm/_cacache/x", ".minimill/cache/prj_b/npm/x", ".minimill/daemon.json", ".minimill/workspaces/p/other/x", ".minimill/workspaces/p/r/.git/config", ".minimill/workspaces/p/r/README.md"} {
		p := filepath.Join(home, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A dotfile manager's symlink: ~/.npmrc leads into a dotfiles repo.
	if err := os.WriteFile(filepath.Join(dots, "npmrc"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dots, "npmrc"), filepath.Join(home, ".npmrc")); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	fw, err := sandbox.StartForwarder(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer fw.Close()
	s := &sandbox.Seatbelt{Home: home, Private: filepath.Join(home, ".minimill"), Proxy: fw.URL}
	run := func(script string) (string, bool) {
		spec, err := s.Wrap(base.ProcSpec{Path: "/bin/sh", Args: []string{"-c", script}, Dir: ws, Env: []string{"PATH=/usr/bin:/bin:" + home + "/mytools:" + home + "/node/bin:" + home}}, contract.Policy{Write: []string{ws, tmp}, Read: []string{filepath.Join(home, ".codex")}, Project: "prj_a"})
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(context.Background(), spec.Path, spec.Args...)
		cmd.Dir = spec.Dir
		cmd.Env = append(spec.Env, "HOME="+home, "TMPDIR="+tmp)
		out, err := cmd.CombinedOutput()
		return string(out), err == nil
	}
	if out, ok := run("true"); !ok {
		t.Skipf("sandbox-exec can't run here (already sandboxed?): %s", out)
	}
	for script, want := range map[string]bool{
		"echo x > " + ws + "/a":  true,
		"echo x > " + tmp + "/a": true,
		"echo x > /dev/null":     true,
		// Package caches: the project's own, not yours or another project's.
		`mkdir -p "$npm_config_cache" && echo x > "$npm_config_cache/a" && cat "$npm_config_cache/a"`: true,
		"cat " + home + "/.npm/_cacache/x":             false,
		"cat " + home + "/.minimill/cache/prj_b/npm/x": false,
		"echo x > " + home + "/.minimill/cache/a":      false,
		// Apple's tools run directly, without their lookup's errors.
		"cd " + tmp + " && git --version 2>&1 | grep -v 'git version' | (! grep .)":                                true,
		"cd " + tmp + " && printf '#include <stdio.h>\nint main(){return 0;}' > a.c && cc -o a.out a.c && ./a.out": true,
		// Reads: only the workspace, the system, tools and the policy's own.
		"cat " + home + "/.claude/settings.json":   false,
		"cat " + home + "/notes.txt":               false,
		"cat " + home + "/.zshrc":                  false,
		"cat " + home + "/other-repo/.env":         false,
		"ls " + home:                               false,
		"cat " + home + "/.local/bin/tool":         true,
		"cat " + home + "/node/bin/npm":            true,
		"cat " + home + "/node/lib/npm.js":         true,
		"cat " + home + "/node/notes.txt":          false,
		"cat " + home + "/mytools/tool":            true,
		"cat " + home + "/.codex/auth.json":        true,
		"cat /etc/hosts && ls /usr/bin >/dev/null": true,
		"mkdir -p " + tmp + "/g && cd " + tmp + "/g && git -c init.templateDir= init -q && git status": true,
		"echo x > " + home + "/notes.txt":                 false,
		"echo x > " + home + "/.claude/x":                 false,
		"cat " + home + "/.ssh/id_test":                   false,
		"ls " + home + "/.ssh":                            false,
		"cat " + home + "/.config/gh/hosts.yml":           false,
		"cat " + home + "/.netrc":                         false,
		"security list-keychains":                         false,
		"cat " + home + "/.npmrc":                         false,
		"cat " + dots + "/npmrc":                          false,
		"cat " + home + "/.minimill/daemon.json":          false,
		"ls " + home + "/.minimill":                       false,
		"cat " + home + "/.minimill/workspaces/p/other/x": false,
		"cat " + ws + "/README.md":                        true,
		"cd " + ws + " && /bin/pwd -P && realpath .":      true,
		"echo x > " + ws + "/.git/config":                 false,
		"echo x > " + ws + "/.git/info/attributes":        false,
		"mv " + ws + "/.git " + ws + "/g":                 false,
		"echo x > " + ws + "/.git/index":                  true,
		// localhost directly, and through the forwarding proxy.
		"curl -sf " + up.URL:                     true,
		"curl -sf --proxy $HTTP_PROXY " + up.URL: true,
		"test \"$HTTPS_PROXY\" = " + fw.URL:      true,
		// Other hosts only through the proxy. 192.0.2.1 is reserved for
		// documentation, so the refusal is the sandbox's, not the network's.
		"perl -MIO::Socket::INET -e 'IO::Socket::INET->new(PeerAddr => \"192.0.2.1:443\", Timeout => 2) or die \"$!\\n\"' 2>&1 | grep -q 'not permitted'": true,
	} {
		out, ok := run(script)
		if ok != want {
			t.Errorf("%s: succeeded %v, want %v: %s", script, ok, want, out)
		}
	}
	out, _ := run("cat " + home + "/.ssh/id_test")
	if got := s.Explain(out); got != sandbox.RuleHidden+" (~/.ssh)" {
		t.Errorf("Explain(%q) = %q", out, got)
	}

	// An isolated process reaches its own port and nothing else, not even
	// the forwarding proxy.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer other.Close()
	port := up.Listener.Addr().(*net.TCPAddr).Port
	isolated := func(script string) (string, bool) {
		spec, err := s.Wrap(base.ProcSpec{Path: "/bin/sh", Args: []string{"-c", script}, Dir: tmp}, contract.Policy{Write: []string{tmp}, Isolated: true, Ports: []int{port}})
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(context.Background(), spec.Path, spec.Args...)
		cmd.Dir = spec.Dir
		cmd.Env = append(spec.Env, "PATH=/usr/bin:/bin")
		out, err := cmd.CombinedOutput()
		return string(out), err == nil
	}
	for script, want := range map[string]bool{
		"curl -sf " + up.URL:                        true,
		"curl -sf " + other.URL:                     false,
		"curl -sf --proxy " + fw.URL + " " + up.URL: false,
		"test -z \"$HTTPS_PROXY\"":                  true,
		"echo x > " + tmp + "/b":                    true,
		"cat " + home + "/.ssh/id_test":             false,
		// No way out through system services: name lookups (by the
		// resolver's socket or its Mach service), or Apple Events.
		"perl -MIO::Socket::UNIX -e 'IO::Socket::UNIX->new(Peer => \"/var/run/mDNSResponder\") or die \"$!\\n\"'": false,
		"dscacheutil -q host -a name example.com | grep -q ip_address":                                            false,
		"osascript -e 'tell application \"Finder\" to get count of windows'":                                      false,
	} {
		out, ok := isolated(script)
		if ok != want {
			t.Errorf("isolated: %s: succeeded %v, want %v: %s", script, ok, want, out)
		}
	}
}
