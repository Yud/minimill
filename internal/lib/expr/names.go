package expr

import (
	"reflect"
	"sort"

	"github.com/nikolalohinski/gonja/v2/nodes"
	"github.com/nikolalohinski/gonja/v2/tokens"
)

// Names returns the top-level names a template refers to, sorted: for
// "{{ repo.path }} {% for x in vars.list %}{{ x }}{% endfor %}" they are
// repo, vars and x. Loop variables and functions such as range count as
// names too. validate uses it to allow only repo.* and vars.* in a shell
// command.
func (t *Template) Names() []string {
	seen := map[string]bool{}
	w := walker{seen: seen, visited: map[uintptr]bool{}}
	for _, n := range t.t.Root().Nodes {
		w.walk(reflect.ValueOf(n))
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Names returns the top-level names an expression refers to.
func (e *Expr) Names() []string { return e.t.Names() }

// walker visits every node reachable from a template's nodes, including
// those inside control structures, whose fields gonja doesn't export. It
// reads fields through reflection without calling into them.
type walker struct {
	seen    map[string]bool
	visited map[uintptr]bool
	// visit, when set, is called with every node pointer reached.
	visit func(any)
}

var (
	nameType     = reflect.TypeOf(&nodes.Name{})
	variableType = reflect.TypeOf(&nodes.Variable{})
	tokenType    = reflect.TypeOf(&tokens.Token{})
	templateType = reflect.TypeOf(&nodes.Template{})
)

func (w walker) walk(v reflect.Value) {
	switch v.Kind() {
	case reflect.Interface:
		if !v.IsNil() {
			w.walk(v.Elem())
		}
	case reflect.Pointer:
		if v.IsNil() || v.Type() == tokenType || v.Type() == templateType {
			return
		}
		if w.visited[v.Pointer()] {
			return
		}
		w.visited[v.Pointer()] = true
		if w.visit != nil && v.CanInterface() {
			w.visit(v.Interface())
		}
		switch v.Type() {
		case nameType:
			if tok := v.Elem().FieldByName("Name"); !tok.IsNil() {
				w.seen[tok.Elem().FieldByName("Val").String()] = true
			}
			return
		case variableType:
			if parts := v.Elem().FieldByName("Parts"); parts.Len() > 0 {
				if first := parts.Index(0); !first.IsNil() {
					w.seen[first.Elem().FieldByName("S").String()] = true
				}
			}
		}
		w.walk(v.Elem())
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			w.walk(v.Field(i))
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			w.walk(v.Index(i))
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			w.walk(iter.Value())
		}
	}
}
