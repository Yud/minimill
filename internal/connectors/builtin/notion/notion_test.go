package notion

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Yud/minimill/connectorsdk"
)

const (
	token   = "secret_test_token"
	pageID  = "0a1b2c3d-0000-4000-8000-000000000001"
	blockID = "0a1b2c3d-0000-4000-8000-000000000002"
)

// patched counts the fake's page updates.
var patched atomic.Int32

func fake(t *testing.T, limited *atomic.Int32) *Connector {
	t.Helper()
	patched.Store(0)
	mux := http.NewServeMux()
	guard := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Notion-Version") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if limited != nil && limited.Add(-1) >= 0 {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"message":"slow down"}`))
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("POST /v1/search", guard(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["query"] != "roadmap" {
			t.Errorf("search body = %v", in)
		}
		_, _ = w.Write([]byte(`{"results":[{"object":"page","id":"` + pageID + `","url":"https://www.notion.so/Roadmap-` + pageID + `","last_edited_time":"2026-12-01T10:00:00.000Z","properties":{"Name":{"type":"title","title":[{"plain_text":"Road"},{"plain_text":"map"}]}}}]}`))
	}))
	mux.HandleFunc("GET /v1/pages/"+pageID, guard(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + pageID + `","url":"https://www.notion.so/Roadmap","last_edited_time":"2026-12-01T10:00:00.000Z","properties":{"title":{"type":"title","title":[{"plain_text":"Roadmap"}]}}}`))
	}))
	mux.HandleFunc("GET /v1/pages/"+pageID+"/markdown", guard(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"markdown":"# Roadmap\n<unknown url=\"https://www.notion.so/` + strings.ReplaceAll(blockID, "-", "") + `\" alt=\"toggle\"/>\nend","unknown_block_ids":["` + blockID + `"]}`))
	}))
	mux.HandleFunc("GET /v1/pages/"+blockID+"/markdown", guard(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"markdown":"inside the toggle"}`))
	}))
	mux.HandleFunc("POST /v1/pages", guard(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["markdown"] != "# New" || in["parent"].(map[string]any)["page_id"] != pageID {
			t.Errorf("create body = %v", in)
		}
		_, _ = w.Write([]byte(`{"id":"` + blockID + `","url":"https://www.notion.so/New"}`))
	}))
	mux.HandleFunc("PATCH /v1/pages/"+pageID+"/markdown", guard(func(w http.ResponseWriter, r *http.Request) {
		patched.Add(1)
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["type"] != "replace_content" || in["replace_content"].(map[string]any)["new_str"] != "# Changed" {
			t.Errorf("patch body = %v", in)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := New()
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	cfg, _ := json.Marshal(Config{BaseURL: srv.URL})
	if err := c.Initialize(context.Background(), cfg, &connectorsdk.Credential{Token: token}); err != nil {
		t.Fatal(err)
	}
	return c
}

func read(t *testing.T, c *Connector, name string, in any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(in)
	out, err := c.Read(context.Background(), name, raw)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func TestSearch(t *testing.T) {
	got := read(t, fake(t, nil), "page.search", map[string]any{"query": "roadmap"})
	pages := got["pages"].([]any)
	if len(pages) != 1 || pages[0].(map[string]any)["title"] != "Roadmap" || pages[0].(map[string]any)["id"] != pageID {
		t.Fatalf("pages = %v", pages)
	}
}

func TestPageGetFillsUnknownBlocks(t *testing.T) {
	got := read(t, fake(t, nil), "page.get", map[string]any{"id": "https://www.notion.so/Roadmap-" + pageID})
	want := "# Roadmap\ninside the toggle\nend"
	if got["markdown"] != want || got["title"] != "Roadmap" || got["truncated"] != false {
		t.Fatalf("page = %v", got)
	}
}

func TestPageGetCutsLongPages(t *testing.T) {
	long := strings.Repeat("é", pageChars+5)
	if got := fill(long+"<unknown url=\"x\"/>", "zzz", "p"); !strings.HasSuffix(got, "\n\np") {
		t.Fatalf("untagged part goes last: %q", got[len(got)-10:])
	}
}

func TestRateLimitWaitsAndRetries(t *testing.T) {
	var limited atomic.Int32
	limited.Store(2)
	c := fake(t, &limited)
	var waits []time.Duration
	c.Sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	read(t, c, "page.search", map[string]any{"query": "roadmap"})
	if len(waits) != 2 || waits[0] != 2*time.Second {
		t.Fatalf("waits = %v", waits)
	}
}

func TestRateLimitGivesUp(t *testing.T) {
	var limited atomic.Int32
	limited.Store(100)
	c := fake(t, &limited)
	raw, _ := json.Marshal(map[string]any{"query": "roadmap"})
	_, err := c.Read(context.Background(), "page.search", raw)
	if e, ok := err.(*connectorsdk.Error); !ok || e.Kind != connectorsdk.ErrRateLimited {
		t.Fatalf("err = %v", err)
	}
}

func act(c *Connector, name string, in any) (any, error) {
	raw, _ := json.Marshal(in)
	return c.Act(context.Background(), name, raw, "")
}

func TestCreatePage(t *testing.T) {
	out, err := act(fake(t, nil), "page.create", map[string]any{"parent": pageID, "title": "New", "markdown": "# New"})
	if err != nil || out.(map[string]any)["id"] != blockID {
		t.Fatalf("out = %v, err = %v", out, err)
	}
}

func TestUpdatePage(t *testing.T) {
	c := fake(t, nil)
	_, err := act(c, "page.update", map[string]any{"id": pageID, "markdown": "# Changed", "edited": "2026-12-01T10:00:00.000Z"})
	if err != nil || patched.Load() != 1 {
		t.Fatalf("err = %v, patched = %d", err, patched.Load())
	}
}

func TestUpdateRefusesEditedPage(t *testing.T) {
	c := fake(t, nil)
	_, err := act(c, "page.update", map[string]any{"id": pageID, "markdown": "# Changed", "edited": "2026-11-30T10:00:00.000Z"})
	if err == nil || !strings.Contains(err.Error(), "Nothing was changed") || patched.Load() != 0 {
		t.Fatalf("err = %v, patched = %d", err, patched.Load())
	}
}

func TestWriteErrorNamesCapability(t *testing.T) {
	err := writeError(&connectorsdk.Error{Kind: connectorsdk.ErrNotFound, Message: "Notion returned 403: Insufficient permissions"}, "Insert content")
	if !strings.Contains(err.Error(), `"Insert content"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestParseID(t *testing.T) {
	for in, want := range map[string]string{
		pageID: pageID,
		strings.ToUpper(strings.ReplaceAll(pageID, "-", "")):                          strings.ReplaceAll(pageID, "-", ""),
		"https://www.notion.so/ws/Plan-" + strings.ReplaceAll(pageID, "-", "") + "?x": strings.ReplaceAll(pageID, "-", ""),
	} {
		if got, ok := ParseID(in); !ok || got != want {
			t.Errorf("ParseID(%q) = %q, %v", in, got, ok)
		}
	}
	if _, ok := ParseID("nope"); ok {
		t.Error("accepted junk")
	}
}
