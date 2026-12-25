package protocol_test

// The connector contract is published as schemas (connectorsdk/schema).
// These tests check Minimill's own types and the SDK's against them, so
// neither can drift from the contract.

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/connectorsdk/schema"
	"github.com/Yud/minimill/internal/connectors/builtin"
	"github.com/Yud/minimill/internal/connectors/protocol"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/lib/jsonrpc"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

type node = map[string]any

// docs are the schema files, by name.
func docs(t *testing.T) map[string]node {
	t.Helper()
	out := map[string]node{}
	for _, name := range []string{schema.Manifest, schema.Protocol} {
		raw, err := fs.ReadFile(schema.FS(), name)
		if err != nil {
			t.Fatal(err)
		}
		var n node
		if err := json.Unmarshal(raw, &n); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out[name] = n
	}
	return out
}

// methods are the OpenRPC document's methods, by name.
func methods(t *testing.T, d map[string]node) map[string]node {
	out := map[string]node{}
	for _, m := range d[schema.Protocol]["methods"].([]any) {
		m := m.(node)
		out[m["name"].(string)] = m
	}
	return out
}

func TestMethods(t *testing.T) {
	d := docs(t)
	got := slices.Sorted(maps.Keys(methods(t, d)))
	internal := []string{protocol.MethodDescribe, protocol.MethodInitialize, protocol.MethodCheck, protocol.MethodRead,
		protocol.MethodAct, protocol.MethodPoll, protocol.MethodAuthUpdate, protocol.MethodShutdown}
	sdk := []string{connectorsdk.MethodDescribe, connectorsdk.MethodInitialize, connectorsdk.MethodCheck, connectorsdk.MethodRead,
		connectorsdk.MethodAct, connectorsdk.MethodPoll, connectorsdk.MethodAuthUpdate, connectorsdk.MethodShutdown}
	slices.Sort(internal)
	slices.Sort(sdk)
	if !slices.Equal(got, internal) || !slices.Equal(got, sdk) {
		t.Errorf("methods: schema %v, protocol %v, SDK %v", got, internal, sdk)
	}
}

func TestErrorCodes(t *testing.T) {
	d := docs(t)
	codes := map[string]int{}
	for name, e := range d[schema.Protocol]["components"].(node)["errors"].(node) {
		codes[name] = int(e.(node)["code"].(float64))
	}
	want := map[string][2]int{
		"unauthorized":     {protocol.CodeUnauthorized, connectorsdk.CodeUnauthorized},
		"not_found":        {protocol.CodeNotFound, connectorsdk.CodeNotFound},
		"rate_limited":     {protocol.CodeRateLimited, connectorsdk.CodeRateLimited},
		"invalid_input":    {protocol.CodeInvalidInput, connectorsdk.CodeInvalidInput},
		"unavailable":      {protocol.CodeUnavailable, connectorsdk.CodeUnavailable},
		"unsupported":      {protocol.CodeUnsupported, connectorsdk.CodeUnsupported},
		"parse_error":      {jsonrpc.CodeParseError, connectorsdk.CodeParseError},
		"invalid_request":  {jsonrpc.CodeInvalidRequest, connectorsdk.CodeInvalidRequest},
		"method_not_found": {jsonrpc.CodeMethodNotFound, connectorsdk.CodeMethodNotFound},
		"invalid_params":   {jsonrpc.CodeInvalidParams, connectorsdk.CodeInvalidParams},
		"internal_error":   {jsonrpc.CodeInternalError, connectorsdk.CodeInternalError},
	}
	if len(codes) != len(want) {
		t.Errorf("schema errors %v, want %d", codes, len(want))
	}
	for name, w := range want {
		if codes[name] != w[0] || codes[name] != w[1] {
			t.Errorf("%s: schema %d, protocol %d, SDK %d", name, codes[name], w[0], w[1])
		}
	}
	// Each SDK kind's code is named for the kind, and every connector
	// kind has its code in the schema.
	for kind, code := range connectorsdk.ErrorCodes {
		if codes[string(kind)] != code {
			t.Errorf("SDK kind %s has code %d, schema %d", kind, code, codes[string(kind)])
		}
	}
	// Minimill reads each of those codes as the kind of the same name.
	for kind, code := range connectorsdk.ErrorCodes {
		if got := protocol.FromRPC(&jsonrpc.Error{Code: code, Message: "x"}).Kind; string(got) != string(kind) {
			t.Errorf("code %d is kind %s inside Minimill, %s in the SDK", code, got, kind)
		}
	}
}

