package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// apiClient calls the running daemon's API, with the address and token
// from daemon.json: CLI commands are API clients.
type apiClient struct {
	info daemonInfo
	http *http.Client
}

func newClient(dir string) (*apiClient, error) {
	info, err := readInfo(dir)
	if err != nil {
		return nil, err
	}
	return &apiClient{info: info, http: &http.Client{Timeout: 5 * time.Minute}}, nil
}

// get fetches path and returns the body of a 200. Any other status is an
// error with the API's message.
func (c *apiClient) get(path string) ([]byte, error) {
	return c.do(http.MethodGet, path, nil)
}

// post sends body as JSON to path and returns the body of a 200.
func (c *apiClient) post(path string, body any) ([]byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return c.do(http.MethodPost, path, b)
}

func (c *apiClient) do(method, path string, body []byte) ([]byte, error) {
	req, err := http.NewRequest(method, strings.TrimRight(c.info.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.info.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("can't reach Minimill at %s (is it running? `minimill start`): %w", c.info.URL, err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(out, &e) == nil && e.Error != "" {
			return nil, fmt.Errorf("%s", e.Error)
		}
		return nil, fmt.Errorf("%s: %s", path, res.Status)
	}
	return out, nil
}
