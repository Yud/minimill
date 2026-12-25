package main

// `minimill connector new <name>` starts a custom connector in the
// project: a folder with a go.mod, a main.go, a manifest and a copy of the
// SDK. While the repo
// is private, go build can't download the SDK, so the connector carries
// it, and its go.mod points the SDK's module path at the copy.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/connectorsdk/schema"
	"github.com/Yud/minimill/internal/connectors/builtin"
)

// sdkModule is the SDK's import path. A connector's go.mod replaces it
// with its copy.
const sdkModule = "github.com/Yud/minimill/connectorsdk"

// connectorNameRE is the names the connector host accepts.
var connectorNameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// connectorNewCmd runs `minimill connector new <name> [project folder]`.
// The project folder defaults to the git checkout around the current
// folder, or the current folder.
func connectorNewCmd(args []string, stdout io.Writer) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New("usage: minimill connector new <name> [project folder]")
	}
	project := ""
	if len(args) == 2 {
		project = args[1]
	} else {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		project = checkoutRoot(wd)
	}
	dir, err := newConnector(project, args[0])
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "created connector %s in %s\nEdit manifest.json and main.go, then accept it: minimill connector accept <project> %s\n", args[0], dir, args[0])
	return nil
}

// checkoutRoot is the folder holding .git at or above dir, or dir.
func checkoutRoot(dir string) string {
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			return dir
		}
		d = parent
	}
}

// newConnector creates <project>/.minimill/connectors/<name>/ and
// returns it.
func newConnector(project, name string) (string, error) {
	if !connectorNameRE.MatchString(name) {
		return "", fmt.Errorf("invalid connector name %q: use lowercase letters, digits, - and _, starting with a letter", name)
	}
	if _, ok := builtin.New(name); ok {
		return "", fmt.Errorf("%s is a built-in connector's name", name)
	}
	dir := filepath.Join(project, ".minimill", "connectors", name)
	if _, err := os.Stat(dir); err == nil {
		return "", fmt.Errorf("%s already exists", dir)
	}
	files := map[string]string{
		"go.mod":                 newGoMod(name),
		"main.go":                newMain(name),
		"manifest.json":          newManifest(name),
		"connectorsdk/go.mod":    "module " + sdkModule + "\n\ngo 1.24\n",
		"connectorsdk/README.md": sdkReadme,
	}
	// The SDK's own Go files, without its tests and the file that embeds
	// them for this command.
	err := fs.WalkDir(connectorsdk.Source(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, "_test.go") || p == "source.go" {
			return err
		}
		b, err := fs.ReadFile(connectorsdk.Source(), p)
		files[path.Join("connectorsdk", p)] = string(b)
		return err
	})
	if err != nil {
		return "", err
	}
	// The schemas, for reading and for editors: manifest.json names its
	// schema.
	err = fs.WalkDir(schema.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(schema.FS(), p)
		files[path.Join("connectorsdk", "schema", p)] = string(b)
		return err
	})
	if err != nil {
		return "", err
	}
	for p, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func newGoMod(name string) string {
	return fmt.Sprintf(`module minimill.local/connectors/%s

go 1.24

require %s v0.0.0

// The SDK is copied here while Minimill's repo is private. Once it's
// public, drop this line and require a released version.
replace %s => ./connectorsdk
`, name, sdkModule, sdkModule)
}

func newManifest(name string) string {
	return fmt.Sprintf(`{
  "$schema": "./connectorsdk/schema/manifest.schema.json",
  "name": %q,
  "version": "0.1.0",
  "protocol": %d,
  "reads": {
    "echo": {
      "description": "Returns its input. Replace it with the service's reads.",
      "input_schema": {"type": "object"}
    }
  },
  "auth": ["token"],
  "hosts": ["api.example.com"],
  "display": {
    "label": %q,
    "credential": {"help": "An API token for the service."}
  },
  "match": {}
}
`, name, connectorsdk.ProtocolVersion, name)
}

