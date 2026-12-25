package connectorsdk

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

type echo struct{ token string }

func (e *echo) Manifest() Manifest {
	return Manifest{Name: "echo", Version: "1.0.0", Protocol: ProtocolVersion}
}

func (e *echo) Initialize(_ context.Context, _ json.RawMessage, cred *Credential) error {
	if cred != nil {
		e.token = cred.Token
	}
	return nil
}

func (e *echo) UpdateCredential(cred Credential) error { e.token = cred.Token; return nil }

func (e *echo) Check(context.Context) (CheckResult, error) { return CheckResult{Account: "sam"}, nil }

func (e *echo) Read(_ context.Context, name string, input json.RawMessage) (any, error) {
	if name == "slow_down" {
		return nil, &Error{Kind: ErrRateLimited, Message: "later", RetryAfter: 2 * time.Second}
	}
	return input, nil
}

func (e *echo) Act(context.Context, string, json.RawMessage, string) (any, error) {
	return nil, Errorf(ErrNotFound, "no such thing")
}

func TestServe(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- Serve(context.Background(), inR, outW, &echo{}) }()
	out := bufio.NewReader(outR)
	call := func(method, params string) message {
		t.Helper()
		if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+params+"}\n"); err != nil {
			t.Fatal(err)
		}
		line, err := out.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var m message
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	if m := call("describe", "{}"); m.Error != nil || !strings.Contains(string(m.Result), `"name":"echo"`) {
		t.Fatalf("describe: %s %+v", m.Result, m.Error)
	}
	if m := call("read", `{"name":"x","input":{}}`); m.Error == nil || m.Error.Code != CodeInvalidRequest {
		t.Fatalf("read before initialize: %+v", m.Error)
	}
	if m := call("initialize", `{"protocol":99}`); m.Error == nil || m.Error.Code != CodeUnsupported {
		t.Fatalf("initialize with protocol 99: %+v", m.Error)
	}
	if m := call("initialize", `{"protocol":1,"credential":{"kind":"token","token":"t"}}`); m.Error != nil {
		t.Fatalf("initialize: %+v", m.Error)
	}
	if m := call("read", `{"name":"x","input":{"a":1}}`); m.Error != nil || string(m.Result) != `{"a":1}` {
		t.Fatalf("read: %s %+v", m.Result, m.Error)
	}
	if m := call("read", `{"name":"slow_down","input":{}}`); m.Error == nil || m.Error.Code != CodeRateLimited || string(m.Error.Data) != `{"retry_after_seconds":2}` {
		t.Fatalf("rate limited: %+v", m.Error)
	}
	if m := call("act", `{"name":"x","input":{},"idempotency_key":"k"}`); m.Error == nil || m.Error.Code != CodeNotFound {
		t.Fatalf("act: %+v", m.Error)
	}
	if m := call("poll", `{"watches":[]}`); m.Error == nil || m.Error.Code != CodeUnsupported {
		t.Fatalf("poll on a connector that doesn't poll: %+v", m.Error)
	}
	if m := call("nope", `{}`); m.Error == nil || m.Error.Code != CodeMethodNotFound {
		t.Fatalf("unknown method: %+v", m.Error)
	}
	if m := call("shutdown", `{}`); m.Error != nil {
		t.Fatalf("shutdown: %+v", m.Error)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve didn't return after shutdown")
	}
}
