package secrets_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/secrets"
	"github.com/Yud/minimill/internal/secrets"
)

// seqResolver hands out its values in turn, repeating the last one.
type seqResolver struct {
	mu     sync.Mutex
	values []string
	calls  int
}

func (s *seqResolver) Check(context.Context, base.Scope, contract.Ref) error { return nil }

func (s *seqResolver) Resolve(context.Context, base.Scope, contract.Ref) (base.Secret, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.values[min(s.calls, len(s.values)-1)]
	s.calls++
	return base.NewSecret(v), nil
}

type proxyFixture struct {
	p    *secrets.Proxy
	host string
	logs *bytes.Buffer
	res  *seqResolver
}

func startProxy(t *testing.T, upstream http.HandlerFunc, values ...string) proxyFixture {
	t.Helper()
	srv := httptest.NewTLSServer(upstream)
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "https://")
	logs := &bytes.Buffer{}
	res := &seqResolver{values: values}
	p, err := secrets.StartProxy(context.Background(), secrets.ProxyOptions{
		Resolver:  res,
		Scope:     base.Scope("/repos/acme"),
		Ref:       "env://ACME_TOKEN",
		Hosts:     []string{host},
		Logger:    slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Transport: srv.Client().Transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return proxyFixture{p: p, host: host, logs: logs, res: res}
}

func send(t *testing.T, req *http.Request) (int, string) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestProxySwapsHeader(t *testing.T) {
	var got http.Header
	var gotPath, gotBody string
	f := startProxy(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		gotPath = r.URL.RequestURI()
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = io.WriteString(w, "ok")
	}, "real-token-1")
	if !strings.HasPrefix(f.p.Placeholder, "mm-secret-") || !strings.HasPrefix(f.p.BaseURL, "http://127.0.0.1:") {
		t.Fatalf("placeholder %q, base URL %q", f.p.Placeholder, f.p.BaseURL)
	}
	req, _ := http.NewRequest("POST", f.p.URL(f.host)+"/repos/acme/issues?state=open", strings.NewReader(`{"a":1}`))
	req.Header.Set("Authorization", "Bearer "+f.p.Placeholder)
	req.Header.Set("X-Api-Key", f.p.Placeholder)
	status, body := send(t, req)
	if status != 200 || body != "ok" {
		t.Fatalf("status %d body %q", status, body)
	}
	if got.Get("Authorization") != "Bearer real-token-1" || got.Get("X-Api-Key") != "real-token-1" {
		t.Fatalf("upstream headers: %v", got)
	}
	if gotPath != "/repos/acme/issues?state=open" || gotBody != `{"a":1}` {
		t.Fatalf("upstream got %q %q", gotPath, gotBody)
	}
}

func TestProxySwapsInsideBasicAuth(t *testing.T) {
	var user, pass string
	f := startProxy(t, func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ = r.BasicAuth()
	}, "real-token-1")
	req, _ := http.NewRequest("GET", f.p.URL(f.host)+"/rest/api/3/myself", nil)
	req.SetBasicAuth("you@example.com", f.p.Placeholder)
	if status, _ := send(t, req); status != 200 {
		t.Fatalf("status %d", status)
	}
	if user != "you@example.com" || pass != "real-token-1" {
		t.Fatalf("upstream basic auth %q:%q", user, pass)
	}
}

func TestProxyRefusesUnknownHost(t *testing.T) {
	called := false
	f := startProxy(t, func(w http.ResponseWriter, r *http.Request) { called = true }, "real-token-1")
	req, _ := http.NewRequest("GET", f.p.URL("evil.example.com")+"/steal", nil)
	req.Header.Set("Authorization", "Bearer "+f.p.Placeholder)
	if status, _ := send(t, req); status != http.StatusForbidden {
		t.Fatalf("status %d, want 403", status)
	}
	req, _ = http.NewRequest("GET", f.p.BaseURL+"/", nil)
	if status, _ := send(t, req); status != http.StatusForbidden {
		t.Fatalf("status %d, want 403", status)
	}
	if called {
		t.Fatal("upstream was called")
	}
}

func TestProxyRewritesRedirects(t *testing.T) {
	var host string
	f := startProxy(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/relative":
			w.Header().Set("Location", "/logs/1.txt?sig=a")
		case "/same":
			w.Header().Set("Location", "https://"+host+"/logs/2.txt")
		default:
			w.Header().Set("Location", "https://blob.example.com/logs/3.txt")
		}
		w.WriteHeader(http.StatusFound)
	}, "real-token-1")
	host = f.host
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for path, want := range map[string]string{
		"/relative": f.p.URL(f.host) + "/logs/1.txt?sig=a",
		"/same":     f.p.URL(f.host) + "/logs/2.txt",
		"/other":    "https://blob.example.com/logs/3.txt",
	} {
		resp, err := noFollow.Get(f.p.URL(f.host) + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if got := resp.Header.Get("Location"); got != want {
			t.Errorf("%s: Location %q, want %q", path, got, want)
		}
	}
}

func TestProxyRetriesOnceAfter401(t *testing.T) {
	var auths []string
	var bodies []string
	f := startProxy(t, func(w http.ResponseWriter, r *http.Request) {
		auths = append(auths, r.Header.Get("Authorization"))
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		if r.Header.Get("Authorization") != "Bearer fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}, "stale", "fresh")
	req, _ := http.NewRequest("POST", f.p.URL(f.host)+"/x", strings.NewReader("payload"))
	req.Header.Set("Authorization", "Bearer "+f.p.Placeholder)
	status, body := send(t, req)
	if status != 200 || body != "ok" {
		t.Fatalf("status %d body %q", status, body)
	}
	if strings.Join(auths, ",") != "Bearer stale,Bearer fresh" || strings.Join(bodies, ",") != "payload,payload" {
		t.Fatalf("upstream saw %v %v", auths, bodies)
	}

	// Still 401 after the retry: the caller gets the 401, with one retry only.
	f2 := startProxy(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}, "bad")
	req, _ = http.NewRequest("GET", f2.p.URL(f2.host)+"/x", nil)
	if status, _ := send(t, req); status != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", status)
	}
	if f2.res.calls != 2 {
		t.Fatalf("resolved %d times, want 2", f2.res.calls)
	}
}

func TestProxyLogsNoSecret(t *testing.T) {
	f := startProxy(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("u:fresh-secret")) {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}, "stale-secret", "fresh-secret")
	req, _ := http.NewRequest("GET", f.p.URL(f.host)+"/user", nil)
	req.SetBasicAuth("u", f.p.Placeholder)
	if status, _ := send(t, req); status != 200 {
		t.Fatalf("status %d", status)
	}
	logs := f.logs.String()
	for _, want := range []string{"method=GET", "host=" + f.host, "path=/user", "status=200"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs miss %q:\n%s", want, logs)
		}
	}
	for _, s := range []string{"stale-secret", "fresh-secret", base64.StdEncoding.EncodeToString([]byte("u:fresh-secret"))} {
		if strings.Contains(logs, s) {
			t.Fatalf("logs contain a secret:\n%s", logs)
		}
	}
}

func TestProxyPlaceholdersAreRandom(t *testing.T) {
	a := startProxy(t, func(http.ResponseWriter, *http.Request) {}, "x")
	b := startProxy(t, func(http.ResponseWriter, *http.Request) {}, "x")
	if a.p.Placeholder == b.p.Placeholder {
		t.Fatal("two proxies share a placeholder")
	}
}
