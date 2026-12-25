package secrets_test

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	"github.com/Yud/minimill/internal/contracts/proc"
	contract "github.com/Yud/minimill/internal/contracts/secrets"
	procimpl "github.com/Yud/minimill/internal/proc"
	"github.com/Yud/minimill/internal/secrets"
)

// fakeSup records Run calls and answers them from a script.
type fakeSup struct {
	mu     sync.Mutex
	calls  []base.ProcSpec
	stdins []string
	answer func(spec base.ProcSpec) (proc.Result, error)
}

func (f *fakeSup) Start(context.Context, base.ProcSpec) (proc.Proc, error) {
	return nil, errors.New("not used")
}

func (f *fakeSup) Stream(context.Context, base.ProcSpec, io.Writer) (int, error) {
	return 0, errors.New("not used")
}

func (f *fakeSup) Run(ctx context.Context, spec base.ProcSpec, stdin []byte) (proc.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, spec)
	f.stdins = append(f.stdins, string(stdin))
	f.mu.Unlock()
	return f.answer(spec)
}

func (f *fakeSup) last(t *testing.T) base.ProcSpec {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("no command was run")
	}
	return f.calls[len(f.calls)-1]
}

var daemonEnv = []string{
	"HOME=/Users/me", "PATH=/usr/bin:/opt/homebrew/bin", "USER=me",
	"AWS_SECRET_ACCESS_KEY=leak-me", "GITHUB_TOKEN=leak-me-too",
	"OP_SERVICE_ACCOUNT_TOKEN=ops_x", "GH_CONFIG_DIR=/Users/me/.config/gh-acme",
	"ACME_JIRA_TOKEN=jira-from-env",
}

type fixture struct {
	r   *secrets.Resolver
	sup *fakeSup
}

func newFixture(t *testing.T, goos string, refs map[base.Scope][]contract.Ref, answer func(base.ProcSpec) (proc.Result, error)) fixture {
	t.Helper()
	scope, err := secrets.NewFolderScope(refs)
	if err != nil {
		t.Fatal(err)
	}
	sup := &fakeSup{answer: answer}
	r := secrets.New(secrets.Options{
		Supervisor: sup,
		Scope:      scope,
		Timeout:    2 * time.Second,
		LookPath:   func(name string) (string, error) { return "/bin/" + name, nil },
		Environ:    func() []string { return daemonEnv },
		HomeDir:    func() (string, error) { return "/Users/me", nil },
		GOOS:       goos,
	})
	return fixture{r: r, sup: sup}
}

func ok(stdout string) func(base.ProcSpec) (proc.Result, error) {
	return func(base.ProcSpec) (proc.Result, error) { return proc.Result{Stdout: []byte(stdout)}, nil }
}

func exit(code int, stderr string) func(base.ProcSpec) (proc.Result, error) {
	return func(base.ProcSpec) (proc.Result, error) {
		return proc.Result{ExitCode: code, Stderr: []byte(stderr)}, nil
	}
}

func wantKind(t *testing.T, err error, kind contract.ErrorKind) {
	t.Helper()
	if got := contract.KindOf(err); got != kind {
		t.Fatalf("want %s, got %q (%v)", kind, got, err)
	}
}

func hasEnv(env []string, name string) bool {
	return slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
}

func TestScopeFollowsFolders(t *testing.T) {
	refs := map[base.Scope][]contract.Ref{
		"/w/acme":       {"keychain://minimill/acme-github"},
		"/w/globex":     {"keychain://minimill/globex-github"},
		base.Everywhere: {"gh://ada"},
	}
	f := newFixture(t, "darwin", refs, ok("tok\n"))
	ctx := context.Background()

	for _, scope := range []base.Scope{"/w/acme", "/w/acme/backend"} {
		if _, err := f.r.Resolve(ctx, scope, "keychain://minimill/acme-github"); err != nil {
			t.Fatalf("%s: %v", scope, err)
		}
	}
	// Your own settings apply everywhere.
	if _, err := f.r.Resolve(ctx, "/w/globex/api", "gh://ada"); err != nil {
		t.Fatal(err)
	}
	ran := len(f.sup.calls)
	for _, c := range []struct {
		scope base.Scope
		ref   contract.Ref
	}{
		{"/w/globex", "keychain://minimill/acme-github"},
		{"/w/acme-other", "keychain://minimill/acme-github"}, // a prefix, not a parent
		{"/w", "keychain://minimill/acme-github"},            // above the declaring folder
		{"/w/acme", "keychain://minimill/unlisted"},
	} {
		_, err := f.r.Resolve(ctx, c.scope, c.ref)
		wantKind(t, err, contract.ErrDenied)
	}
	if n := len(f.sup.calls); n != ran {
		t.Fatalf("denied lookups must not reach the store; %d commands ran", n-ran)
	}
}