// pair is a Go type and the schema it must match.
type pair struct {
	name string
	typ  reflect.Type
	doc  string // the file the schema is in
	sch  node
}

func pairs(t *testing.T, d map[string]node) []pair {
	ms := methods(t, d)
	params := func(method string) node {
		props, req := node{}, []any{}
		for _, p := range ms[method]["params"].([]any) {
			p := p.(node)
			s, _ := p["schema"].(node)
			if s == nil {
				s = node{}
			}
			props[p["name"].(string)] = s
			if p["required"] == true {
				req = append(req, p["name"])
			}
		}
		return node{"type": "object", "properties": props, "required": req}
	}
	result := func(method string) node { return ms[method]["result"].(node)["schema"].(node) }
	m, p := schema.Manifest, schema.Protocol
	return []pair{
		{"manifest", reflect.TypeFor[connector.Manifest](), m, d[m]},
		{"SDK manifest", reflect.TypeFor[connectorsdk.Manifest](), m, d[m]},
		{"describe result", reflect.TypeFor[connector.Manifest](), p, result("describe")},
		{"initialize params", reflect.TypeFor[protocol.InitializeParams](), p, params("initialize")},
		{"SDK initialize params", reflect.TypeFor[connectorsdk.InitializeParams](), p, params("initialize")},
		{"check result", reflect.TypeFor[connector.CheckResult](), p, result("check")},
		{"SDK check result", reflect.TypeFor[connectorsdk.CheckResult](), p, result("check")},
		{"read params", reflect.TypeFor[protocol.ReadParams](), p, params("read")},
		{"SDK read params", reflect.TypeFor[connectorsdk.ReadParams](), p, params("read")},
		{"act params", reflect.TypeFor[protocol.ActParams](), p, params("act")},
		{"SDK act params", reflect.TypeFor[connectorsdk.ActParams](), p, params("act")},
		{"poll params", reflect.TypeFor[protocol.PollParams](), p, params("poll")},
		{"SDK poll params", reflect.TypeFor[connectorsdk.PollParams](), p, params("poll")},
		{"poll result", reflect.TypeFor[protocol.PollResult](), p, result("poll")},
		{"SDK poll result", reflect.TypeFor[connectorsdk.PollResult](), p, result("poll")},
		{"auth.update params", reflect.TypeFor[protocol.AuthUpdateParams](), p, params("auth.update")},
		{"SDK auth.update params", reflect.TypeFor[connectorsdk.AuthUpdateParams](), p, params("auth.update")},
		{"error data", reflect.TypeFor[connectorsdk.ErrorData](), p, d[p]["components"].(node)["schemas"].(node)["error_data"].(node)},
	}
}

// TestTypesMatchSchemas checks each Go type's JSON fields against its
// schema's properties, with their types, recursively: no field is missing
// from either side, and a field the schema requires is always sent.
func TestTypesMatchSchemas(t *testing.T) {
	d := docs(t)
	for _, p := range pairs(t, d) {
		c := &checker{t: t, docs: d, seen: map[string]bool{}}
		c.check(p.name, p.typ, p.doc, p.sch)
	}
}

type checker struct {
	t    *testing.T
	docs map[string]node
	seen map[string]bool // type and schema pairs already checked
}

// resolve follows $refs: "#/…" in doc, "<file>" or "<file>#/…".
func (c *checker) resolve(doc string, s node) (string, node) {
	for {
		ref, ok := s["$ref"].(string)
		if !ok {
			return doc, s
		}
		file, ptr, _ := strings.Cut(ref, "#")
		if file != "" {
			doc = file
		}
		target := any(c.docs[doc])
		for _, part := range strings.Split(strings.TrimPrefix(ptr, "/"), "/") {
			if part == "" {
				continue
			}
			target = target.(node)[part]
		}
		if target == nil {
			c.t.Fatalf("%s: unresolved $ref %s", doc, ref)
		}
		s = target.(node)
	}
}

var (
	rawType  = reflect.TypeFor[json.RawMessage]()
	timeType = reflect.TypeFor[time.Time]()
)

