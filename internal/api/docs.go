package api

import (
	"errors"
	"io/fs"
	"net/http"
	"strings"
)

// docs serves a guide built into the binary, in Markdown, or one of its
// files, such as the connector schemas.
func (s *Server) docs(w http.ResponseWriter, r *http.Request) {
	if s.o.Docs == nil {
		writeError(w, http.StatusNotImplemented, "this Minimill has no docs")
		return
	}
	file := r.PathValue("file")
	b, err := s.o.Docs(r.PathValue("topic"), file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		writeError(w, http.StatusNotFound, err.Error())
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	typ := "text/markdown; charset=utf-8"
	if strings.HasSuffix(file, ".json") {
		typ = "application/json"
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}
