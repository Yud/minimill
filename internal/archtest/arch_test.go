// Package archtest enforces the module import rules:
//
//   - internal/contracts/base imports nothing from internal/.
//   - Other internal/contracts/* packages import only contracts/base.
//   - internal/lib/* are libraries: pure, stateless code any module may
//     import. They import, from internal/, only contracts/base.
//   - Every other internal/<module> imports, from internal/, only
//     internal/contracts/..., internal/lib/... and its own packages.
//   - Only cmd/minimill imports the modules.
//   - connectorsdk, the Go SDK for connectors, imports nothing of
//     Minimill's but its own packages. Anything may import it.
package archtest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

const modulePath = "github.com/Yud/minimill"

type pkg struct {
	ImportPath  string
	Imports     []string
	TestImports []string
}

func TestModuleBoundaries(t *testing.T) {
	cmd := exec.Command("go", "list", "-json", modulePath+"/...")
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	dec := json.NewDecoder(bufio.NewReader(bytes.NewReader(out)))
	checked := 0
	for dec.More() {
		var p pkg
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		checked++
		// Test files may use other modules' test kits, so only production
		// imports are checked.
		for _, imp := range p.Imports {
			if why := violation(p.ImportPath, imp); why != "" {
				t.Errorf("%s imports %s: %s", rel(p.ImportPath), rel(imp), why)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no packages checked")
	}
}

func rel(path string) string { return strings.TrimPrefix(path, modulePath+"/") }

// moduleOf returns the module of an internal package ("connectors" for
// internal/connectors/host), or "" for anything else.
func moduleOf(path string) string {
	r := rel(path)
	if !strings.HasPrefix(r, "internal/") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(r, "internal/"), "/")
	return parts[0]
}

func violation(from, imp string) string {
	if !strings.HasPrefix(imp, modulePath+"/") {
		return "" // standard library or third party
	}
	f, i := rel(from), rel(imp)
	switch {
	case f == "connectorsdk" || strings.HasPrefix(f, "connectorsdk/"):
		if i != "connectorsdk" && !strings.HasPrefix(i, "connectorsdk/") {
			return "the connector SDK imports nothing of Minimill's"
		}
		return ""
	case i == "connectorsdk" || strings.HasPrefix(i, "connectorsdk/"):
		return ""
	case strings.HasPrefix(f, "cmd/"):
		return ""
	case f == "internal/archtest":
		return ""
	case f == "internal/contracts/base":
		return "contracts/base must not import anything from internal/"
	case strings.HasPrefix(f, "internal/contracts/"):
		if i != "internal/contracts/base" {
			return "contract packages may import only contracts/base"
		}
		return ""
	case strings.HasPrefix(f, "internal/lib/"):
		if i != "internal/contracts/base" && !samePackageTree(f, i) {
			return "libraries may import only contracts/base and their own packages"
		}
		return ""
	case strings.HasPrefix(i, "internal/contracts/"), strings.HasPrefix(i, "internal/lib/"):
		return ""
	case moduleOf(from) != "" && moduleOf(from) == moduleOf(imp):
		return ""
	}
	return "modules may import only internal/contracts/... and their own packages"
}

func TestViolationRules(t *testing.T) {
	m := func(s string) string { return modulePath + "/" + s }
	cases := []struct {
		from, imp string
		ok        bool
	}{
		{"internal/connectors/host", "internal/contracts/connector", true},
		{"internal/connectors/host", "internal/lib/jsonrpc", true},
		{"internal/connectors/host", "internal/proc", false},
		{"internal/contracts/connector", "internal/contracts/base", true},
		{"internal/contracts/connector", "internal/contracts/secrets", false},
		{"internal/contracts/base", "internal/contracts/connector", false},
		{"cmd/minimill", "internal/proc", true},
		{"internal/config", "internal/lib/expr", true},
		{"internal/lib/expr", "internal/contracts/base", true},
		{"internal/lib/expr", "internal/lib/expr/sub", true},
		{"internal/lib/expr", "internal/lib/other", false},
		{"internal/lib/expr", "internal/contracts/config", false},
		{"internal/lib/expr", "internal/config", false},
		{"internal/connectors/builtin/github", "connectorsdk", true},
		{"connectorsdk", "connectorsdk/schema", true},
		{"connectorsdk", "internal/contracts/connector", false},
		{"connectorsdk", "internal/lib/jsonrpc", false},
	}
	for _, c := range cases {
		got := violation(m(c.from), m(c.imp)) == ""
		if got != c.ok {
			t.Errorf("%s → %s: allowed=%v, want %v", c.from, c.imp, got, c.ok)
		}
	}
}

// samePackageTree reports whether two internal/lib packages belong to the
// same library (internal/lib/expr and internal/lib/expr/sub).
func samePackageTree(a, b string) bool {
	lib := func(p string) string {
		parts := strings.Split(strings.TrimPrefix(p, "internal/lib/"), "/")
		return parts[0]
	}
	return strings.HasPrefix(b, "internal/lib/") && lib(a) == lib(b)
}