func (c *checker) check(path string, typ reflect.Type, doc string, s node) {
	t := c.t
	doc, s = c.resolve(doc, s)
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.ConvertibleTo(rawType) && typ.Kind() == reflect.Slice && typ.Elem().Kind() == reflect.Uint8 {
		if _, ok := s["type"]; ok {
			t.Errorf("%s: free-form JSON in Go, but the schema has a type: %v", path, s["type"])
		}
		return
	}
	want := schemaType(s)
	if typ == timeType {
		if want != "string" || s["format"] != "date-time" {
			t.Errorf("%s: a time, but the schema has type %q, format %v", path, want, s["format"])
		}
		return
	}
	switch typ.Kind() {
	case reflect.String:
		c.want(path, want, "string")
	case reflect.Bool:
		c.want(path, want, "boolean")
	case reflect.Int, reflect.Int64, reflect.Int32:
		c.want(path, want, "integer")
	case reflect.Float64, reflect.Float32:
		c.want(path, want, "number")
	case reflect.Slice:
		c.want(path, want, "array")
		if items, ok := s["items"].(node); ok {
			c.check(path+"[]", typ.Elem(), doc, items)
		} else {
			t.Errorf("%s: the schema has no items", path)
		}
	case reflect.Map:
		c.want(path, want, "object")
		if ap, ok := s["additionalProperties"].(node); ok {
			c.check(path+"{}", typ.Elem(), doc, ap)
		} else {
			t.Errorf("%s: a map in Go, but the schema has no additionalProperties", path)
		}
	case reflect.Struct:
		c.want(path, want, "object")
		key := typ.String() + " " + path
		if c.seen[key] {
			return
		}
		c.seen[key] = true
		props, _ := s["properties"].(node)
		fields := map[string]reflect.StructField{}
		optional := map[string]bool{}
		for i := range typ.NumField() {
			f := typ.Field(i)
			tag := f.Tag.Get("json")
			if !f.IsExported() || tag == "-" {
				continue
			}
			name, opts, _ := strings.Cut(tag, ",")
			if name == "" {
				name = f.Name
			}
			fields[name] = f
			optional[name] = strings.Contains(opts, "omitempty") || strings.Contains(opts, "omitzero")
		}
		for name := range props {
			if _, ok := fields[name]; !ok {
				t.Errorf("%s: the schema has %s, %s doesn't", path, name, typ)
			}
		}
		for name, f := range fields {
			ps, ok := props[name].(node)
			if !ok {
				t.Errorf("%s: %s has %s, the schema doesn't", path, typ, name)
				continue
			}
			c.check(path+"."+name, f.Type, doc, ps)
		}
		req, _ := s["required"].([]any)
		for _, r := range req {
			if optional[r.(string)] {
				t.Errorf("%s: the schema requires %s, but %s may leave it out", path, r, typ)
			}
		}
	default:
		t.Errorf("%s: no rule for Go kind %s", path, typ.Kind())
	}
}

func (c *checker) want(path, got, want string) {
	if got != want {
		c.t.Errorf("%s: %s in Go, %q in the schema", path, want, got)
	}
}

// schemaType is a schema's type, ignoring "null".
func schemaType(s node) string {
	switch v := s["type"].(type) {
	case string:
		return v
	case []any:
		for _, x := range v {
			if x != "null" {
				return x.(string)
			}
		}
	}
	return ""
}

// TestBuiltinManifestsFitTheSchema validates real manifests, the built-in
// connectors', against the manifest's JSON Schema.
func TestBuiltinManifestsFitTheSchema(t *testing.T) {
	raw, err := fs.ReadFile(schema.FS(), schema.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	const u = "https://minimill.invalid/connectorsdk/manifest.schema.json"
	comp := jsonschema.NewCompiler()
	if err := comp.AddResource(u, doc); err != nil {
		t.Fatal(err)
	}
	s, err := comp.Compile(u)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range builtin.Names() {
		c, _ := builtin.New(name)
		b, err := json.Marshal(c.Manifest())
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(inst); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A wrong manifest doesn't fit.
	inst, _ := jsonschema.UnmarshalJSON(strings.NewReader(`{"name": "Bad Name", "version": "1", "protocol": 1, "display": {"label": "x", "credential": {"help": "x"}}, "match": {}}`))
	if s.Validate(inst) == nil {
		t.Error("a manifest with a bad name fits the schema")
	}
}