func TestOneSecretOnePlace(t *testing.T) {
	// The same file under two spellings is still one secret.
	_, err := secrets.NewFolderScope(map[base.Scope][]contract.Ref{
		"/w/acme":   {"file://~/.minimill/token"},
		"/w/globex": {contract.Ref("file://" + filepath.Join(mustHome(t), ".minimill/token"))},
	})
	if err == nil || !strings.Contains(err.Error(), "both") {
		t.Fatalf("want an error for a secret declared in two unrelated folders, got %v", err)
	}
	_, err = secrets.NewFolderScope(map[base.Scope][]contract.Ref{
		"/w/acme": {"gh://ada"}, "/w/globex": {"gh://github.com/ada"},
	})
	if err == nil {
		t.Fatal("gh://ada and gh://github.com/ada are the same login")
	}
	// A folder and one inside it may both declare it: the inner one only
	// narrows where it already applies.
	if _, err := secrets.NewFolderScope(map[base.Scope][]contract.Ref{
		"/w/acme": {"gh://ada"}, "/w/acme/backend": {"gh://ada"},
	}); err != nil {
		t.Fatal(err)
	}
}

func mustHome(t *testing.T) string {
	h, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestInvalidRefs(t *testing.T) {
	for _, ref := range []contract.Ref{
		"", "acme-github", "keychain://", "keychain://only-service", "keychain://svc/",
		"op://vault/item", "env://1BAD", "env://A-B", "file://relative/path", "gh://", "gh://host/a/b", "vault://x/y",
	} {
		if _, err := secrets.Canonical(ref); contract.KindOf(err) != contract.ErrInvalidRef {
			t.Errorf("%q: want invalid_ref, got %v", ref, err)
		}
	}
}

func TestKeychainMacOS(t *testing.T) {
	ref := contract.Ref("keychain://minimill/acme-github")
	refs := map[base.Scope][]contract.Ref{"acme": {ref}}
	ctx := context.Background()

	f := newFixture(t, "darwin", refs, ok("ghp_abc\n"))
	s, err := f.r.Resolve(ctx, "acme", ref)
	if err != nil || s.Reveal() != "ghp_abc" {
		t.Fatalf("got %q, %v", s.Reveal(), err)
	}
	call := f.sup.last(t)
	if want := []string{"find-generic-password", "-s", "minimill", "-a", "acme-github", "-w"}; !slices.Equal(call.Args, want) {
		t.Fatalf("args %v, want %v", call.Args, want)
	}
	if hasEnv(call.Env, "AWS_SECRET_ACCESS_KEY") || hasEnv(call.Env, "GITHUB_TOKEN") || hasEnv(call.Env, "OP_SERVICE_ACCOUNT_TOKEN") {
		t.Fatalf("store CLIs must get a minimal environment, got %v", call.Env)
	}

	// Check reads attributes only: no -w, so no value and no access prompt.
	if err := f.r.Check(ctx, "acme", ref); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(f.sup.last(t).Args, "-w") {
		t.Fatal("Check must not read the value")
	}

	f = newFixture(t, "darwin", refs, exit(44, "security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain."))
	_, err = f.r.Resolve(ctx, "acme", ref)
	wantKind(t, err, contract.ErrNotFound)
	if !strings.Contains(err.Error(), "security add-generic-password -s minimill -a acme-github -w") {
		t.Fatalf("the error should say how to add the item: %v", err)
	}

	f = newFixture(t, "darwin", refs, exit(36, "security: SecKeychainItemCopyContent: User interaction is not allowed."))
	_, err = f.r.Resolve(ctx, "acme", ref)
	wantKind(t, err, contract.ErrLocked)
}

func TestKeychainLinux(t *testing.T) {
	ref := contract.Ref("keychain://minimill/acme-github")
	refs := map[base.Scope][]contract.Ref{"acme": {ref}}
	f := newFixture(t, "linux", refs, ok("ghp_linux"))
	s, err := f.r.Resolve(context.Background(), "acme", ref)
	if err != nil || s.Reveal() != "ghp_linux" {
		t.Fatalf("got %q, %v", s.Reveal(), err)
	}
	call := f.sup.last(t)
	if call.Path != "/bin/secret-tool" || !slices.Equal(call.Args, []string{"lookup", "service", "minimill", "account", "acme-github"}) {
		t.Fatalf("unexpected command %s %v", call.Path, call.Args)
	}

	f = newFixture(t, "linux", refs, exit(1, ""))
	_, err = f.r.Resolve(context.Background(), "acme", ref)
	wantKind(t, err, contract.ErrNotFound)
}

func TestOnePassword(t *testing.T) {
	ref := contract.Ref("op://Acme/minimill-github/token")
	refs := map[base.Scope][]contract.Ref{"acme": {ref}}
	ctx := context.Background()

	f := newFixture(t, "darwin", refs, ok("ghp_op"))
	s, err := f.r.Resolve(ctx, "acme", ref)
	if err != nil || s.Reveal() != "ghp_op" {
		t.Fatalf("got %q, %v", s.Reveal(), err)
	}
	call := f.sup.last(t)
	if !slices.Equal(call.Args, []string{"read", "--no-newline", string(ref)}) {
		t.Fatalf("args %v", call.Args)
	}
	if !hasEnv(call.Env, "OP_SERVICE_ACCOUNT_TOKEN") || hasEnv(call.Env, "AWS_SECRET_ACCESS_KEY") {
		t.Fatalf("op gets OP_* and the base allowlist only, got %v", call.Env)
	}

	f = newFixture(t, "darwin", refs, exit(1, "[ERROR] 2026/11/28 10:00:00 You are not currently signed in. Please run `op signin --help` for instructions"))
	_, err = f.r.Resolve(ctx, "acme", ref)
	wantKind(t, err, contract.ErrLocked)

	f = newFixture(t, "darwin", refs, exit(1, `[ERROR] 2026/11/28 10:00:00 "minimill-github" isn't an item in the "Acme" vault.`))
	_, err = f.r.Resolve(ctx, "acme", ref)
	wantKind(t, err, contract.ErrNotFound)
}

func TestGitHubCLI(t *testing.T) {
	refs := map[base.Scope][]contract.Ref{"acme": {"gh://ada-acme"}}
	ctx := context.Background()

	f := newFixture(t, "darwin", refs, ok("gho_token\n"))
	s, err := f.r.Resolve(ctx, "acme", "gh://github.com/ada-acme")
	if err != nil || s.Reveal() != "gho_token" {
		t.Fatalf("got %q, %v", s.Reveal(), err)
	}
	call := f.sup.last(t)
	if !slices.Equal(call.Args, []string{"auth", "token", "--hostname", "github.com", "--user", "ada-acme"}) {
		t.Fatalf("args %v", call.Args)
	}
	if !hasEnv(call.Env, "GH_CONFIG_DIR") || hasEnv(call.Env, "GITHUB_TOKEN") {
		t.Fatalf("gh gets GH_CONFIG_DIR but not GITHUB_TOKEN, got %v", call.Env)
	}

	f = newFixture(t, "darwin", refs, exit(1, "no oauth token found for github.com account ada-acme"))
	_, err = f.r.Resolve(ctx, "acme", "gh://ada-acme")
	wantKind(t, err, contract.ErrNotFound)
}

func TestEnv(t *testing.T) {
	refs := map[base.Scope][]contract.Ref{"acme": {"env://ACME_JIRA_TOKEN", "env://ACME_MISSING"}}
	f := newFixture(t, "darwin", refs, nil)
	s, err := f.r.Resolve(context.Background(), "acme", "env://ACME_JIRA_TOKEN")
	if err != nil || s.Reveal() != "jira-from-env" {
		t.Fatalf("got %q, %v", s.Reveal(), err)
	}
	_, err = f.r.Resolve(context.Background(), "acme", "env://ACME_MISSING")
	wantKind(t, err, contract.ErrNotFound)
}

func TestFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "token")
	open := filepath.Join(dir, "open")
	if err := os.WriteFile(good, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(open, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	refs := map[base.Scope][]contract.Ref{"acme": {
		contract.Ref("file://" + good), contract.Ref("file://" + open), contract.Ref("file://" + dir + "/missing"),
	}}
	f := newFixture(t, "darwin", refs, nil)
	ctx := context.Background()

	s, err := f.r.Resolve(ctx, "acme", contract.Ref("file://"+good))
	if err != nil || s.Reveal() != "file-token" {
		t.Fatalf("got %q, %v", s.Reveal(), err)
	}
	_, err = f.r.Resolve(ctx, "acme", contract.Ref("file://"+open))
	wantKind(t, err, contract.ErrDenied)
	if !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("the error should say how to fix it: %v", err)
	}
	wantKind(t, f.r.Check(ctx, "acme", contract.Ref("file://"+dir+"/missing")), contract.ErrNotFound)
}

