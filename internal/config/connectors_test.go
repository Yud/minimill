package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/config"
	contract "github.com/Yud/minimill/internal/contracts/config"
)

// connectorFiles are two projects, a connector of backend's own, and a
// global one.
var connectorFiles = map[string]string{
	".minimill/projects.yaml":                          "- { path: ~/work/backend }\n- { path: ~/work/web }\n",
	"work/backend/.git/":                               "",
	"work/web/.git/":                                   "",
	"work/backend/.minimill/connectors/bucket/go.mod":  "module example.com/bucket\n",
	"work/backend/.minimill/connectors/bucket/main.go": "package main\n\nfunc main() {}\n",
	".minimill/connectors/tickets/go.mod":              "module example.com/tickets\n",
	".minimill/connectors/tickets/main.go":             "package main\n\nfunc main() {}\n",
}

func connectorFixture(t *testing.T) fixture {
	t.Helper()
	return newFixtureOpts(t, connectorFiles, config.Options{BuiltinConnector: func(name string) bool { return name == "github" }})
}

func customConnectors(t *testing.T, f fixture, project string) map[string]contract.CustomConnector {
	t.Helper()
	list, err := f.reg.CustomConnectors(project)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]contract.CustomConnector{}
	for _, c := range list {
		out[c.Name] = c
	}
	return out
}

func TestCustomConnectorsWaitForAcceptance(t *testing.T) {
	f := connectorFixture(t)
	got := customConnectors(t, f, "backend")
	if len(got) != 2 || got["bucket"].Origin != contract.OriginProject || got["tickets"].Origin != contract.OriginShared {
		t.Fatalf("backend sees its own and the global one: %+v", got)
	}
	if got["bucket"].State != contract.ChangeNew || got["bucket"].AcceptedPath != "" {
		t.Errorf("a new connector waits to be accepted: %+v", got["bucket"])
	}
	if web := customConnectors(t, f, "web"); len(web) != 1 || web["tickets"].Name == "" {
		t.Errorf("web sees only the global one: %+v", web)
	}
	// It's listed among the changes, like a workflow.
	if c := change(t, f, "connector", "bucket"); c.State != contract.ChangeNew {
		t.Errorf("change: %+v", c)
	}
	backend := contract.RepoPath(filepath.Join(f.home, "work/backend"))
	if c, ok, err := f.reg.CustomConnector(backend, "bucket"); err != nil || !ok || c.AcceptedPath != "" {
		t.Errorf("nothing accepted to run yet: %+v %v %v", c, ok, err)
	}

	accepted, err := f.reg.AcceptConnector("backend", "bucket")
	if err != nil || accepted.State != contract.ChangeNew {
		t.Fatalf("accept: %+v %v", accepted, err)
	}
	c, ok, err := f.reg.CustomConnector(backend, "bucket")
	if err != nil || !ok || c.AcceptedPath == "" || c.State != "" {
		t.Fatalf("accepted: %+v %v %v", c, ok, err)
	}
	if _, err := os.Stat(filepath.Join(c.AcceptedPath, "main.go")); err != nil {
		t.Errorf("the accepted copy, which is built: %v", err)
	}
	if _, err := f.reg.AcceptConnector("backend", "bucket"); !errors.Is(err, contract.ErrNoChange) {
		t.Errorf("nothing left to accept: %v", err)
	}

	// An edit runs only once accepted: the accepted copy stays.
	f.write(t, "work/backend/.minimill/connectors/bucket/main.go", "package main\n\nfunc main() { println() }\n")
	edited, _, _ := f.reg.CustomConnector(backend, "bucket")
	if edited.State != contract.ChangeModified || edited.AcceptedPath != c.AcceptedPath {
		t.Errorf("changed: %+v", edited)
	}
	// Another project doesn't see backend's connector.
	if _, ok, _ := f.reg.CustomConnector(contract.RepoPath(filepath.Join(f.home, "work/web")), "bucket"); ok {
		t.Error("web must not see backend's connector")
	}
}

func TestProjectConnectorWinsOverGlobal(t *testing.T) {
	f := connectorFixture(t)
	f.write(t, "work/backend/.minimill/connectors/tickets/go.mod", "module example.com/mytickets\n")
	backend := contract.RepoPath(filepath.Join(f.home, "work/backend"))
	if _, err := f.reg.AcceptConnector("web", "tickets"); err != nil {
		t.Fatal(err)
	}
	// backend's own isn't accepted yet: the global one runs.
	if c, _, _ := f.reg.CustomConnector(backend, "tickets"); c.Origin != contract.OriginShared {
		t.Errorf("a new connector doesn't shadow an accepted one: %+v", c)
	}
	if _, err := f.reg.AcceptConnector("backend", "tickets"); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := f.reg.CustomConnector(backend, "tickets"); c.Origin != contract.OriginProject {
		t.Errorf("the project's own wins: %+v", c)
	}
	got := customConnectors(t, f, "backend")
	if c := got["tickets"]; c.Origin != contract.OriginProject || !c.AlsoGlobal {
		t.Errorf("listed once, as the project's, also global: %+v", c)
	}
}

