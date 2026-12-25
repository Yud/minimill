package expr

import (
	"reflect"
	"slices"
	"strings"

	"github.com/nikolalohinski/gonja/v2/nodes"
)

// Paths finds the fields a template reads under a name: for
// "{{ event.payload.pr.number }}" and root event it returns
// [[payload pr number]]. Attribute (a.b) and string item (a['b']) access
// both count; a number index (a[0]) or a computed one ends the path
// there. Only the longest paths are returned, each once, in the order
// found: event.payload.labels is left out when event.payload.labels.x is
// there. A method call (event.payload.title.lower()) shows as a path that
// ends in the method's name, so a checker stops at fields that aren't
// objects.
func (t *Template) Paths(root string) [][]string {
	var all [][]string
	w := walker{seen: map[string]bool{}, visited: map[uintptr]bool{}, visit: func(n any) {
		node, ok := n.(nodes.Node)
		if !ok {
			return
		}
		if p, ok := pathOf(node, root); ok && len(p) > 0 {
			all = append(all, p)
		}
	}}
	for _, n := range t.t.Root().Nodes {
		w.walk(reflect.ValueOf(n))
	}
	var out [][]string
	seen := map[string]bool{}
	for _, p := range all {
		key := strings.Join(p, "\x00")
		if seen[key] || slices.ContainsFunc(all, func(q []string) bool { return len(q) > len(p) && slices.Equal(q[:len(p)], p) }) {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// Paths finds the fields an expression reads; see Template.Paths.
func (e *Expr) Paths(root string) [][]string { return e.t.Paths(root) }

// pathOf returns the names after root in a chain of attribute and string
// item accesses that starts at root.
func pathOf(n nodes.Node, root string) ([]string, bool) {
	switch n := n.(type) {
	case *nodes.GetAttribute:
		if n.Attribute == "" {
			return nil, false // a number index: a.0
		}
		p, ok := pathOf(n.Node, root)
		return append(p, n.Attribute), ok
	case *nodes.GetItem:
		s, isStr := n.Arg.(*nodes.String)
		if !isStr {
			return nil, false
		}
		p, ok := pathOf(n.Node, root)
		return append(p, s.Val), ok
	}
	return nil, isName(n, root)
}