func TestToolProblems(t *testing.T) {
	refs := map[base.Scope][]contract.Ref{"acme": {"op://Acme/item/field"}}
	scope, _ := secrets.NewFolderScope(refs)

	// op isn't installed.
	r := secrets.New(secrets.Options{
		Supervisor: &fakeSup{}, Scope: scope, GOOS: "darwin",
		LookPath: func(string) (string, error) { return "", exec.ErrNotFound },
	})
	_, err := r.Resolve(context.Background(), "acme", "op://Acme/item/field")
	wantKind(t, err, contract.ErrUnavailable)
	if !strings.Contains(err.Error(), "install the 1Password CLI") {
		t.Fatalf("the error should say how to install op: %v", err)
	}

	// op waits for Touch ID longer than the timeout: the store needs the user.
	slow := &fakeSup{answer: func(base.ProcSpec) (proc.Result, error) {
		time.Sleep(200 * time.Millisecond)
		return proc.Result{}, context.DeadlineExceeded
	}}
	r = secrets.New(secrets.Options{
		Supervisor: slow, Scope: scope, GOOS: "darwin", Timeout: 50 * time.Millisecond,
		LookPath: func(n string) (string, error) { return "/bin/" + n, nil },
	})
	_, err = r.Resolve(context.Background(), "acme", "op://Acme/item/field")
	wantKind(t, err, contract.ErrLocked)
}