func TestShareConnector(t *testing.T) {
	f := connectorFixture(t)
	if _, err := f.reg.ShareConnector("backend", "bucket"); !errors.Is(err, contract.ErrChanged) {
		t.Errorf("an unaccepted connector can't be shared: %v", err)
	}
	if _, err := f.reg.AcceptConnector("backend", "bucket"); err != nil {
		t.Fatal(err)
	}
	shared, err := f.reg.ShareConnector("backend", "bucket")
	if err != nil {
		t.Fatal(err)
	}
	if shared.Origin != contract.OriginShared || shared.State != "" || shared.AcceptedPath == "" ||
		shared.Path != filepath.Join(f.home, ".minimill/connectors/bucket") {
		t.Errorf("shared, accepted: %+v", shared)
	}
	if b, err := os.ReadFile(filepath.Join(shared.Path, "main.go")); err != nil || !strings.Contains(string(b), "func main") {
		t.Errorf("copied: %q %v", b, err)
	}
	// Every project can use it now; backend keeps its own copy.
	if c, ok, _ := f.reg.CustomConnector(contract.RepoPath(filepath.Join(f.home, "work/web")), "bucket"); !ok || c.AcceptedPath == "" {
		t.Errorf("web runs the shared copy: %+v", c)
	}
	if c := customConnectors(t, f, "backend")["bucket"]; c.Origin != contract.OriginProject || !c.AlsoGlobal {
		t.Errorf("backend's copy, also global: %+v", c)
	}
	if _, err := os.Stat(filepath.Join(f.home, "work/backend/.minimill/connectors/bucket/main.go")); err != nil {
		t.Errorf("the project keeps its copy: %v", err)
	}
	if _, err := f.reg.ShareConnector("web", "tickets"); !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("only a project's own connector is shared: %v", err)
	}
}

func TestConnectorNamedLikeABuiltinIsRefused(t *testing.T) {
	f := connectorFixture(t)
	f.write(t, "work/backend/.minimill/connectors/github/go.mod", "module example.com/github\n")
	f.write(t, "work/backend/.minimill/connectors/nomod/main.go", "package main\n")
	for _, name := range []string{"github", "nomod"} {
		c := customConnectors(t, f, "backend")[name]
		if len(c.Problems.Errors()) == 0 {
			t.Errorf("%s: want a problem: %+v", name, c)
		}
		if _, err := f.reg.AcceptConnector("backend", name); err == nil {
			t.Errorf("%s can't be accepted", name)
		}
	}
}

func TestDeleteConnector(t *testing.T) {
	f := connectorFixture(t)
	f.write(t, "work/backend/.minimill.yaml", "connectors:\n  bucket: {}\n  github: {}\n")
	if _, err := f.reg.AcceptConnector("backend", "bucket"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.reg.ShareConnector("backend", "bucket"); err != nil {
		t.Fatal(err)
	}
	backend := contract.RepoPath(filepath.Join(f.home, "work/backend"))

	// A shared project connector: Delete removes the project's copy only,
	// and the global copy then applies.
	c, err := f.reg.DeleteConnector("backend", "bucket")
	if err != nil {
		t.Fatal(err)
	}
	if c.Origin != contract.OriginProject || !c.AlsoGlobal {
		t.Errorf("deleted the project's copy, a global one is left: %+v", c)
	}
	if _, err := os.Stat(filepath.Join(f.home, "work/backend/.minimill/connectors/bucket")); !os.IsNotExist(err) {
		t.Errorf("the project's folder is gone: %v", err)
	}
	if got, ok, _ := f.reg.CustomConnector(backend, "bucket"); !ok || got.Origin != contract.OriginShared || got.AcceptedPath == "" {
		t.Errorf("the global copy applies: %+v", got)
	}
	if got := customConnectors(t, f, "backend")["bucket"]; got.Origin != contract.OriginShared || got.State != "" {
		t.Errorf("listed once, as the global one, with no deletion waiting: %+v", got)
	}

	// The global one: every project loses it.
	if c, err = f.reg.DeleteConnector("web", "bucket"); err != nil || c.Origin != contract.OriginShared {
		t.Fatalf("delete the global one: %+v %v", c, err)
	}
	if _, ok, _ := f.reg.CustomConnector(backend, "bucket"); ok {
		t.Error("no project sees it")
	}
	if _, err := f.reg.DeleteConnector("backend", "bucket"); !errors.Is(err, contract.ErrNotFound) {
		t.Errorf("nothing left to delete: %v", err)
	}

	// The settings that use it stay, and say it isn't found.
	b, err := os.ReadFile(filepath.Join(f.home, "work/backend/.minimill.yaml"))
	if err != nil || !strings.Contains(string(b), "bucket") {
		t.Errorf("settings kept: %q %v", b, err)
	}
	var found, builtin bool
	for _, p := range f.reg.Validate() {
		found = found || strings.Contains(p.Message, "connector bucket isn't found")
		builtin = builtin || strings.Contains(p.Message, "connector github isn't found")
	}
	if !found || builtin {
		t.Errorf("want a problem for bucket only: %v", f.reg.Validate())
	}
}
