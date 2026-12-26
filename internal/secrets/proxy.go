package secrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/secrets"
)

// maxProxyBody bounds a request body. The proxy keeps the body in memory
// so it can send it again after a 401.
const maxProxyBody = 10 << 20

// ProxyOptions configure a credential proxy.
type ProxyOptions struct {
	// Resolver, Scope and Ref name the secret the proxy adds to requests.
	Resolver contract.Resolver
	Scope    base.Scope
	Ref      contract.Ref
	// Hosts are the only hosts the proxy forwards to, such as
	// "api.github.com" (or "host:port"). It refuses all others.
	Hosts  []string
	Logger *slog.Logger
	// Transport sends requests upstream. For tests; the default is
	// http.DefaultTransport.
	Transport http.RoundTripper
}

// Proxy is a local HTTP proxy that adds a secret to outgoing requests, so
// the caller never holds it.
//
// The caller sends plain HTTP to URL(host), using Placeholder wherever the
// API wants the secret: in any header, or inside a Basic auth header. The
// proxy replaces the placeholder with the real secret and forwards the
// request over TLS to host, only if host is one it was given.
type Proxy struct {
	// BaseURL is http://127.0.0.1:<port>. A request to
	// BaseURL/<host>/<path> goes to https://<host>/<path>.
	BaseURL string
	// Placeholder stands for the secret. It is random for each proxy.
	Placeholder string

	opts  ProxyOptions
	log   *slog.Logger
	hosts map[string]bool
	srv   *http.Server

	mu     sync.Mutex
	secret base.Secret
}

