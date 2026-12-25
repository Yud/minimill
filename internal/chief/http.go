package chief

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
)

// Handler serves the chief's API, under
// /api/projects/{project}/chief, with ?topic= naming a conversation other
// than the project's. The daemon's API mounts it behind its own checks, so
// it sees only requests that carry the token.
func (c *Chief) Handler() http.Handler {
	m := http.NewServeMux()
	const base = "/api/projects/{project}/chief"
	key := func(r *http.Request) Key {
		return Key{Project: r.PathValue("project"), Topic: r.URL.Query().Get("topic")}
	}
	// then answers with the conversation after an action.
	then := func(w http.ResponseWriter, k Key, code int, err error) {
		if err != nil {
			fail(w, err)
			return
		}
		conv, err := c.Conversation(k)
		replyCode(w, code, conv, err)
	}
	m.HandleFunc("GET "+base, func(w http.ResponseWriter, r *http.Request) {
		then(w, key(r), http.StatusOK, nil)
	})
	m.HandleFunc("POST "+base+"/messages", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text string `json:"text"`
			Page Page   `json:"page"`
		}
		if !decode(w, r, &req) {
			return
		}
		k := key(r)
		then(w, k, http.StatusAccepted, c.Send(k, req.Text, req.Page))
	})
	m.HandleFunc("POST "+base+"/cancel", func(w http.ResponseWriter, r *http.Request) {
		k := key(r)
		then(w, k, http.StatusOK, c.Cancel(k))
	})
	m.HandleFunc("DELETE "+base, func(w http.ResponseWriter, r *http.Request) {
		k := key(r)
		then(w, k, http.StatusOK, c.Reset(k))
	})
	m.HandleFunc("POST "+base+"/move", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Topic string `json:"topic"`
		}
		if !decode(w, r, &req) {
			return
		}
		to := Key{Project: r.PathValue("project"), Topic: req.Topic}
		then(w, to, http.StatusOK, c.Move(key(r), to))
	})
	m.HandleFunc("POST "+base+"/proposals/{id}/apply", func(w http.ResponseWriter, r *http.Request) {
		// Applying may move the conversation: the answer is where it is now.
		k, err := c.Apply(r.Context(), key(r), r.PathValue("id"))
		then(w, k, http.StatusOK, err)
	})
	m.HandleFunc("POST "+base+"/proposals/{id}/undo", func(w http.ResponseWriter, r *http.Request) {
		k := key(r)
		then(w, k, http.StatusOK, c.Undo(r.Context(), k, r.PathValue("id")))
	})
	m.HandleFunc("POST "+base+"/proposals/{id}/discard", func(w http.ResponseWriter, r *http.Request) {
		k := key(r)
		then(w, k, http.StatusOK, c.Discard(k, r.PathValue("id")))
	})
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such API endpoint")
	})
	return m
}

func reply(w http.ResponseWriter, v any, err error) {
	replyCode(w, http.StatusOK, v, err)
}

func replyCode(w http.ResponseWriter, code int, v any, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, code, v)
}

func fail(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	switch {
	case errors.Is(err, ErrUnknownProj), errors.Is(err, ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, ErrBusy), errors.Is(err, ErrNotOpen), errors.Is(err, ErrNotApplied), errors.Is(err, ErrConflict):
		code = http.StatusConflict
	}
	writeError(w, code, err.Error())
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "send JSON, with Content-Type: application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad JSON: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
