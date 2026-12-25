package api

import (
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

const noGUI = `<!doctype html>
<meta charset="utf-8">
<title>Minimill</title>
<p>Minimill is running. This binary was built without the GUI; build it with <code>make build</code>.</p>
`

// web serves the GUI's files. A path that isn't a file gets index.html, so
// the app's own routes (/runs/…) load the app.
func (s *Server) web() http.Handler {
	if s.o.Web == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(noGUI))
		})
	}
	files := http.FileServerFS(s.o.Web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		if st, err := fs.Stat(s.o.Web, name); err != nil || st.IsDir() {
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				s.fail(w, err)
				return
			}
			// Hashed assets are cached by the browser; index.html never is.
			w.Header().Set("Cache-Control", "no-store")
			http.ServeFileFS(w, r, s.o.Web, "index.html")
			return
		}
		files.ServeHTTP(w, r)
	})
}
