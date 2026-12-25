package host

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/lib/schema"
)

var (
	connectorName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	operationName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
)

// compiled is a validated manifest with its schemas compiled.
type compiled struct {
	manifest connector.Manifest
	schemas  map[string]*jsonschema.Schema // "<kind>:<op>:<input|output>"
	// ifaces are the interface schemas an operation or event must also
	// satisfy, by the same keys ("event:<type>:payload" for events).
	ifaces map[string]ifaceSchema
}

// ifaceSchema is an interface's schema, and the interface's name.
type ifaceSchema struct {
	iface  string
	schema *jsonschema.Schema
}

// ValidateManifest checks a manifest as the host does when it loads the
// connector: for connectors' own tests.
func ValidateManifest(m connector.Manifest) error {
	_, err := compileManifest(m)
	return err
}

func schemaKey(kind, op, dir string) string { return kind + ":" + op + ":" + dir }

// compileManifest validates a manifest returned by describe.
func compileManifest(m connector.Manifest) (*compiled, error) {
	if !connectorName.MatchString(m.Name) {
		return nil, fmt.Errorf("invalid connector name %q", m.Name)
	}
	if connector.IsInterface(m.Name) {
		return nil, fmt.Errorf("connector name %q is an interface's", m.Name)
	}
	if m.Version == "" {
		return nil, fmt.Errorf("connector %s: version is required", m.Name)
	}
	if m.Protocol != connector.ProtocolVersion {
		return nil, fmt.Errorf("connector %s speaks protocol %d, this build speaks %d", m.Name, m.Protocol, connector.ProtocolVersion)
	}
	switch m.AuthMode {
	case "", "direct", "proxy":
	default:
		return nil, fmt.Errorf("connector %s: unknown auth_mode %q", m.Name, m.AuthMode)
	}
	for _, k := range m.Auth {
		if k != connector.CredentialToken && k != connector.CredentialBasic {
			return nil, fmt.Errorf("connector %s: unknown credential kind %q", m.Name, k)
		}
	}

	c := &compiled{manifest: m, schemas: map[string]*jsonschema.Schema{}, ifaces: map[string]ifaceSchema{}}
	groups := []struct {
		kind string
		ops  map[string]connector.Operation
	}{
		{"action", m.Actions},
		{"read", m.Reads},
		{"query", m.Queries},
	}
	for _, g := range groups {
		for name, op := range g.ops {
			if !operationName.MatchString(name) {
				return nil, fmt.Errorf("connector %s: invalid %s name %q", m.Name, g.kind, name)
			}
			if op.Outward && g.kind != "action" {
				return nil, fmt.Errorf("connector %s: %s %s can't be outward; only actions are", m.Name, g.kind, name)
			}
			if op.Creates != "" {
				if g.kind != "action" {
					return nil, fmt.Errorf("connector %s: %s %s can't create a resource; only actions do", m.Name, g.kind, name)
				}
				r, ok := m.Resources[op.Creates]
				switch {
				case !ok:
					return nil, fmt.Errorf("connector %s: action %s creates %q, which isn't one of its resources", m.Name, name, op.Creates)
				case r.Title == "":
					return nil, fmt.Errorf("connector %s: action %s creates %s, which has no title", m.Name, name, op.Creates)
				}
			}
			for dir, raw := range map[string]json.RawMessage{"input": op.InputSchema, "output": op.OutputSchema} {
				if len(raw) == 0 {
					continue
				}
				key := schemaKey(g.kind, name, dir)
				s, err := compileSchema(m.Name, key, raw)
				if err != nil {
					return nil, fmt.Errorf("connector %s: %s %s: %s schema: %w", m.Name, g.kind, name, dir, err)
				}
				c.schemas[key] = s
			}
		}
	}
	for name, r := range m.Resources {
		if _, ok := m.Reads[r.Resolve]; r.Resolve != "" && !ok {
			return nil, fmt.Errorf("connector %s: resource %s resolves by read %q, which isn't declared", m.Name, name, r.Resolve)
		}
	}
	for name, ev := range m.Events {
		if ev.Query == "" {
			continue
		}
		if _, ok := m.Queries[ev.Query]; !ok {
			return nil, fmt.Errorf("connector %s: event %s: query %q isn't declared", m.Name, name, ev.Query)
		}
	}
	if m.Git != nil && m.Git.Username == "" {
		return nil, fmt.Errorf("connector %s: git: username is required", m.Name)
	}
	for name, impl := range m.Implements {
		if err := c.implementation(name, impl); err != nil {
			return nil, fmt.Errorf("connector %s: implements %s: %w", m.Name, name, err)
		}
	}
	return c, nil
}

