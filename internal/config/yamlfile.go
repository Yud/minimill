package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// maxFile bounds a config file. Config files are small; a huge one is a
// mistake.
const maxFile = 1 << 20

// yamlFile is a parsed, schema-validated config file.
type yamlFile struct {
	path string
	ast  *ast.File
	// doc is the file as JSON values (map[string]any, []any, string,
	// json.Number, bool, nil), or nil for an empty file.
	doc any
	// warnings don't stop the file from loading, such as a field with a
	// new meaning. The caller adds them to its problems.
	warnings contract.Problems
}

// readYAML reads and validates a YAML file against schema. A missing file
// returns (nil, nil).
func readYAML(path string, schema *jsonschema.Schema) (*yamlFile, contract.Problems) {
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, contract.Problems{{Position: contract.Position{File: path}, Message: err.Error()}}
	}
	return parseYAML(path, data, schema)
}

// parseYAML parses and validates YAML read from path.
func parseYAML(path string, data []byte, schema *jsonschema.Schema) (*yamlFile, contract.Problems) {
	if len(data) > maxFile {
		return nil, contract.Problems{{Position: contract.Position{File: path}, Message: fmt.Sprintf("too large (%d bytes)", len(data))}}
	}
	f, err := parser.ParseBytes(data, 0)
	if err != nil {
		return nil, contract.Problems{yamlProblem(path, err)}
	}
	if len(f.Docs) > 1 {
		return nil, contract.Problems{{Position: contract.Position{File: path}, Message: "expected one YAML document, found several"}}
	}
	yf := &yamlFile{path: path, ast: f}
	if len(bytes.TrimSpace(data)) == 0 || len(f.Docs) == 0 || f.Docs[0].Body == nil {
		return yf, nil
	}
	js, err := yaml.YAMLToJSON(data)
	if err != nil {
		return nil, contract.Problems{yamlProblem(path, err)}
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(js))
	if err != nil {
		return nil, contract.Problems{{Position: contract.Position{File: path}, Message: err.Error()}}
	}
	yf.doc = doc
	if p := yf.newerVersion(doc); p != nil {
		return nil, contract.Problems{*p}
	}
	if err := schema.Validate(doc); err != nil {
		var ve *jsonschema.ValidationError
		if !errors.As(err, &ve) {
			return nil, contract.Problems{{Position: contract.Position{File: path}, Message: err.Error()}}
		}
		return nil, yf.schemaProblems(ve, schemaKind(schema))
	}
	yf.warnings = yf.meaningWarnings(schemaKind(schema))
	return yf, nil
}

// formatVersion is the file format version this Minimill reads. Each kind of
// file (workflow, agent, triggers, ...) has its own number, all at 1 so far;
// they are checked against this one until one of them moves.
const formatVersion = 1

// newerVersion reports a file whose version is newer than this Minimill
// reads. It runs before the schema check, which a newer format may fail
// for reasons that are not the file's fault.
func (yf *yamlFile) newerVersion(doc any) *contract.Problem {
	m, _ := doc.(map[string]any)
	n, ok := m["version"].(json.Number)
	if !ok {
		return nil
	}
	v, err := n.Int64()
	if err != nil || v <= formatVersion {
		return nil
	}
	return &contract.Problem{Position: yf.pos([]string{"version"}), Field: "version",
		Message: fmt.Sprintf("this file is format version %d, but this Minimill reads up to %d: update Minimill", v, formatVersion)}
}

// listItems returns the entries of a projects or triggers file, which is
// a list or, with a version, a mapping that holds the list under key. base
// is the location of the list in the file.
func listItems(doc any, key string) (items any, base []string) {
	if m, ok := doc.(map[string]any); ok {
		return m[key], []string{key}
	}
	return doc, nil
}

// at is the location of a list entry, or of a field in it.
func at(base []string, rest ...string) []string {
	return append(append([]string{}, base...), rest...)
}

// yamlProblem turns a YAML parse error into a Problem with its position.
func yamlProblem(path string, err error) contract.Problem {
	var te interface {
		GetToken() *token.Token
		GetMessage() string
	}
	if errors.As(err, &te) && te.GetToken() != nil {
		pos := te.GetToken().Position
		return contract.Problem{Position: contract.Position{File: path, Line: pos.Line, Column: pos.Column}, Message: te.GetMessage()}
	}
	return contract.Problem{Position: contract.Position{File: path}, Message: err.Error()}
}