// StartProxy resolves the secret and starts a proxy on 127.0.0.1. Close
// stops it.
func StartProxy(ctx context.Context, opts ProxyOptions) (*Proxy, error) {
	if opts.Resolver == nil {
		return nil, errors.New("secrets proxy: no resolver")
	}
	if len(opts.Hosts) == 0 {
		return nil, errors.New("secrets proxy: no hosts to forward to")
	}
	if opts.Transport == nil {
		opts.Transport = http.DefaultTransport
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	p := &Proxy{opts: opts, log: log.With("module", "secrets", "ref", opts.Ref), hosts: map[string]bool{}}
	for _, h := range opts.Hosts {
		p.hosts[strings.ToLower(h)] = true
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	p.Placeholder = "mm-secret-" + hex.EncodeToString(b[:])
	secret, err := p.resolve(ctx)
	if err != nil {
		return nil, err
	}
	p.secret = secret

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("secrets proxy: %w", err)
	}
	p.BaseURL = "http://" + ln.Addr().String()
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// Proxies implements contract.Proxies with StartProxy.
type Proxies struct {
	Resolver contract.Resolver
	Logger   *slog.Logger
	// Transport sends requests upstream. For tests; the default is
	// http.DefaultTransport.
	Transport http.RoundTripper
}

var _ contract.Proxies = Proxies{}

// StartProxy starts a proxy for the scope's ref, limited to hosts.
func (ps Proxies) StartProxy(ctx context.Context, scope base.Scope, ref contract.Ref, hosts []string) (contract.Proxy, error) {
	p, err := StartProxy(ctx, ProxyOptions{Resolver: ps.Resolver, Scope: scope, Ref: ref, Hosts: hosts, Logger: ps.Logger, Transport: ps.Transport})
	if err != nil {
		return contract.Proxy{}, err
	}
	return contract.Proxy{BaseURL: p.BaseURL, Placeholder: p.Placeholder, Close: p.Close}, nil
}

// URL returns the base URL the caller uses for host.
func (p *Proxy) URL(host string) string { return p.BaseURL + "/" + host }

// Close stops the proxy.
func (p *Proxy) Close() error { return p.srv.Close() }

func (p *Proxy) resolve(ctx context.Context) (base.Secret, error) {
	s, err := p.opts.Resolver.Resolve(ctx, p.opts.Scope, p.opts.Ref)
	if err != nil {
		return base.Secret{}, err
	}
	if s.IsZero() {
		return base.Secret{}, &contract.Error{Kind: contract.ErrNotFound, Ref: p.opts.Ref, Message: "the stored value is empty"}
	}
	return s, nil
}

// hopHeaders apply to one connection only and aren't forwarded.
var hopHeaders = []string{"Connection", "Keep-Alive", "Proxy-Authorization", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/")
	host = strings.ToLower(host)
	if !p.hosts[host] {
		p.log.Warn("proxy refused a call to an undeclared host", "method", r.Method, "host", host)
		http.Error(w, "host not allowed", http.StatusForbidden)
		return
	}
	path := "/" + rest
	body, err := io.ReadAll(io.LimitReader(r.Body, maxProxyBody+1))
	if err != nil {
		http.Error(w, "can't read the request body", http.StatusBadRequest)
		return
	}
	if len(body) > maxProxyBody {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	target := "https://" + host + path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}

	p.mu.Lock()
	secret := p.secret
	p.mu.Unlock()
	resp, err := p.forward(r, target, body, secret)
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		fresh, rerr := p.resolve(r.Context())
		if rerr != nil {
			p.log.Warn("proxy couldn't resolve the secret again after a 401", "err", rerr)
		} else {
			p.mu.Lock()
			p.secret = fresh
			p.mu.Unlock()
			p.log.Info("proxy call", "method", r.Method, "host", host, "path", path, "status", resp.StatusCode, "retry", true)
			_ = resp.Body.Close()
			resp, err = p.forward(r, target, body, fresh)
		}
	}
	if err == nil && r.Method == http.MethodGet {
		resp, err = p.followExternal(r.Context(), target, resp)
	}
	if err != nil {
		p.log.Warn("proxy call failed", "method", r.Method, "host", host, "path", path, "err", err)
		http.Error(w, "upstream request failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	p.log.Info("proxy call", "method", r.Method, "host", host, "path", path, "status", resp.StatusCode)

	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	for _, h := range hopHeaders {
		w.Header().Del(h)
	}
	if loc := resp.Header.Get("Location"); loc != "" {
		w.Header().Set("Location", p.location(target, loc))
	}
	w.WriteHeader(resp.StatusCode)
	copyFlushing(w, resp.Body)
}

// maxExternalRedirects limits the redirects the proxy follows itself.
const maxExternalRedirects = 5

// followExternal follows a redirect to a host the proxy wasn't given, such
// as GitHub's log downloads, which a caller that can only reach the proxy
// can't follow. It follows only https, only for a GET, and sends a bare
// request: no secret and none of the caller's headers. A redirect to an
// allowed host is left for location to route back through the proxy.
func (p *Proxy) followExternal(ctx context.Context, target string, resp *http.Response) (*http.Response, error) {
	for i := 0; i < maxExternalRedirects; i++ {
		switch resp.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		default:
			return resp, nil
		}
		base, err := url.Parse(target)
		if err != nil {
			return resp, nil
		}
		u, err := base.Parse(resp.Header.Get("Location"))
		if err != nil || u.Scheme != "https" || u.User != nil || p.hosts[strings.ToLower(u.Host)] {
			return resp, nil
		}
		_ = resp.Body.Close()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		next, err := p.opts.Transport.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		resp, target = next, u.String()
	}
	_ = resp.Body.Close()
	return nil, errors.New("too many redirects")
}

// location rewrites a redirect's Location, relative to target, so a
// redirect to an allowed host comes back through the proxy. A redirect
// elsewhere is made absolute and the caller follows it without the proxy.
func (p *Proxy) location(target, loc string) string {
	base, err := url.Parse(target)
	if err != nil {
		return loc
	}
	u, err := base.Parse(loc)
	if err != nil {
		return loc
	}
	if u.Scheme != "https" || u.User != nil || !p.hosts[strings.ToLower(u.Host)] {
		return u.String()
	}
	out := p.URL(strings.ToLower(u.Host)) + u.EscapedPath()
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}

// forward sends one request upstream with the placeholder swapped for
// secret. Redirects aren't followed, so the secret can't follow them to
// another host.
func (p *Proxy) forward(r *http.Request, target string, body []byte, secret base.Secret) (*http.Response, error) {
	out, err := http.NewRequestWithContext(r.Context(), r.Method, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	out.Header = r.Header.Clone()
	for _, h := range hopHeaders {
		out.Header.Del(h)
	}
	for k, vs := range out.Header {
		for i, v := range vs {
			vs[i] = p.swap(v, secret.Reveal())
		}
		out.Header[k] = vs
	}
	return p.opts.Transport.RoundTrip(out)
}

// swap replaces the placeholder in a header value, including inside a
// base64-encoded Basic auth value.
func (p *Proxy) swap(v, secret string) string {
	v = strings.ReplaceAll(v, p.Placeholder, secret)
	scheme, cred, ok := strings.Cut(v, " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return v
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cred))
	if err != nil || !bytes.Contains(raw, []byte(p.Placeholder)) {
		return v
	}
	raw = bytes.ReplaceAll(raw, []byte(p.Placeholder), []byte(secret))
	return scheme + " " + base64.StdEncoding.EncodeToString(raw)
}

// copyFlushing copies the response and flushes after each read, so
// streamed responses (server-sent events) reach the caller as they come.
func copyFlushing(w http.ResponseWriter, body io.Reader) {
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if err != nil {
			return
		}
	}
}