// implementation checks that a connector implements an interface as it
// says: every name it maps exists on both sides, and its events'
// examples fit the interface. It records the interface's schemas, which
// the connector's calls and events must satisfy too.
func (c *compiled) implementation(name string, impl connector.Implementation) error {
	m := c.manifest
	iface, ok := connector.Interfaces[name]
	if !ok {
		return fmt.Errorf("no such interface; there are %v", slices.Sorted(maps.Keys(connector.Interfaces)))
	}
	if impl.Version < 1 || impl.Version > iface.Version {
		return fmt.Errorf("version %d; this build has version %d", impl.Version, iface.Version)
	}
	ops := []struct {
		kind   string
		mapped map[string]string
		theirs map[string]connector.Operation
		mine   map[string]connector.Operation
	}{
		{"action", impl.Actions, iface.Actions, m.Actions},
		{"read", impl.Reads, iface.Reads, m.Reads},
	}
	for _, g := range ops {
		for op, own := range g.mapped {
			def, ok := g.theirs[op]
			if !ok {
				return fmt.Errorf("the interface has no %s %s", g.kind, op)
			}
			if _, ok := g.mine[own]; !ok {
				return fmt.Errorf("%s %s: the connector has no %s %s", g.kind, op, g.kind, own)
			}
			for dir, raw := range map[string]json.RawMessage{"input": def.InputSchema, "output": def.OutputSchema} {
				if len(raw) == 0 {
					continue
				}
				s, err := schema.Compile(name+"."+op+"."+dir, raw)
				if err != nil {
					return fmt.Errorf("%s %s: %s schema: %w", g.kind, op, dir, err)
				}
				c.ifaces[schemaKey(g.kind, own, dir)] = ifaceSchema{name, s}
			}
		}
	}
	for ev, own := range impl.Events {
		def, ok := iface.Events[ev]
		if !ok {
			return fmt.Errorf("the interface has no event %s", ev)
		}
		mine, ok := m.Events[own]
		if !ok {
			return fmt.Errorf("event %s: the connector has no event %s", ev, own)
		}
		s, err := schema.Compile(name+"."+ev, def.PayloadSchema)
		if err != nil {
			return fmt.Errorf("event %s: %w", ev, err)
		}
		if len(mine.Example) > 0 {
			if err := schema.Validate(s, mine.Example); err != nil {
				return fmt.Errorf("event %s: %s's example doesn't fit the interface: %w", ev, own, err)
			}
		}
		c.ifaces[schemaKey("event", own, "payload")] = ifaceSchema{name, s}
	}
	return nil
}

func compileSchema(connectorName, key string, raw json.RawMessage) (*jsonschema.Schema, error) {
	return schema.Compile(url.PathEscape(connectorName)+"/"+key, raw)
}

// validate checks data against the schemas for key, if there are any:
// the connector's own, then the interface's it implements.
func (c *compiled) validate(key string, data json.RawMessage) error {
	if s, ok := c.schemas[key]; ok {
		if err := schema.Validate(s, data); err != nil {
			return err
		}
	}
	if is, ok := c.ifaces[key]; ok {
		if err := schema.Validate(is.schema, data); err != nil {
			return fmt.Errorf("doesn't fit interface %s: %w", is.iface, err)
		}
	}
	return nil
}

func (c *compiled) accepts(kind connector.CredentialKind) bool {
	return slices.Contains(c.manifest.Auth, kind)
}

// proxyHosts are the hosts a proxy for this connector forwards to: its
// manifest's, and the host of its config URL setting (match.config_url,
// such as a GitHub Enterprise server's api_url), if it's set.
func (c *compiled) proxyHosts(config json.RawMessage) []string {
	hosts := slices.Clone(c.manifest.Hosts)
	key := c.manifest.Match.ConfigURL
	if key == "" || len(config) == 0 {
		return hosts
	}
	var settings map[string]any
	if json.Unmarshal(config, &settings) != nil {
		return hosts
	}
	if s, ok := settings[key].(string); ok {
		if u, err := url.Parse(s); err == nil && u.Host != "" && !slices.Contains(hosts, u.Host) {
			hosts = append(hosts, u.Host)
		}
	}
	return hosts
}

func (c *compiled) has(capability string) bool {
	return slices.Contains(c.manifest.Capabilities, capability)
}
