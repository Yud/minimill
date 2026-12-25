package core

import (
	"fmt"

	"github.com/Yud/minimill/internal/lib/expr"
)

// Template data. Everything here
// is plain JSON-like values, rebuilt from checkpointed step results, so a
// replayed run renders exactly what it rendered before.

// renderValue renders every template in a value: a string that is one
// {{ expression }} keeps its type, other strings render to text, and maps
// and lists are rendered item by item.
func renderValue(v any, data map[string]any) (any, error) {
	switch v := v.(type) {
	case string:
		if !expr.HasTemplate(v) {
			return v, nil
		}
		t, err := expr.Parse(v)
		if err != nil {
			return nil, err
		}
		return t.Value(data, expr.Limits{})
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			r, err := renderValue(x, data)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			r, err := renderValue(x, data)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			out[i] = r
		}
		return out, nil
	}
	return v, nil
}

// renderText renders a template to text.
func renderText(src string, data map[string]any) (string, error) {
	if !expr.HasTemplate(src) {
		return src, nil
	}
	t, err := expr.Parse(src)
	if err != nil {
		return "", err
	}
	return t.Render(data, expr.Limits{})
}

// condition evaluates a bare condition.
func condition(src string, data map[string]any) (bool, error) {
	e, err := expr.ParseExpr(src)
	if err != nil {
		return false, err
	}
	return e.Bool(data, expr.Limits{})
}

// with returns data plus extra names.
func with(data map[string]any, extra map[string]any) map[string]any {
	out := make(map[string]any, len(data)+len(extra))
	for k, v := range data {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}
