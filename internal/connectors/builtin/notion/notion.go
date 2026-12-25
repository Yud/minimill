// Package notion is the built-in Notion connector. It implements the
// knowledge interface: search pages by title, read a page as Markdown,
// and create and update pages.
package notion

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/httpapi"
)

// Version of this connector.
const Version = "0.1.0"

// DefaultBaseURL is Notion's API.
const DefaultBaseURL = "https://api.notion.com"

const (
	apiVersion = "2026-03-11"
	// pageChars is the most Markdown one page.get returns.
	pageChars = 40000
	// unknownFetches is the most extra requests one page.get makes for
	// the blocks Notion left out of a large page.
	unknownFetches = 20
	// maxRetries is how often a rate-limited request is sent again.
	maxRetries = 3
	// maxWait is the longest the connector waits on one Retry-After.
	maxWait = 30 * time.Second
)

// Config is the connector's settings in a folder config. All optional.
type Config struct {
	// BaseURL is Notion's API. Default: https://api.notion.com.
	BaseURL string `json:"base_url,omitempty"`
}

// Connector implements connectorsdk.Connector.
type Connector struct {
	HTTP *http.Client
	// Sleep waits between retries; nil waits on a timer. For tests.
	Sleep func(context.Context, time.Duration) error

	mu    sync.RWMutex
	api   *httpapi.Client
	cred  connectorsdk.Credential
	proxy string
}

var (
	_ connectorsdk.Connector = (*Connector)(nil)
	_ connectorsdk.Proxied   = (*Connector)(nil)
)

// New returns a Notion connector.
func New() *Connector { return &Connector{} }

const searchInput = `{
  "type": "object",
  "required": ["query"],
  "properties": {
    "query": {"type": "string", "minLength": 1},
    "limit": {"type": "integer", "minimum": 1}
  }
}`

const searchOutput = `{
  "type": "object",
  "required": ["pages"],
  "properties": {
    "pages": {
      "type": "array",
      "description": "untrusted",
      "items": {
        "type": "object",
        "required": ["id", "title", "url", "edited"],
        "properties": {
          "id":     {"type": "string"},
          "title":  {"type": "string"},
          "url":    {"type": "string"},
          "edited": {"type": "string"}
        }
      }
    }
  }
}`

const pageInput = `{
  "type": "object",
  "required": ["id"],
  "properties": {
    "id":     {"type": "string", "minLength": 1, "description": "a page's id, or its URL"},
    "offset": {"type": "integer", "minimum": 0}
  }
}`

const pageOutput = `{
  "type": "object",
  "required": ["id", "title", "url", "markdown", "edited", "truncated"],
  "properties": {
    "id":          {"type": "string"},
    "title":       {"type": "string", "description": "untrusted"},
    "url":         {"type": "string"},
    "markdown":    {"type": "string", "description": "untrusted"},
    "edited":      {"type": "string"},
    "truncated":   {"type": "boolean"},
    "next_offset": {"type": "integer"}
  }
}`

const createInput = `{
  "type": "object",
  "required": ["parent", "title", "markdown"],
  "properties": {
    "parent":   {"type": "string", "minLength": 1, "description": "the id or URL of the page to create it under"},
    "title":    {"type": "string", "minLength": 1},
    "markdown": {"type": "string"}
  }
}`

const createOutput = `{
  "type": "object",
  "required": ["id", "url"],
  "properties": {
    "id":  {"type": "string"},
    "url": {"type": "string"}
  }
}`

const updateInput = `{
  "type": "object",
  "required": ["id", "markdown", "edited"],
  "properties": {
    "id":       {"type": "string", "minLength": 1, "description": "a page's id, or its URL"},
    "markdown": {"type": "string", "description": "replaces the page's Markdown"},
    "edited":   {"type": "string", "minLength": 1, "description": "the edited time page.get returned"}
  }
}`

const updateOutput = `{
  "type": "object",
  "required": ["id", "url", "edited"],
  "properties": {
    "id":     {"type": "string"},
    "url":    {"type": "string"},
    "edited": {"type": "string"}
  }
}`

