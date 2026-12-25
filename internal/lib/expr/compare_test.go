package expr

import (
	"reflect"
	"testing"
)

func TestComparisons(t *testing.T) {
	cases := []struct {
		src  string
		want []Comparison
	}{
		{"steps.follow.outcome == 'merged'", []Comparison{{Key: "follow", Values: []string{"merged"}}}},
		{"'merged' != steps.follow.outcome", []Comparison{{Key: "follow", Values: []string{"merged"}}}},
		{"steps['fix-it'].outcome == 'done'", []Comparison{{Key: "fix-it", Values: []string{"done"}}}},
		{"steps.follow.outcome in ['a', 'b']", []Comparison{{Key: "follow", Values: []string{"a", "b"}, Membership: true}}},
		{"steps.follow.outcome not in ('a',)", []Comparison{{Key: "follow", Values: []string{"a"}, Membership: true}}},
		{"steps.a.outcome == 'x' and (steps.b.outcome == 'y' or inputs.z)", []Comparison{{Key: "a", Values: []string{"x"}}, {Key: "b", Values: []string{"y"}}}},
		{"steps.follow.output.outcome == 'x'", nil},
		{"steps.follow.outcome == inputs.x", nil},
		{"steps.follow.outcome in [inputs.x]", nil},
	}
	for _, c := range cases {
		e, err := ParseExpr(c.src)
		if err != nil {
			t.Fatalf("%s: %v", c.src, err)
		}
		got := e.Comparisons("steps", "outcome")
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.src, got, c.want)
		}
	}
	tpl, err := Parse("{% if steps.x.outcome == 'done' %}ok{% endif %} {{ steps.y.outcome == 'z' }}")
	if err != nil {
		t.Fatal(err)
	}
	if got := tpl.Comparisons("steps", "outcome"); len(got) != 2 {
		t.Errorf("template: got %+v", got)
	}
}