func TestNoScopeResolvesNothing(t *testing.T) {
	r := secrets.New(secrets.Options{Environ: func() []string { return daemonEnv }})
	_, err := r.Resolve(context.Background(), "acme", "env://ACME_JIRA_TOKEN")
	wantKind(t, err, contract.ErrDenied)
}

func TestStore(t *testing.T) {
	stored := `tok "with" \ odd`
	answer := func(spec base.ProcSpec) (proc.Result, error) {
		if slices.Contains(spec.Args, "find-generic-password") {
			return proc.Result{Stdout: []byte(stored + "\n")}, nil
		}
		return proc.Result{}, nil
	}
	f := newFixture(t, "darwin", nil, answer)
	ctx := context.Background()
	if err := f.r.Store(ctx, "keychain://minimill/api/jira", stored); err != nil {
		t.Fatal(err)
	}
	if got := f.sup.calls[0].Args; !slices.Equal(got, []string{"-i"}) {
		t.Errorf("the value must go in on stdin, not as an argument: %v", got)
	}
	want := `add-generic-password -U -s "minimill/api" -a "jira" -w "tok \"with\" \\ odd"` + "\n"
	if f.sup.stdins[0] != want {
		t.Errorf("stdin = %q, want %q", f.sup.stdins[0], want)
	}
	if hasEnv(f.sup.calls[0].Env, "GITHUB_TOKEN") {
		t.Error("security must get the tool environment only")
	}

	// security -i exits 0 even when it fails: a value that doesn't read
	// back is an error.
	if err := f.r.Store(ctx, "keychain://minimill/api/jira", "something else"); err == nil {
		t.Error("want an error when the value doesn't read back")
	}
	wantKind(t, f.r.Store(ctx, "env://TOKEN", "x"), contract.ErrInvalidRef)
	wantKind(t, f.r.Store(ctx, "keychain://minimill/api/jira", "two\nlines"), contract.ErrInvalidRef)
	wantKind(t, f.r.Store(ctx, "keychain://minimill/api/jira", ""), contract.ErrInvalidRef)
}