// Manifest describes the connector.
func (c *Connector) Manifest() connectorsdk.Manifest {
	return connectorsdk.Manifest{
		Name:     "notion",
		Version:  Version,
		Protocol: connectorsdk.ProtocolVersion,
		Implements: map[string]connectorsdk.Implementation{
			connectorsdk.Knowledge: {
				Version: 1,
				Actions: map[string]string{"page.create": "page.create", "page.update": "page.update"},
				Reads:   map[string]string{"search": "page.search", "page.get": "page.get"},
			},
		},
		Display: connectorsdk.Display{
			Label: "Notion",
			Credential: connectorsdk.CredentialHelp{
				Help:     "The token of an internal Notion connection. Read content is enough to read; add Insert content and Update content to let agents create and update pages.",
				TokenURL: "https://www.notion.so/profile/integrations",
				Steps: []string{
					"Open https://www.notion.so/profile/integrations and create a new connection of type Internal, in your workspace.",
					"Under Capabilities, choose one. Read-only: leave only Read content on and turn off Insert content and Update content. Agents can then search and read; a write fails and names the missing permission. Read and write: also turn on Insert content (to create pages) and Update content (to update them). Either way, turn off the user information.",
					"Copy the Internal Connection Secret. Paste it into Token above.",
					"Share only the pages agents may read: open each page, click ... then Connections, and add the connection. Its sub-pages come with it.",
				},
				EnvName: "NOTION_TOKEN",
				RefHint: "op://vault/notion/token",
			},
		},
		Match: connectorsdk.Match{URLs: []string{"https://www.notion.so/"}},
		Actions: map[string]connectorsdk.Operation{
			"page.create": {
				Description: "Create a page under a parent page, from a title and Markdown. Needs a connection that can insert content, and the parent shared with it.",
				InputSchema: json.RawMessage(createInput), OutputSchema: json.RawMessage(createOutput),
				Outward: true, Agent: true,
			},
			"page.update": {
				Description: "Replace a page's Markdown. Pass the edited time page.get returned: if the page was edited since, the update fails and changes nothing. Needs a connection that can update content.",
				InputSchema: json.RawMessage(updateInput), OutputSchema: json.RawMessage(updateOutput),
				Outward: true, Agent: true,
			},
		},
		Reads: map[string]connectorsdk.Operation{
			"page.search": {
				Description: "Search the pages shared with Notion. It matches page titles only, never the text inside a page, so use short queries of one or two words and try several. Returns each page's id, title, link and last edit.",
				InputSchema: json.RawMessage(searchInput), OutputSchema: json.RawMessage(searchOutput),
				Agent: true,
			},
			"page.get": {
				Description: "Read a page as Markdown. A long page is cut: truncated says so, and next_offset starts the next part.",
				InputSchema: json.RawMessage(pageInput), OutputSchema: json.RawMessage(pageOutput),
				Agent: true,
			},
		},
		Auth:     []connectorsdk.CredentialKind{connectorsdk.CredentialToken},
		AuthMode: "proxy",
		Hosts:    []string{"api.notion.com"},
	}
}

// Initialize configures the API client.
func (c *Connector) Initialize(_ context.Context, raw json.RawMessage, cred *connectorsdk.Credential) error {
	var cfg Config
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "notion config: %v", err)
		}
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if u, err := url.Parse(cfg.BaseURL); err != nil || u.Scheme == "" || u.Host == "" {
		return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "notion config: base_url must be a URL such as %s", DefaultBaseURL)
	}
	if cred == nil || cred.Token == "" {
		return connectorsdk.Errorf(connectorsdk.ErrUnauthorized, "notion needs a credential: an internal connection's token")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	base := cfg.BaseURL
	if c.proxy != "" {
		var err error
		if base, err = connectorsdk.ProxyURL(c.proxy, cfg.BaseURL); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "notion base_url: %v", err)
		}
	}
	c.cred = *cred
	c.api = &httpapi.Client{
		BaseURL: strings.TrimRight(base, "/") + "/v1",
		HTTP:    c.HTTP,
		Service: "Notion",
		Headers: map[string]string{"User-Agent": "minimill", "Notion-Version": apiVersion},
		Authorize: func(r *http.Request) {
			c.mu.RLock()
			defer c.mu.RUnlock()
			r.Header.Set("Authorization", "Bearer "+c.cred.Token)
		},
	}
	return nil
}

// UseProxy sends the API calls through the core's proxy.
func (c *Connector) UseProxy(baseURL string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.proxy = baseURL
	return nil
}

// UpdateCredential replaces the credential.
func (c *Connector) UpdateCredential(cred connectorsdk.Credential) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cred = cred
	return nil
}

func (c *Connector) client() *httpapi.Client {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.api
}

