package expr

import (
	"reflect"

	"github.com/nikolalohinski/gonja/v2/nodes"
)

// Comparison is a comparison of root.<Key>.<attr> with string literals,
// such as steps.follow.outcome == 'merged' (Key follow, Values [merged]).
type Comparison struct {
	Key    string
	Values []string
	// Membership marks `in [...]` (or `not in`), as opposed to == or !=.
	Membership bool
}

// Comparisons finds the comparisons of root.<key>.attr with strings in a
// template: ==, !=, in [...] and not in [...], with the literal on either
// side of == and !=. Attribute (steps.follow) and item (steps['follow'])
// access both count. The checker uses it to compare outcomes against what
// a step can end with.
func (t *Template) Comparisons(root, attr string) []Comparison {
	var out []Comparison
	w := walker{seen: map[string]bool{}, visited: map[uintptr]bool{}, visit: func(n any) {
		switch n := n.(type) {
		case *nodes.BinaryExpression:
			if n.Operator == nil || n.Operator.Token == nil {
				return
			}
			switch n.Operator.Token.Val {
			case "==", "!=":
			default:
				return
			}
			if k, ok := attrOf(n.Left, root, attr); ok {
				if s, ok := n.Right.(*nodes.String); ok {
					out = append(out, Comparison{Key: k, Values: []string{s.Val}})
				}
			} else if k, ok := attrOf(n.Right, root, attr); ok {
				if s, ok := n.Left.(*nodes.String); ok {
					out = append(out, Comparison{Key: k, Values: []string{s.Val}})
				}
			}
		case *nodes.TestExpression:
			if n.Test == nil || n.Test.Name != "in" || len(n.Test.Args) != 1 {
				return
			}
			k, ok := attrOf(n.Expression, root, attr)
			if !ok {
				return
			}
			var vals []string
			var items []nodes.Expression
			switch l := n.Test.Args[0].(type) {
			case *nodes.List:
				items = l.Val
			case *nodes.Tuple:
				items = l.Val
			default:
				return
			}
			for _, it := range items {
				s, ok := it.(*nodes.String)
				if !ok {
					return // not all literals: can't be checked
				}
				vals = append(vals, s.Val)
			}
			out = append(out, Comparison{Key: k, Values: vals, Membership: true})
		}
	}}
	for _, n := range t.t.Root().Nodes {
		w.walk(reflect.ValueOf(n))
	}
	return out
}

// Comparisons finds comparisons in an expression; see Template.Comparisons.
func (e *Expr) Comparisons(root, attr string) []Comparison { return e.t.Comparisons(root, attr) }

// attrOf matches root.<key>.attr or root['key'].attr and returns key.
func attrOf(n nodes.Node, root, attr string) (string, bool) {
	ga, ok := n.(*nodes.GetAttribute)
	if !ok || ga.Attribute != attr {
		return "", false
	}
	switch inner := ga.Node.(type) {
	case *nodes.GetAttribute:
		if isName(inner.Node, root) && inner.Attribute != "" {
			return inner.Attribute, true
		}
	case *nodes.GetItem:
		if s, ok := inner.Arg.(*nodes.String); ok && isName(inner.Node, root) {
			return s.Val, true
		}
	}
	return "", false
}

func isName(n nodes.Node, name string) bool {
	switch n := n.(type) {
	case *nodes.Name:
		return n.Name != nil && n.Name.Val == name
	case *nodes.Variable:
		return len(n.Parts) == 1 && n.Parts[0] != nil && n.Parts[0].S == name
	}
	return false
}
