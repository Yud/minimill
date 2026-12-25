package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"sync"
	"time"
)

// dialTimeout bounds how long the forwarding proxy waits to connect to a
// host.
const dialTimeout = 30 * time.Second

// Forwarder is the forwarding proxy that sandboxed processes reach other
// hosts through, since Seatbelt lets them connect only to localhost and
// can't filter by hostname. It takes HTTP CONNECT, for HTTPS and any
// other TCP, and plain HTTP requests in absolute form. It holds no
// secrets and doesn't decrypt TLS: it only passes bytes on. It logs every
// connection by host.
type Forwarder struct {
	// URL is http://127.0.0.1:<port>, the value of HTTPS_PROXY and
	// HTTP_PROXY.
	URL string

	log   *slog.Logger
	srv   *http.Server
	http  *httputil.ReverseProxy
	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

// StartForwarder starts a forwarding proxy on 127.0.0.1. Close stops it.
func StartForwarder(logger *slog.Logger) (*Forwarder, error) {
	if logger == nil {
		logger = slog.Default()
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("sandbox: forwarding proxy: %w", err)
	}
	f := &Forwarder{
		URL:   "http://" + ln.Addr().String(),
		log:   logger.With("module", "sandbox"),
		conns: map[net.Conn]struct{}{},
		http: &httputil.ReverseProxy{
			// The request is already in absolute form; send it as it is.
			Rewrite:   func(*httputil.ProxyRequest) {},
			Transport: &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: dialTimeout}).DialContext},
		},
	}
	f.srv = &http.Server{Handler: f, ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = f.srv.Serve(ln) }()
	return f, nil
}

// Close stops the proxy and ends its open tunnels.
func (f *Forwarder) Close() error {
	err := f.srv.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	for c := range f.conns {
		_ = c.Close()
	}
	return err
}

// ServeHTTP implements http.Handler.
func (f *Forwarder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	addr := r.Host
	if r.Method != http.MethodConnect {
		if !r.URL.IsAbs() || r.URL.Scheme != "http" {
			http.Error(w, "minimill: this is a forwarding proxy; send CONNECT or an absolute http:// URL", http.StatusBadRequest)
			return
		}
		addr = r.URL.Host
	}
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	if err := allowHost(host); err != nil {
		f.log.Warn("forwarding proxy refused a connection", "host", host, "method", r.Method, "err", err)
		http.Error(w, "minimill: "+err.Error(), http.StatusForbidden)
		return
	}
	f.log.Info("forwarding proxy connection", "host", host, "method", r.Method)
	if r.Method == http.MethodConnect {
		f.tunnel(w, r)
		return
	}
	f.http.ServeHTTP(w, r)
}

// allowHost decides whether the forwarding proxy connects to host. Every
// host is allowed for now. Network restrictions, an allowlist of domains
// in project settings, are to check here.
func allowHost(host string) error {
	if host == "" {
		return errors.New("no host")
	}
	return nil
}

// tunnel connects to the CONNECT request's host and passes bytes both
// ways until either side closes.
func (f *Forwarder) tunnel(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dialTimeout)
	defer cancel()
	up, err := (&net.Dialer{}).DialContext(ctx, "tcp", r.Host)
	if err != nil {
		f.log.Warn("forwarding proxy couldn't connect", "host", r.Host, "err", err)
		http.Error(w, "minimill: "+err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = up.Close()
		http.Error(w, "minimill: can't tunnel over this connection", http.StatusInternalServerError)
		return
	}
	down, buf, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	f.track(up, true)
	f.track(down, true)
	defer func() {
		f.track(up, false)
		f.track(down, false)
		_ = up.Close()
		_ = down.Close()
	}()
	if _, err := down.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { copyHalf(up, buf.Reader); done <- struct{}{} }()
	go func() { copyHalf(down, up); done <- struct{}{} }()
	<-done
	<-done
}

// copyHalf copies src to dst, then closes dst for writing so the other
// side sees the end.
func copyHalf(dst net.Conn, src io.Reader) {
	_, _ = io.Copy(dst, src)
	if c, ok := dst.(interface{ CloseWrite() error }); ok {
		_ = c.CloseWrite()
	} else {
		_ = dst.Close()
	}
}

func (f *Forwarder) track(c net.Conn, open bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if open {
		f.conns[c] = struct{}{}
	} else {
		delete(f.conns, c)
	}
}