func (c *Connector) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// do sends a request, waiting and sending it again when Notion limits
// requests.
func (c *Connector) do(ctx context.Context, method, path string, body, out any) error {
	for attempt := 0; ; attempt++ {
		err := c.client().Do(ctx, method, path, body, out)
		cerr, ok := err.(*connectorsdk.Error)
		if err == nil || !ok || cerr.Kind != connectorsdk.ErrRateLimited || attempt >= maxRetries {
			return err
		}
		wait := min(cerr.RetryAfter, maxWait)
		if wait <= 0 {
			wait = time.Second
		}
		if err := c.sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// Check verifies the token by fetching the connection's bot user.
func (c *Connector) Check(ctx context.Context) (connectorsdk.CheckResult, error) {
	var out struct {
		Name string `json:"name"`
		Bot  struct {
			WorkspaceName string `json:"workspace_name"`
		} `json:"bot"`
	}
	err := c.do(ctx, http.MethodGet, "/users/me", nil, &out)
	account := out.Name
	if out.Bot.WorkspaceName != "" {
		account += " (" + out.Bot.WorkspaceName + ")"
	}
	return connectorsdk.CheckResult{Account: account}, err
}

// Act serves actions.
func (c *Connector) Act(ctx context.Context, name string, input json.RawMessage, _ string) (any, error) {
	switch name {
	case "page.create":
		var in struct {
			Parent   string `json:"parent"`
			Title    string `json:"title"`
			Markdown string `json:"markdown"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "page.create: %v", err)
		}
		parent, ok := ParseID(in.Parent)
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "page.create: %q is not a Notion page id or URL", in.Parent)
		}
		if strings.TrimSpace(in.Title) == "" {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "page.create: title is required")
		}
		body := map[string]any{
			"parent": map[string]string{"page_id": parent},
			"properties": map[string]any{
				"title": map[string]any{"title": []map[string]any{{"text": map[string]string{"content": in.Title}}}},
			},
			"markdown": in.Markdown,
		}
		var out pageObject
		if err := c.do(ctx, http.MethodPost, "/pages", body, &out); err != nil {
			return nil, writeError(err, "Insert content")
		}
		return map[string]any{"id": out.ID, "url": out.URL}, nil
	case "page.update":
		var in struct {
			ID       string `json:"id"`
			Markdown string `json:"markdown"`
			Edited   string `json:"edited"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "page.update: %v", err)
		}
		id, ok := ParseID(in.ID)
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "page.update: %q is not a Notion page id or URL", in.ID)
		}
		if in.Edited == "" {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "page.update: edited is required: pass the edited time page.get returned")
		}
		return c.updatePage(ctx, id, in.Markdown, in.Edited)
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "notion has no action %q", name)
}

// Read serves reads.
func (c *Connector) Read(ctx context.Context, name string, input json.RawMessage) (any, error) {
	switch name {
	case "page.search":
		var in struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "page.search: %v", err)
		}
		if strings.TrimSpace(in.Query) == "" {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "page.search: query is required")
		}
		return c.search(ctx, in.Query, in.Limit)
	case "page.get":
		var in struct {
			ID     string `json:"id"`
			Offset int    `json:"offset"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "page.get: %v", err)
		}
		id, ok := ParseID(in.ID)
		if !ok {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "page.get: %q is not a Notion page id or URL", in.ID)
		}
		return c.getPage(ctx, id, max(in.Offset, 0))
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "notion has no read %q", name)
}

// writeError says which permission a refused write lacks. Notion answers
// 403 when the connection can't do the write.
func writeError(err error, capability string) error {
	if cerr, ok := err.(*connectorsdk.Error); ok && strings.Contains(cerr.Message, "returned 403") {
		return connectorsdk.Errorf(cerr.Kind, "Notion refused the write: the connection lacks the %q capability. Turn it on at https://www.notion.so/profile/integrations. (%s)", capability, cerr.Message)
	}
	return err
}

// sameTime says two Notion times are the same instant.
func sameTime(a, b string) bool {
	ta, err1 := time.Parse(time.RFC3339, a)
	tb, err2 := time.Parse(time.RFC3339, b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return ta.Equal(tb)
}

// updatePage replaces a page's Markdown, unless the page was edited after
// the time the caller read it. The check and the write are two requests:
// an edit between them still gets through.
func (c *Connector) updatePage(ctx context.Context, id, md, edited string) (any, error) {
	var meta pageObject
	if err := c.do(ctx, http.MethodGet, "/pages/"+id, nil, &meta); err != nil {
		return nil, err
	}
	if !sameTime(meta.Edited, edited) {
		return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "page.update: the page was edited at %s, not %s. Nothing was changed. Read it again with page.get and redo the update", meta.Edited, edited)
	}
	body := map[string]any{"type": "replace_content", "replace_content": map[string]any{"new_str": md}}
	if err := c.do(ctx, http.MethodPatch, "/pages/"+id+"/markdown", body, nil); err != nil {
		return nil, writeError(err, "Update content")
	}
	if err := c.do(ctx, http.MethodGet, "/pages/"+id, nil, &meta); err != nil {
		return nil, err
	}
	return map[string]any{"id": meta.ID, "url": meta.URL, "edited": meta.Edited}, nil
}

var idPattern = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|[0-9a-fA-F]{32}`)

