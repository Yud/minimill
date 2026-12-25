package api

import (
	"context"
	"mime"
	"net/http"
	"slices"
	"strconv"

	"github.com/Yud/minimill/internal/contracts/store"
)

// Files a run created.

// fileJSON is a file a run created.
type fileJSON struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	// Name is its file name, for downloads.
	Name string `json:"name"`
	// Type is its MIME type.
	Type string `json:"type"`
	Size int64  `json:"size"`
	// Step is the step that made it, and Attempt the attempt.
	Step    int64 `json:"step"`
	Attempt int   `json:"attempt"`
}

func toFile(f store.File) fileJSON {
	return fileJSON{ID: f.ID, Title: f.Title, Name: f.Name, Type: f.Type, Size: f.Size, Step: int64(f.Step), Attempt: f.Attempt}
}

// addFiles sets each run's files created.
func (s *Server) addFiles(ctx context.Context, runs []runJSON) error {
	ids := mapAll(runs, func(r runJSON) store.RunID { return store.RunID(r.ID) })
	byRun := map[string][]fileJSON{}
	// In batches, to stay under SQLite's limit on a query's parameters.
	for batch := range slices.Chunk(ids, 500) {
		files, err := s.o.Read.Files(ctx, batch)
		if err != nil {
			return err
		}
		for _, f := range files {
			byRun[string(f.Run)] = append(byRun[string(f.Run)], toFile(f))
		}
	}
	for i := range runs {
		runs[i].Files = byRun[runs[i].ID]
	}
	return nil
}

// inlineTypes are the types the GUI has a viewer for. They're served
// inline; every other type, HTML and SVG included, only downloads.
var inlineTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"video/mp4": true, "video/webm": true,
	"text/csv": true, "text/markdown": true, "text/plain": true, "application/json": true,
}

// fileCSP keeps a file from running scripts, even opened on its own.
const fileCSP = "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'"

// runFile serves a file a run created. ?download=1 asks for it as an
// attachment whatever its type.
func (s *Server) runFile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(w, r, "file")
	if !ok {
		return
	}
	run := store.RunID(r.PathValue("run"))
	files, err := s.o.Read.Files(r.Context(), []store.RunID{run})
	if err != nil {
		s.fail(w, err)
		return
	}
	i := slices.IndexFunc(files, func(f store.File) bool { return f.ID == id })
	if i < 0 {
		writeError(w, http.StatusNotFound, "no such file in this run")
		return
	}
	f := files[i]
	body, err := s.o.Artifacts.OpenFile(run, f.Step, f.Attempt, f.Name)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer body.Close()
	h := w.Header()
	h.Set("Content-Type", f.Type)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", fileCSP)
	h.Set("Content-Disposition", fileDisposition(f, r.URL.Query().Get("download") != ""))
	http.ServeContent(w, r, f.Name, f.CreatedAt, body)
}

// fileDisposition is inline for a type the GUI shows, and attachment for
// any other, or when asked to download.
func fileDisposition(f store.File, download bool) string {
	kind := "attachment"
	if t, _, err := mime.ParseMediaType(f.Type); err == nil && inlineTypes[t] && !download {
		kind = "inline"
	}
	if d := mime.FormatMediaType(kind, map[string]string{"filename": f.Name}); d != "" {
		return d
	}
	return kind + "; filename=" + strconv.Quote("file")
}
