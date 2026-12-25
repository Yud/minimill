package expr_test

import (
	"testing"

	"github.com/Yud/minimill/internal/lib/expr"
)

func TestSlug(t *testing.T) {
	data := map[string]any{"summary": "Make the internal/core tests faster"}
	for _, c := range []struct{ src, want string }{
		{"{{ summary | slug(15) }}", "make-the"},
		{"{{ summary | slug(30) }}", "make-the-internal-core-tests"},
		{"{{ summary | slug }}", "make-the-internal-core-tests-faster"},
		{"{{ summary | slug(length=8) }}", "make-the"},
		{`{{ "Ünïcode -- Fix!" | slug }}`, "n-code-fix"},
		{`{{ "?!. / --" | slug }}`, ""},
		{`{{ "Supercalifragilistic" | slug(5) }}`, "super"},
		{`{{ none | slug }}`, ""},
	} {
		got, err := render(t, c.src, data)
		if err != nil || got != c.want {
			t.Errorf("%s = %q, %v; want %q", c.src, got, err, c.want)
		}
	}
	if got := expr.Slug("abcdefghij-klmnop", 10); got != "abcdefghij" {
		t.Errorf("cut at a dash right after n: %q", got)
	}
}

func TestCheckBranchName(t *testing.T) {
	for _, ok := range []string{"minimill/MIN-42", "minimill/MIN-42/make-the-internal-core-tests", "a"} {
		if err := expr.CheckBranchName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "minimill/", "-x", "a..b", "a b", "a/.b", "a.lock", "a//b", "a@{b", "@", "a.", "a~1", "x:y"} {
		if err := expr.CheckBranchName(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}