// ParseID extracts a page id from an id or a page URL. A URL ends in the
// id, after the title's words.
func ParseID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		s = u.Path
	}
	all := idPattern.FindAllString(s, -1)
	if len(all) == 0 {
		return "", false
	}
	return strings.ToLower(all[len(all)-1]), true
}

// Page is one search result.
type Page struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Edited string `json:"edited"`
}

type pageObject struct {
	ID         string `json:"id"`
	URL        string `json:"url"`
	Edited     string `json:"last_edited_time"`
	Properties map[string]struct {
		Type  string `json:"type"`
		Title []struct {
			Plain string `json:"plain_text"`
		} `json:"title"`
	} `json:"properties"`
}

func (p pageObject) title() string {
	for _, prop := range p.Properties {
		if prop.Type != "title" {
			continue
		}
		var b strings.Builder
		for _, t := range prop.Title {
			b.WriteString(t.Plain)
		}
		return b.String()
	}
	return ""
}

func (c *Connector) search(ctx context.Context, query string, limit int) (any, error) {
	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 100)
	body := map[string]any{
		"query":     query,
		"page_size": limit,
		"filter":    map[string]string{"property": "object", "value": "page"},
	}
	var out struct {
		Results []pageObject `json:"results"`
	}
	if err := c.do(ctx, http.MethodPost, "/search", body, &out); err != nil {
		return nil, err
	}
	pages := []Page{}
	for _, r := range out.Results {
		pages = append(pages, Page{ID: r.ID, Title: r.title(), URL: r.URL, Edited: r.Edited})
	}
	return map[string]any{"pages": pages}, nil
}

var unknownTag = regexp.MustCompile(`<unknown\b[^>]*/>`)

func (c *Connector) getPage(ctx context.Context, id string, offset int) (any, error) {
	var meta pageObject
	if err := c.do(ctx, http.MethodGet, "/pages/"+id, nil, &meta); err != nil {
		return nil, err
	}
	md, unknown, err := c.markdown(ctx, id)
	if err != nil {
		return nil, err
	}
	// A large page comes without some blocks: fetch each one's part.
	for i, u := range unknown {
		if i >= unknownFetches {
			break
		}
		part, _, err := c.markdown(ctx, u)
		if err != nil {
			if cerr, ok := err.(*connectorsdk.Error); ok && cerr.Kind == connectorsdk.ErrNotFound {
				continue // not shared with the connection
			}
			return nil, err
		}
		md = fill(md, u, part)
	}
	runes := []rune(md)
	offset = min(offset, len(runes))
	end := min(offset+pageChars, len(runes))
	res := map[string]any{
		"id": meta.ID, "title": meta.title(), "url": meta.URL, "edited": meta.Edited,
		"markdown": string(runes[offset:end]), "truncated": end < len(runes),
	}
	if end < len(runes) {
		res["next_offset"] = end
	}
	return res, nil
}

// markdown returns a page's, or a block's, Markdown and the ids of the
// blocks Notion left out.
func (c *Connector) markdown(ctx context.Context, id string) (string, []string, error) {
	var out struct {
		Markdown string   `json:"markdown"`
		Unknown  []string `json:"unknown_block_ids"`
	}
	if err := c.do(ctx, http.MethodGet, "/pages/"+id+"/markdown?markdown_version=v2", nil, &out); err != nil {
		return "", nil, err
	}
	return out.Markdown, out.Unknown, nil
}

// fill puts a block's Markdown where its <unknown/> tag is; with no such
// tag it goes at the end.
func fill(md, id, part string) string {
	bare := strings.ReplaceAll(id, "-", "")
	done := false
	out := unknownTag.ReplaceAllStringFunc(md, func(tag string) string {
		if done || !strings.Contains(strings.ReplaceAll(tag, "-", ""), bare) {
			return tag
		}
		done = true
		return part
	})
	if !done {
		out += "\n\n" + part
	}
	return out
}
