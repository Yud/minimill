package expr

import (
	"reflect"
	"testing"
)

func TestPaths(t *testing.T) {
	cases := []struct {
		src  string
		want [][]string
	}{
		{"event.payload.conclusion == 'failure'", [][]string{{"payload", "conclusion"}}},
		{"event['payload']['state'] == 'x'", [][]string{{"payload", "state"}}},
		{"'bug' in event.payload.labels and event.type == 'x'", [][]string{{"payload", "labels"}, {"type"}}},
		{"event.payload.failed_checks[0] == 'lint'", [][]string{{"payload", "failed_checks"}}},
		{"event.payload.title.lower() == 'x'", [][]string{{"payload", "title", "lower"}}},
		{"event.payload.a == event.payload.a", [][]string{{"payload", "a"}}},
		{"inputs.x == 'y'", nil},
		{"event == 1", nil},
	}
	for _, c := range cases {
		e, err := ParseExpr(c.src)
		if err != nil {
			t.Fatalf("%s: %v", c.src, err)
		}
		if got := e.Paths("event"); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.src, got, c.want)
		}
	}
	tpl, err := Parse("{% if event.payload.x %}{{ event.payload.y.z }}{% endif %}")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := tpl.Paths("event"), [][]string{{"payload", "x"}, {"payload", "y", "z"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("template: got %q, want %q", got, want)
	}
}
