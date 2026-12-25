// Package sandbox is strict mode's OS sandbox. On macOS it runs processes under Seatbelt, through
// `sandbox-exec -p <profile>`, with a profile made for each process:
//
//   - It may write only to the policy's folders (its workspace and a temp
//     folder) and to /dev.
//   - It may read only those, the system's files (System), and the folders
//     your tools are installed in (Tools and the ones on PATH). The rest of
//     your home, your other repos and other volumes can't be read. Names
//     and sizes (stat) still can, so tools can walk up from a workspace.
//   - Your credential files are hidden: no reading, no writing.
//   - Minimill's own folder (~/.minimill) is hidden too, but for the
//     policy's folders inside it (a run's workspace) and the project's
//     package caches (cache/<project id>). It holds the
//     daemon's API token, the database and the projects' secrets.
//   - It can't change git's config in the folders it writes to, so the
//     git commands the daemon runs there afterwards, outside the sandbox,
//     run nothing it planted.
//   - It has no Keychain access.
//   - It may connect only to localhost (and Unix sockets). Other hosts
//     are reached through Minimill's forwarding proxy (Forwarder), which
//     Wrap sets in HTTPS_PROXY and HTTP_PROXY. An Isolated policy has no
//     forwarding proxy, and may connect only to its Ports on localhost
//     and the syslog socket. It reaches no Mach services but logging's,
//     and sends no Apple Events, so it can't get out through system
//     services (`open URL`, osascript, the name resolver) either.
//
// Seatbelt has no rule that stops a process from reading the environment
// of your other processes (sysctl's KERN_PROCARGS2), so a secret in an
// environment variable isn't hidden. Linux has no sandbox yet (bubblewrap
// comes later).
package sandbox

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"

	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/sandbox"
)

// System are the folders outside your home that a sandboxed process can
// read: macOS's own files, and programs installed for every user.
var System = []string{
	"/System", "/usr", "/bin", "/sbin", "/Library", "/opt", "/nix", "/Applications",
	"/private/etc", "/private/var/db", "/private/var/select", "/dev",
}

// Tools are the folders in your home that hold installed programs and
// their libraries, relative to it. A program on PATH often needs more than
// its bin folder. Config folders don't belong here.
var Tools = []string{
	".local/bin",
	".local/share/claude",
	".local/share/mise",
	".local/share/uv",
	".local/pipx",
	".asdf",
	".bun",
	".cargo/bin",
	".cargo/registry",
	".deno",
	".nvm",
	".pyenv",
	".rbenv",
	".rustup",
	".sdkman",
	".volta",
	"go",
}

// caches are the variables that move a tool's package cache, and the folder
// each gets in a project's cache folder. The caches in your home can't be
// used: reading them would show what your other projects use, and a strict
// process that wrote to them could plant a package that you then run
// outside the sandbox.
var caches = map[string]string{
	"XDG_CACHE_HOME":    "",
	"npm_config_cache":  "npm",
	"YARN_CACHE_FOLDER": "yarn",
	"GOCACHE":           "go-build",
	"GOMODCACHE":        "go-mod",
	"PIP_CACHE_DIR":     "pip",
	"UV_CACHE_DIR":      "uv",
}

// gitDefaults keep git from the files in your home it would stop at
// (~/.gitconfig) or warn about (~/.config/git) because it can't read them.
// The clone's own config has your name and email.
var gitDefaults = map[string]string{
	"GIT_CONFIG_GLOBAL":  "/dev/null",
	"GIT_CONFIG_COUNT":   "2",
	"GIT_CONFIG_KEY_0":   "core.excludesFile",
	"GIT_CONFIG_VALUE_0": "/dev/null",
	"GIT_CONFIG_KEY_1":   "core.attributesFile",
	"GIT_CONFIG_VALUE_1": "/dev/null",
}

