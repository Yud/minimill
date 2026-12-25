package sandbox_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/Yud/minimill/internal/sandbox"
)

// logBuffer is a slog handler's output, safe to read while the proxy logs.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func startForwarder(t *testing.T) (*sandbox.Forwarder, *logBuffer) {
	t.Helper()
	logs := &logBuffer{}
	f, err := sandbox.StartForwarder(slog.New(slog.NewTextHandler(logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f, logs
}

// clientVia is an HTTP client that sends everything through the proxy,
// even to 127.0.0.1, which Go would otherwise reach directly.
func clientVia(t *testing.T, f *sandbox.Forwarder, tr *http.Transport) *http.Client {
	t.Helper()
	u, err := url.Parse(f.URL)
	if err != nil {
		t.Fatal(err)
	}
	tr.Proxy = http.ProxyURL(u)
	return &http.Client{Transport: tr}
}

func TestForwarderTunnelsHTTPS(t *testing.T) {
	t.Parallel()
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello "+r.URL.Path)
	}))
	defer up.Close()
	f, logs := startForwarder(t)

	// The upstream's own certificate is checked end to end: the proxy
	// only passes bytes on.
	tr := up.Client().Transport.(*http.Transport).Clone()
	resp, err := clientVia(t, f, tr).Get(up.URL + "/x")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "hello /x" {
		t.Errorf("body = %q", body)
	}
	if l := logs.String(); !strings.Contains(l, "forwarding proxy connection") || !strings.Contains(l, "host=127.0.0.1") || !strings.Contains(l, "method=CONNECT") {
		t.Errorf("connection not logged by host:\n%s", l)
	}
}

func TestForwarderForwardsHTTP(t *testing.T) {
	t.Parallel()
	var gotHeader string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("Proxy-Authorization")
		_, _ = io.WriteString(w, "plain "+r.URL.RequestURI())
	}))
	defer up.Close()
	f, logs := startForwarder(t)

	req, _ := http.NewRequest(http.MethodGet, up.URL+"/a?b=1", nil)
	req.Header.Set("Proxy-Authorization", "Basic x")
	resp, err := clientVia(t, f, &http.Transport{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "plain /a?b=1" {
		t.Errorf("body = %q", body)
	}
	if gotHeader != "" {
		t.Errorf("the proxy passed its own header on: %q", gotHeader)
	}
	if l := logs.String(); !strings.Contains(l, "host=127.0.0.1") || !strings.Contains(l, "method=GET") {
		t.Errorf("request not logged by host:\n%s", l)
	}
}

func TestForwarderRefusesOriginRequests(t *testing.T) {
	t.Parallel()
	f, _ := startForwarder(t)
	resp, err := http.Get(f.URL + "/api.github.com/user")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
}

func TestForwarderUnreachableHost(t *testing.T) {
	t.Parallel()
	dead := httptest.NewServer(http.NotFoundHandler())
	addr := dead.Listener.Addr().String()
	dead.Close()
	f, _ := startForwarder(t)
	_, err := clientVia(t, f, &http.Transport{}).Get("https://" + addr + "/")
	if err == nil {
		t.Fatal("a tunnel to a closed port succeeded")
	}
}