// TestRealKeychain adds a throwaway item to the login keychain, resolves it
// through the real supervisor and /usr/bin/security, and deletes it. Run
// with MINIMILL_KEYCHAIN_TEST=1 on macOS.
func TestRealKeychain(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Getenv("MINIMILL_KEYCHAIN_TEST") != "1" {
		t.Skip("set MINIMILL_KEYCHAIN_TEST=1 on macOS to run")
	}
	service := "minimill-test"
	account := "item-" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	add := exec.Command("security", "add-generic-password", "-s", service, "-a", account, "-w", "real-value", "-U")
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("adding test item: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("security", "delete-generic-password", "-s", service, "-a", account).Run() })

	ref := contract.Ref("keychain://" + service + "/" + account)
	scope, _ := secrets.NewFolderScope(map[base.Scope][]contract.Ref{"acme": {ref, "keychain://minimill-test/absent"}})
	r := secrets.New(secrets.Options{Supervisor: &procimpl.Supervisor{}, Scope: scope})
	ctx := context.Background()

	if err := r.Check(ctx, "acme", ref); err != nil {
		t.Fatal(err)
	}
	s, err := r.Resolve(ctx, "acme", ref)
	if err != nil || s.Reveal() != "real-value" {
		t.Fatalf("got %q, %v", s.Reveal(), err)
	}
	_, err = r.Resolve(ctx, "acme", "keychain://minimill-test/absent")
	wantKind(t, err, contract.ErrNotFound)

	// Store replaces it through security -i.
	if err := r.Store(ctx, ref, `new "value"`); err != nil {
		t.Fatal(err)
	}
	if s, err := r.Resolve(ctx, "acme", ref); err != nil || s.Reveal() != `new "value"` {
		t.Fatalf("after Store: %q, %v", s.Reveal(), err)
	}
}

// TestDotenv: a variable of a .env file, in the common format; storing
// replaces its line and keeps the rest; a new file is only yours.
func TestDotenv(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, "proj", ".env")
	ref := func(name string) contract.Ref { return contract.Ref("dotenv://" + env + "#" + name) }
	names := []string{"PLAIN", "SPACED", "DOUBLE", "SINGLE", "EXPORTED", "COMMENTED", "TWICE", "NEW", "MISSING", "QUOTED"}
	var refs []contract.Ref
	for _, n := range names {
		refs = append(refs, ref(n))
	}
	f := newFixture(t, "darwin", map[base.Scope][]contract.Ref{"acme": refs}, nil)
	ctx := context.Background()

	wantKind(t, f.r.Check(ctx, "acme", ref("PLAIN")), contract.ErrNotFound) // no file yet
	// Storing makes the file, readable only by you.
	if err := f.r.Store(ctx, ref("PLAIN"), "first"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(env); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("new file: %v %v", info, err)
	}
	// Your own lines, in the forms people write.
	text := "# tokens\nPLAIN=first\nSPACED = with spaces  \nDOUBLE=\"a \\\"b\\\" c\"\nSINGLE='x # y'\n" +
		"export EXPORTED=exp\nCOMMENTED=val # note\nTWICE=old\nTWICE=new\n"
	if err := os.WriteFile(env, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"PLAIN": "first", "SPACED": "with spaces", "DOUBLE": `a "b" c`, "SINGLE": "x # y",
		"EXPORTED": "exp", "COMMENTED": "val", "TWICE": "new",
	} {
		s, err := f.r.Resolve(ctx, "acme", ref(name))
		if err != nil || s.Reveal() != want {
			t.Errorf("%s = %q, %v; want %q", name, s.Reveal(), err, want)
		}
	}
	_, err := f.r.Resolve(ctx, "acme", ref("MISSING"))
	wantKind(t, err, contract.ErrNotFound)

	// Storing replaces the line, drops a later duplicate, appends a new
	// name, quotes what needs it, and keeps comments and order.
	for name, v := range map[string]string{"PLAIN": "second", "TWICE": "newest", "NEW": "n-1", "QUOTED": `has "quotes" and spaces`} {
		if err := f.r.Store(ctx, ref(name), v); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := os.ReadFile(env)
	for _, want := range []string{"# tokens\nPLAIN=second\nSPACED", "TWICE=newest\n", "NEW=n-1\n", `QUOTED="has \"quotes\" and spaces"`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("file lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(string(got), "TWICE=") != 1 {
		t.Errorf("duplicate kept:\n%s", got)
	}
	if s, _ := f.r.Resolve(ctx, "acme", ref("QUOTED")); s.Reveal() != `has "quotes" and spaces` {
		t.Errorf("quoted round trip: %q", s.Reveal())
	}
	if c, err := secrets.Canonical("dotenv://~/x/.env#A"); err != nil || !strings.HasPrefix(string(c), "dotenv:///") {
		t.Errorf("canonical: %s %v", c, err)
	}
	for _, bad := range []contract.Ref{"dotenv://relative/.env#A", "dotenv:///abs/.env", "dotenv:///abs/.env#1A"} {
		if _, err := secrets.Canonical(bad); err == nil {
			t.Errorf("%s should be invalid", bad)
		}
	}
}