// projectID is what a project's id may look like: it names a folder.
var projectID = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// Hidden are the credential files and folders a sandboxed process can't
// read or write, relative to your home.
var Hidden = []string{
	".ssh",
	".gnupg",
	".aws",
	".azure",
	".kube",
	".netrc",
	".git-credentials",
	".npmrc",
	".pypirc",
	".docker/config.json",
	".config/gh",
	".config/gcloud",
	".config/git/credentials",
	".cargo/credentials",
	".cargo/credentials.toml",
	".gem/credentials",
	"Library/Keychains",
}

// gitProtected are the files and folders of a clone's .git folder that
// make git run commands or read config from elsewhere. A sandboxed process
// can't write them in its write folders. .git itself is protected too, so
// it can't be moved away and replaced.
var gitProtected = []struct {
	path   string
	folder bool
}{
	{".git", false},
	{".git/config", false},
	{".git/config.worktree", false},
	{".git/commondir", false},
	{".git/hooks", true},
	{".git/info", true},
}

// readOps are what a sandboxed process can do only in the folders it may
// read. Not file-read*, which includes stat.
const readOps = "file-read-data file-read-xattr"

// privateOps are what a sandboxed process can't do in Minimill's folder.
const privateOps = "file-read-data file-read-xattr file-write*"

// keychainServices are the Mach services that hand out Keychain items.
var keychainServices = []string{"com.apple.SecurityServer", "com.apple.securityd", "com.apple.securityd.xpc"}

// isolatedServices are the only Mach services an Isolated process may
// look up: the system log's.
var isolatedServices = []string{"com.apple.logd", "com.apple.system.logger"}

// The rules a step can hit, as Explain names them.
const (
	RuleWrite    = "files: a sandboxed step can write only to its workspace and its temp folder, and read only those, the system's files and your installed tools"
	RuleHidden   = "files: your credential files are hidden"
	RuleMinimill = "files: Minimill's own folder is hidden, but for the step's workspace"
	RuleGit      = "files: a sandboxed step can't change git's config or hooks"
	RuleKeychain = "keychain: a sandboxed step has no Keychain access"
	RuleNetwork  = "network: a sandboxed step connects to other hosts only through Minimill's proxy (HTTPS_PROXY)"
)

// noProxy are the hosts a sandboxed process connects to directly:
// Minimill's MCP server and its credential proxies are on 127.0.0.1.
const noProxy = "127.0.0.1,localhost"

// proxyEnv are the variables Wrap sets to the forwarding proxy. Some tools
// read only the lowercase names, others only the uppercase ones.
var proxyEnv = []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"}

// Seatbelt implements contracts/sandbox.Sandbox with macOS's Seatbelt.
type Seatbelt struct {
	// Home is your home folder, which Hidden is relative to.
	Home string
	// Private is Minimill's own folder, hidden but for the policy's
	// folders inside it; empty hides nothing more.
	Private string
	// Exec is the sandbox-exec executable; empty means
	// /usr/bin/sandbox-exec.
	Exec string
	// Proxy is the forwarding proxy's URL (Forwarder.URL), set in a
	// sandboxed process's HTTPS_PROXY and HTTP_PROXY. Empty sets none, and
	// the process can reach only localhost.
	Proxy string
}

var _ contract.Sandbox = (*Seatbelt)(nil)

// New returns the sandbox for this OS, or nil where there is none yet,
// and a function that stops it. private is Minimill's own folder
// (Seatbelt.Private). On macOS it starts the forwarding proxy.
func New(private string, logger *slog.Logger) (contract.Sandbox, func() error, error) {
	none := func() error { return nil }
	if goruntime.GOOS != "darwin" {
		return nil, none, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, none, fmt.Errorf("sandbox: %w", err)
	}
	fw, err := StartForwarder(logger)
	if err != nil {
		return nil, none, err
	}
	return &Seatbelt{Home: home, Private: private, Proxy: fw.URL}, fw.Close, nil
}

