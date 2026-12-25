package base_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/Yud/minimill/internal/contracts/base"
)

func TestSecretNeverPrints(t *testing.T) {
	s := base.NewSecret("ghp_supersecret")
	holder := struct{ Token base.Secret }{s}

	var logs bytes.Buffer
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("resolved", "token", s, "holder", holder)
	j, _ := json.Marshal(holder)

	outputs := []string{
		fmt.Sprint(s), fmt.Sprintf("%v %s %q %x %d %#v %+v", s, s, s, s, s, s, s),
		fmt.Sprintf("%v %+v %#v", holder, holder, holder),
		string(j), logs.String(),
	}
	for _, out := range outputs {
		if strings.Contains(out, "supersecret") {
			t.Fatalf("secret leaked: %s", out)
		}
	}
	if s.Reveal() != "ghp_supersecret" {
		t.Fatal("Reveal must return the value")
	}
}

func TestScopeContains(t *testing.T) {
	for _, c := range []struct {
		outer, inner base.Scope
		want         bool
	}{
		{"/w/acme", "/w/acme", true},
		{"/w/acme", "/w/acme/api", true},
		{"/w/acme", "/w/acme-two", false},
		{"/w/acme/api", "/w/acme", false},
		{base.Everywhere, "/anything", true},
	} {
		if got := c.outer.Contains(c.inner); got != c.want {
			t.Errorf("%s.Contains(%s) = %v, want %v", c.outer, c.inner, got, c.want)
		}
	}
}