func newMain(name string) string {
	return strings.ReplaceAll(mainTemplate, "NAME", name)
}

const mainTemplate = `// Command NAME is a Minimill connector. Minimill builds it with go build
// and runs it, speaking JSON-RPC over stdin and stdout. The contract is in
// connectorsdk/schema: manifest.schema.json for manifest.json, and
// protocol.openrpc.json for the methods. Write logs to stderr, never to
// stdout.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/Yud/minimill/connectorsdk"
)

//go:embed manifest.json
var manifestJSON []byte

type connector struct {
	manifest connectorsdk.Manifest

	mu    sync.Mutex
	proxy string // the proxy's base URL, in proxy mode
	token string
}

func (c *connector) Manifest() connectorsdk.Manifest { return c.manifest }

// UseProxy is called in proxy mode, the default for custom connectors:
// Minimill keeps the real token and swaps it in, only toward the manifest's
// hosts. Send every call to apiURL's result.
func (c *connector) UseProxy(baseURL string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.proxy = baseURL
	return nil
}

// apiURL is where to send a call to upstream, an https URL.
func (c *connector) apiURL(upstream string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proxy == "" {
		return upstream, nil
	}
	return connectorsdk.ProxyURL(c.proxy, upstream)
}

func (c *connector) Initialize(_ context.Context, config json.RawMessage, cred *connectorsdk.Credential) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cred != nil {
		c.token = cred.Token
	}
	return nil
}

func (c *connector) UpdateCredential(cred connectorsdk.Credential) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = cred.Token
	return nil
}

// Check calls the service with the token, and says who it logs in as.
// Replace api.example.com with the service's API, in manifest.json's hosts
// too.
func (c *connector) Check(ctx context.Context) (connectorsdk.CheckResult, error) {
	u, err := c.apiURL("https://api.example.com/me")
	if err != nil {
		return connectorsdk.CheckResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return connectorsdk.CheckResult{}, err
	}
	c.mu.Lock()
	req.Header.Set("Authorization", "Bearer "+c.token)
	c.mu.Unlock()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return connectorsdk.CheckResult{}, connectorsdk.Errorf(connectorsdk.ErrUnavailable, "%v", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return connectorsdk.CheckResult{}, connectorsdk.Errorf(connectorsdk.ErrUnauthorized, "the service rejected the token")
	case resp.StatusCode >= 300:
		return connectorsdk.CheckResult{}, connectorsdk.Errorf(connectorsdk.ErrUnavailable, "the service answered %s", resp.Status)
	}
	var me struct {
		Name string ` + "`json:\"name\"`" + `
	}
	_ = json.NewDecoder(resp.Body).Decode(&me)
	return connectorsdk.CheckResult{Account: me.Name}, nil
}

// Read fetches data, with no side effects. Check the input before calling
// the service: an input that doesn't fit the read's input_schema is
// invalid_input.
func (c *connector) Read(_ context.Context, name string, input json.RawMessage) (any, error) {
	switch name {
	case "echo":
		var in map[string]any
		if err := json.Unmarshal(input, &in); err != nil || in == nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "echo takes an object")
		}
		return input, nil
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "no read %s", name)
}

// Act performs an action. Acting twice with the same key must have the
// effect of acting once: check before you act.
func (c *connector) Act(_ context.Context, name string, _ json.RawMessage, key string) (any, error) {
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "no action %s", name)
}

func main() {
	var m connectorsdk.Manifest
	if err := json.Unmarshal(manifestJSON, &m); err != nil {
		fmt.Fprintln(os.Stderr, "manifest.json:", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := connectorsdk.Serve(ctx, os.Stdin, os.Stdout, &connector{manifest: m}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
`

const sdkReadme = `# connectorsdk

A copy of Minimill's Go SDK for connectors, made by minimill connector new.
go.mod in the folder above points the SDK's import path here, because the
SDK can't be downloaded yet. Don't edit it: a newer Minimill makes a newer
copy. schema/ holds the contract as schemas.
`