// Wrap implements contracts/sandbox.Sandbox.
func (s *Seatbelt) Wrap(spec base.ProcSpec, p contract.Policy) (base.ProcSpec, error) {
	if s.Home == "" {
		return base.ProcSpec{}, errors.New("sandbox: no home folder")
	}
	path := spec.Path
	if !filepath.IsAbs(path) {
		lp, err := exec.LookPath(path)
		if err != nil {
			return base.ProcSpec{}, err
		}
		path = lp
	}
	p.Read = append(append(slices.Clone(p.Read), path), s.pathFolders(spec.Env)...)
	cache, err := s.cacheFolder(p.Project)
	if err != nil {
		return base.ProcSpec{}, err
	}
	if cache != "" {
		p.Write = append(slices.Clone(p.Write), cache)
	}
	profile, err := s.Profile(p)
	if err != nil {
		return base.ProcSpec{}, err
	}
	out := spec
	out.Path = s.Exec
	if out.Path == "" {
		out.Path = "/usr/bin/sandbox-exec"
	}
	out.Args = append([]string{"-p", profile, path}, spec.Args...)
	out.Env = spec.Env
	if !p.Isolated {
		out.Env = s.env(spec.Env, cache)
	}
	return out, nil
}

// pathFolders are the folders on env's PATH, but for ones that hold your
// home or Minimill's folder: programs are there, not only in Tools. A bin
// folder comes with the lib and libexec next to it, where its programs
// keep the rest of themselves (npm is in Node's lib).
func (s *Seatbelt) pathFolders(env []string) []string {
	var out []string
	for _, kv := range env {
		v, ok := strings.CutPrefix(kv, "PATH=")
		if !ok {
			continue
		}
		for _, dir := range filepath.SplitList(v) {
			if !filepath.IsAbs(dir) || holds(resolve(dir), resolve(s.Home)) || (s.Private != "" && holds(resolve(dir), resolve(s.Private))) {
				continue
			}
			out = append(out, dir)
			if dir = filepath.Clean(dir); filepath.Base(dir) == "bin" {
				out = append(out, filepath.Join(filepath.Dir(dir), "lib"), filepath.Join(filepath.Dir(dir), "libexec"))
			}
		}
	}
	return out
}

// holds says whether path is dir or inside it.
func holds(dir, path string) bool {
	return dir == path || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// cacheFolder makes the folder that holds a project's package caches for
// its strict runs, and returns it: "" without a project or Private.
func (s *Seatbelt) cacheFolder(project string) (string, error) {
	if project == "" || s.Private == "" {
		return "", nil
	}
	if !projectID.MatchString(project) {
		return "", fmt.Errorf("sandbox: %q isn't a project id", project)
	}
	dir := filepath.Join(s.Private, "cache", project)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("sandbox: %w", err)
	}
	return dir, nil
}

// env is env with the forwarding proxy set, replacing any proxy settings
// it had, and with the defaults a process needs without your home: git's,
// and package caches in the cache folder, if there is one. A variable env
// already sets wins over a default.
func (s *Seatbelt) env(env []string, cache string) []string {
	defaults := maps.Clone(gitDefaults)
	if cache != "" {
		for k, dir := range caches {
			defaults[k] = filepath.Join(cache, dir)
		}
	}
	env = slices.Clone(env)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k == "GIT_CONFIG_COUNT" {
			// Its own numbered settings: ours would mix with them.
			maps.DeleteFunc(defaults, func(d, _ string) bool { return d != "GIT_CONFIG_GLOBAL" && strings.HasPrefix(d, "GIT_CONFIG_") })
		}
		delete(defaults, k)
	}
	for _, k := range slices.Sorted(maps.Keys(defaults)) {
		env = append(env, k+"="+defaults[k])
	}
	env = directTools(env)
	if s.Proxy == "" {
		return env
	}
	set := map[string]string{"NO_PROXY": noProxy, "no_proxy": noProxy}
	for _, k := range proxyEnv {
		set[k] = s.Proxy
	}
	out := make([]string, 0, len(env)+len(set))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if _, ok := set[strings.ToUpper(k)]; ok {
			continue
		}
		out = append(out, kv)
	}
	for _, k := range append(proxyEnv, "NO_PROXY", "no_proxy") {
		out = append(out, k+"="+set[k])
	}
	return out
}

