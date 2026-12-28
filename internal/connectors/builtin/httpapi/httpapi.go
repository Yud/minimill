// Package httpapi is a small JSON-over-HTTP client for built-in connectors.
// It maps HTTP failures to connector error kinds.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/Yud/minimill/connectorsdk"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Client sends JSON requests to one API.
type Client struct {
	BaseURL string
	HTTP    *http.Client
	// Authorize sets the request's credentials.
	Authorize func(*http.Request)
	// Headers are added to every request.
	Headers map[string]string
	// Service names the API in error messages, e.g. "GitHub".
	Service string
}

// Do sends a request with an optional JSON body and decodes a JSON response
// into out (which may be nil). Non-2xx responses become *connectorsdk.Error.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	data, err := c.send(ctx, method, path, body)
	if err != nil || out == nil || len(data) == 0 {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return connectorsdk.Errorf(connectorsdk.ErrUnavailable, "%s: decoding response: %v", c.Service, err)
	}
	return nil
}

// Text sends a GET and returns the response body as it is, such as a log.
// Redirects are followed.
func (c *Client) Text(ctx context.Context, path string) ([]byte, error) {
	return c.send(ctx, http.MethodGet, path, nil)
}

func (c *Client) send(ctx context.Context, method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, rd)
	if err != nil {
		return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%v", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	if c.Authorize != nil {
		c.Authorize(req)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, connectorsdk.Errorf(connectorsdk.ErrUnavailable, "%s: %v", c.Service, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, connectorsdk.Errorf(connectorsdk.ErrUnavailable, "%s: reading response: %v", c.Service, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, c.statusError(resp, data)
	}
	return data, nil
}

func (c *Client) statusError(resp *http.Response, body []byte) error {
	msg := fmt.Sprintf("%s returned %d: %s", c.Service, resp.StatusCode, summarize(body))
	retryAfter := retryAfter(resp)
	switch {
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusForbidden && (retryAfter > 0 || resp.Header.Get("X-RateLimit-Remaining") == "0"):
		return &connectorsdk.Error{Kind: connectorsdk.ErrRateLimited, Message: msg, RetryAfter: retryAfter}
	case resp.StatusCode == http.StatusUnauthorized:
		return &connectorsdk.Error{Kind: connectorsdk.ErrUnauthorized, Message: msg}
	case resp.StatusCode == http.StatusNotFound:
		return &connectorsdk.Error{Kind: connectorsdk.ErrNotFound, Message: msg}
	case resp.StatusCode == http.StatusForbidden:
		// Forbidden without rate-limit signs: the credential works but
		// lacks access. Re-resolving it won't help, so it isn't
		// "unauthorized".
		return &connectorsdk.Error{Kind: connectorsdk.ErrInvalidInput, HTTPStatus: resp.StatusCode, Message: msg + " (the credential may lack access)"}
	case resp.StatusCode >= 500:
		return &connectorsdk.Error{Kind: connectorsdk.ErrUnavailable, Message: msg, RetryAfter: retryAfter}
	default:
		return &connectorsdk.Error{Kind: connectorsdk.ErrInvalidInput, HTTPStatus: resp.StatusCode, Message: msg}
	}
}

func retryAfter(resp *http.Response) time.Duration {
	if v := resp.Header.Get("Retry-After"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil {
			return time.Duration(secs) * time.Second
		}
		if t, err := http.ParseTime(v); err == nil {
			return max(time.Until(t), 0)
		}
	}
	if v := resp.Header.Get("X-RateLimit-Reset"); v != "" && resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if epoch, err := strconv.ParseInt(v, 10, 64); err == nil {
			return max(time.Until(time.Unix(epoch, 0)), 0)
		}
	}
	return 0
}

// summarize extracts a readable message from an error body.
func summarize(body []byte) string {
	var v struct {
		Message       string          `json:"message"`
		ErrorMessages []string        `json:"errorMessages"`
		Errors        json.RawMessage `json:"errors"`
	}
	if json.Unmarshal(body, &v) == nil {
		parts := []string{}
		if v.Message != "" {
			parts = append(parts, v.Message)
		}
		parts = append(parts, v.ErrorMessages...)
		if len(v.Errors) > 0 && string(v.Errors) != "{}" && string(v.Errors) != "null" && string(v.Errors) != "[]" {
			parts = append(parts, string(v.Errors))
		}
		if len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	if s == "" {
		return "(no body)"
	}
	return s
}