var printer = message.NewPrinter(language.English)

// schemaProblems flattens a validation error into one Problem per failing
// value, each at its line in the file. A field that a newer format changed
// quotes the changelog.
func (yf *yamlFile) schemaProblems(ve *jsonschema.ValidationError, fileKind string) contract.Problems {
	version := fileVersion(yf.doc)
	var out contract.Problems
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) > 0 {
			for _, c := range e.Causes {
				walk(c)
			}
			return
		}
		loc := e.InstanceLocation
		msg := e.ErrorKind.LocalizedString(printer)
		// Point at the unknown key itself rather than at its parent.
		if ap, ok := e.ErrorKind.(*kind.AdditionalProperties); ok && len(ap.Properties) == 1 {
			loc = append(append([]string{}, loc...), ap.Properties[0])
			msg = "unknown field"
		}
		msg += quote(changesFor(fileKind, version, plainField(loc)))
		out = append(out, contract.Problem{Position: yf.pos(loc), Field: fieldPath(loc), Message: msg})
	}
	walk(ve)
	return out
}

// fieldPath renders a JSON location as connectors.jira.credential or [2].repo.
func fieldPath(loc []string) string {
	var b strings.Builder
	for _, p := range loc {
		if isIndex(p) {
			fmt.Fprintf(&b, "[%s]", p)
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(p)
	}
	return b.String()
}

func isIndex(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// pos finds the position of the value at loc, or of its nearest ancestor
// that exists.
func (yf *yamlFile) pos(loc []string) contract.Position {
	p := contract.Position{File: yf.path}
	if yf.ast == nil || len(yf.ast.Docs) == 0 {
		return p
	}
	var node ast.Node = yf.ast.Docs[0].Body
	at := func(n ast.Node) {
		if n != nil && n.GetToken() != nil {
			p.Line, p.Column = n.GetToken().Position.Line, n.GetToken().Position.Column
		}
	}
	at(node)
	for _, key := range loc {
		node = unwrap(node)
		switch n := node.(type) {
		case *ast.MappingNode:
			var next ast.Node
			for _, mv := range n.Values {
				if keyText(mv.Key) == key {
					at(mv.Key)
					next = mv.Value
					break
				}
			}
			if next == nil {
				return p
			}
			node = next
		case *ast.MappingValueNode: // a mapping with a single entry
			if keyText(n.Key) != key {
				return p
			}
			at(n.Key)
			node = n.Value
		case *ast.SequenceNode:
			var i int
			if _, err := fmt.Sscan(key, &i); err != nil || i < 0 || i >= len(n.Values) {
				return p
			}
			node = n.Values[i]
			at(node)
		default:
			return p
		}
	}
	return p
}

func unwrap(n ast.Node) ast.Node {
	for {
		switch v := n.(type) {
		case *ast.AnchorNode:
			n = v.Value
		case *ast.TagNode:
			n = v.Value
		default:
			return n
		}
	}
}

func keyText(k ast.MapKeyNode) string {
	if k == nil {
		return ""
	}
	if s, ok := k.(*ast.StringNode); ok {
		return s.Value
	}
	if t := k.GetToken(); t != nil {
		return t.Value
	}
	return k.String()
}

// keys returns the keys of the mapping at loc in file order, so inputs and
// vars keep the order they were written in.
func (yf *yamlFile) keys(loc []string) []string {
	if yf.ast == nil || len(yf.ast.Docs) == 0 {
		return nil
	}
	node := yf.ast.Docs[0].Body
	for _, key := range loc {
		node = unwrap(node)
		var next ast.Node
		switch n := node.(type) {
		case *ast.MappingNode:
			for _, mv := range n.Values {
				if keyText(mv.Key) == key {
					next = mv.Value
					break
				}
			}
		case *ast.MappingValueNode:
			if keyText(n.Key) == key {
				next = n.Value
			}
		case *ast.SequenceNode:
			var i int
			if _, err := fmt.Sscan(key, &i); err == nil && i >= 0 && i < len(n.Values) {
				next = n.Values[i]
			}
		}
		if next == nil {
			return nil
		}
		node = next
	}
	var out []string
	switch n := unwrap(node).(type) {
	case *ast.MappingNode:
		for _, mv := range n.Values {
			out = append(out, keyText(mv.Key))
		}
	case *ast.MappingValueNode:
		out = append(out, keyText(n.Key))
	}
	return out
}
