package usage

import (
	"encoding/json"
	"testing"
)

func TestAdd(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		{``, `{"totalTokens":5}`, `{"totalTokens":5}`},
		{`{"totalTokens":5}`, ``, `{"totalTokens":5}`},
		{`null`, `{"x":1}`, `{"x":1}`},
		{`{"inputTokens":10,"outputTokens":2,"model":"a"}`, `{"inputTokens":5,"cachedReadTokens":3,"model":"b"}`,
			`{"cachedReadTokens":3,"inputTokens":15,"model":"b","outputTokens":2}`},
		{`"odd"`, `{"x":1}`, `{"x":1}`},
	} {
		if got := string(Add(json.RawMessage(c.a), json.RawMessage(c.b))); got != c.want {
			t.Errorf("Add(%s, %s) = %s, want %s", c.a, c.b, got, c.want)
		}
	}
}