// directTools is env with Apple's real developer tools on PATH before
// /usr/bin. git, make and cc in /usr/bin only look up the real one, and
// print errors when they can't write that lookup's cache, which they keep
// outside TMPDIR. A strict process mustn't write it: your own git goes by
// it too. It also sets SDKROOT, as that lookup does: cc finds the system's
// headers there.
func directTools(env []string) []string {
	dev := resolve("/var/db/xcode_select_link")
	if !exists(dev) {
		dev = "/Library/Developer/CommandLineTools"
	}
	bin := filepath.Join(dev, "usr", "bin")
	if !exists(bin) {
		return env
	}
	if !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "SDKROOT=") }) {
		// The command line tools', then Xcode's.
		for _, sdk := range []string{"SDKs/MacOSX.sdk", "Platforms/MacOSX.platform/Developer/SDKs/MacOSX.sdk"} {
			if sdk = filepath.Join(dev, sdk); exists(sdk) {
				env = append(env, "SDKROOT="+sdk)
				break
			}
		}
	}
	for i, kv := range env {
		v, ok := strings.CutPrefix(kv, "PATH=")
		if !ok {
			continue
		}
		dirs := filepath.SplitList(v)
		if j := slices.Index(dirs, "/usr/bin"); j >= 0 && !slices.Contains(dirs, bin) {
			env[i] = "PATH=" + strings.Join(slices.Insert(dirs, j, bin), string(filepath.ListSeparator))
		}
	}
	return env
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Profile is the Seatbelt profile for a policy. Seatbelt matches real
// paths, so every path is resolved through symlinks first (/tmp is
// /private/tmp on macOS). Later rules win over earlier ones.
func (s *Seatbelt) Profile(p contract.Policy) (string, error) {
	if len(p.Write) == 0 {
		return "", errors.New("sandbox: the policy has no folder to write to")
	}
	var write []string
	for _, w := range p.Write {
		if !filepath.IsAbs(w) {
			return "", fmt.Errorf("sandbox: %q isn't an absolute path", w)
		}
		write = append(write, resolve(w))
	}
	home := resolve(s.Home)
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n")
	b.WriteString("(deny file-write*)\n(allow file-write*\n  (subpath \"/dev\")")
	for _, w := range write {
		fmt.Fprintf(&b, "\n  (subpath %s)", quote(w))
	}
	b.WriteString(")\n(deny " + readOps + ")\n(allow " + readOps + "\n  (literal \"/\")")
	read := slices.Concat(System, write)
	for _, t := range Tools {
		read = append(read, filepath.Join(home, t), resolve(filepath.Join(s.Home, t)))
	}
	for _, r := range p.Read {
		if !filepath.IsAbs(r) {
			return "", fmt.Errorf("sandbox: %q isn't an absolute path", r)
		}
		// Both the path and where it leads, as for Hidden below.
		read = append(read, filepath.Clean(r), resolve(r))
	}
	slices.Sort(read)
	for _, r := range slices.Compact(read) {
		fmt.Fprintf(&b, "\n  (subpath %s)", quote(r))
	}
	b.WriteString(")\n(deny file-read* file-write*")
	for _, h := range Hidden {
		// Both the path and where it leads: dotfile managers often make
		// ~/.ssh or ~/.npmrc a symlink.
		lit := filepath.Join(home, h)
		fmt.Fprintf(&b, "\n  (subpath %s)", quote(lit))
		if r := resolve(filepath.Join(s.Home, h)); r != lit {
			fmt.Fprintf(&b, "\n  (subpath %s)", quote(r))
		}
	}
	b.WriteString("\n  (subpath \"/Library/Keychains\"))\n")
	if s.Private != "" {
		// Its contents can't be read, but stat still works, so tools that
		// walk up from a workspace inside it (Node's realpath) still do.
		// The allow below must name the same operations: Seatbelt doesn't
		// let an allow of file-read* undo a deny of file-read-data.
		private := resolve(s.Private)
		fmt.Fprintf(&b, "(deny %s\n  (subpath %s))\n", privateOps, quote(private))
		var inside []string
		for _, w := range write {
			if w != private && strings.HasPrefix(w, private+"/") {
				inside = append(inside, w)
			}
		}
		if len(inside) > 0 {
			b.WriteString("(allow " + privateOps)
			for _, w := range inside {
				fmt.Fprintf(&b, "\n  (subpath %s)", quote(w))
			}
			b.WriteString(")\n")
		}
	}
	b.WriteString("(deny file-write*")
	for _, w := range write {
		for _, g := range gitProtected {
			kind := "literal"
			if g.folder {
				kind = "subpath"
			}
			fmt.Fprintf(&b, "\n  (%s %s)", kind, quote(filepath.Join(w, g.path)))
		}
	}
	b.WriteString(")\n")
	if p.Isolated {
		// System services outside the sandbox could reach the network
		// for an isolated process: LaunchServices (`open URL`), Apple
		// Events, nsurlsessiond, the name resolver. It reaches none, but
		// for logging.
		b.WriteString("(deny mach-lookup)\n(allow mach-lookup")
		for _, m := range isolatedServices {
			fmt.Fprintf(&b, "\n  (global-name %s)", quote(m))
		}
		b.WriteString(")\n(deny appleevent-send)\n")
	}
	b.WriteString("(deny mach-lookup")
	for _, m := range keychainServices {
		fmt.Fprintf(&b, "\n  (global-name %s)", quote(m))
	}
	b.WriteString(")\n")
	// Seatbelt can't filter by hostname, so other hosts go through the
	// forwarding proxy, which is on localhost. Unix sockets stay open:
	// name lookups and logging use them. An isolated process may connect
	// only to its own ports, and to the syslog socket. It needs no name
	// lookups: its proxy is at 127.0.0.1. The allow always names
	// something: an empty one would allow everything.
	b.WriteString("(deny network-outbound)\n(allow network-outbound")
	if p.Isolated {
		for _, port := range p.Ports {
			if port <= 0 || port > 65535 {
				return "", fmt.Errorf("sandbox: %d isn't a port", port)
			}
			fmt.Fprintf(&b, "\n  (remote ip \"localhost:%d\")", port)
		}
		b.WriteString("\n  (remote unix-socket (path-literal \"/private/var/run/syslog\")))\n")
	} else {
		b.WriteString("\n  (remote ip \"localhost:*\")\n  (remote unix-socket))\n")
	}
	return b.String(), nil
}

