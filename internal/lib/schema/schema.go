// Package schema compiles JSON schemas and validates data against them.
package schema

import (
	"bytes"
	"encoding/json"
	"net/url"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Compile compiles a schema; id names it in errors.
func Compile(id string, raw json.RawMessage) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	u := "https://minimill.invalid/schemas/" + url.PathEscape(id) + ".json"
	comp := jsonschema.NewCompiler()
	if err := comp.AddResource(u, doc); err != nil {
		return nil, err
	}
	return comp.Compile(u)
}

// Validate checks data against a compiled schema.
func Validate(s *jsonschema.Schema, data json.RawMessage) error {
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return err
	}
	return s.Validate(inst)
}

// Cache compiles each schema once, by a key its user chooses. The zero
// value is ready to use.
type Cache struct {
	mu sync.Mutex
	m  map[string]*jsonschema.Schema
}

// Validate checks data against the schema raw, compiled the first time
// key is seen. An empty schema accepts anything.
func (c *Cache) Validate(key string, raw, data json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	c.mu.Lock()
	s, ok := c.m[key]
	c.mu.Unlock()
	if !ok {
		var err error
		if s, err = Compile(key, raw); err != nil {
			return err
		}
		c.mu.Lock()
		if c.m == nil {
			c.m = map[string]*jsonschema.Schema{}
		}
		c.m[key] = s
		c.mu.Unlock()
	}
	return Validate(s, data)
}