// Explain implements contracts/sandbox.Sandbox. Seatbelt tells a process
// only "Operation not permitted", so the rule is found from the path on
// the line that says so.
func (s *Seatbelt) Explain(output string) string {
	home := strings.TrimSuffix(s.Home, "/")
	for line := range strings.Lines(output) {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "seckeychain") || (strings.Contains(lower, "keychain") && strings.Contains(lower, "not permitted")) {
			return RuleKeychain
		}
		if strings.Contains(lower, "connect") && (strings.Contains(lower, "not permitted") || strings.Contains(lower, "eperm")) {
			return RuleNetwork
		}
		if !strings.Contains(lower, "operation not permitted") {
			continue
		}
		for _, h := range Hidden {
			if h == "Library/Keychains" {
				continue
			}
			for _, prefix := range []string{home + "/", resolve(home) + "/", "~/"} {
				if strings.Contains(line, prefix+h) {
					return RuleHidden + " (~/" + h + ")"
				}
			}
		}
		if strings.Contains(line, "Library/Keychains") {
			return RuleKeychain
		}
		for _, g := range gitProtected[1:] {
			if strings.Contains(line, g.path) {
				return RuleGit
			}
		}
		if p := strings.TrimSuffix(s.Private, "/"); p != "" {
			if strings.Contains(line, p) || strings.Contains(line, resolve(p)) {
				return RuleMinimill
			}
		}
		return RuleWrite
	}
	return ""
}

// resolve resolves a path through symlinks, as far as it exists.
func resolve(path string) string {
	path = filepath.Clean(path)
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	dir, file := filepath.Split(path)
	if dir == path || dir == "" {
		return path
	}
	return filepath.Join(resolve(filepath.Clean(dir)), file)
}

// quote writes s as a Seatbelt (Scheme) string.
func quote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(s) + `"`
}
