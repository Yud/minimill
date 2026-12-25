package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"time"

	corec "github.com/Yud/minimill/internal/contracts/core"
	"github.com/Yud/minimill/internal/contracts/store"
)

// ExportFormat names the export's shape, so a reader can tell versions
// apart.
const ExportFormat = "minimill.run-export/1"

// exportJSON is a run's full history: everything the read model
// has about it, its attempts' files and its diffs. Secret values never
// reach the store, so they can't appear here.
type exportJSON struct {
	Format     string            `json:"format"`
	ExportedAt time.Time         `json:"exported_at"`
	Run        runJSON           `json:"run"`
	Definition json.RawMessage   `json:"definition,omitempty"`
	Versions   map[string]string `json:"versions,omitempty"`
	// Diff is the whole run's changes, from the commit its workspace
	// started at to the working tree.
	Diff      *corec.Diff  `json:"diff,omitempty"`
	DiffError string       `json:"diff_error,omitempty"`
	Steps     []exportStep `json:"steps"`
	Inbox     []itemJSON   `json:"inbox"`
	Events    []eventJSON  `json:"events"`
	Spans     []spanJSON   `json:"spans"`
}

type exportStep struct {
	stepJSON
	Diff      *corec.Diff     `json:"diff,omitempty"`
	DiffError string          `json:"diff_error,omitempty"`
	Attempts  []exportAttempt `json:"attempts"`
}

type exportAttempt struct {
	attemptJSON
	// Files are the attempt's files that exist, by the name the API serves
	// them under: transcript, output, setup.
	Files map[string]exportFile `json:"files,omitempty"`
}

// exportFile is a file's content, or with artifacts=paths, where it is.
// A transcript's content is its lines as JSON objects (its first is the
// rendered prompt); a log's is text.
type exportFile struct {
	Path       string            `json:"path,omitempty"`
	Text       string            `json:"text,omitempty"`
	Transcript []json.RawMessage `json:"transcript,omitempty"`
}

// export serves a run's full history as one JSON document. ?artifacts=
// inline (the default) includes the attempts' files; paths gives where
// they are instead.
func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	inline := true
	switch r.URL.Query().Get("artifacts") {
	case "", "inline":
	case "paths":
		inline = false
	default:
		writeError(w, http.StatusBadRequest, "artifacts must be inline or paths")
		return
	}
	ctx, id := r.Context(), store.RunID(r.PathValue("run"))
	if !s.snapshot(w, r) {
		return
	}
	run, err := s.o.Read.Run(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	def, err := s.o.Read.Definition(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	steps, err := s.o.Read.Steps(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	items, err := s.o.Read.Inbox(ctx, store.InboxFilter{Run: id})
	if err != nil {
		s.fail(w, err)
		return
	}
	events, err := s.o.Read.Events(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	spans, err := s.o.Read.Spans(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := exportJSON{
		Format: ExportFormat, ExportedAt: time.Now().UTC(),
		Run: toRun(run), Definition: raw(def.Definition), Versions: def.Versions,
		Inbox: mapAll(items, toItem), Events: mapAll(events, toEvent), Spans: mapAll(spans, toSpan),
	}
	out.Diff, out.DiffError = s.exportDiff(r, string(id), 0)
	out.Steps = make([]exportStep, 0, len(steps))
	for _, st := range steps {
		es := exportStep{stepJSON: toStep(st), Attempts: []exportAttempt{}}
		if !st.StartedAt.IsZero() {
			es.Diff, es.DiffError = s.exportDiff(r, string(id), int64(st.ID))
		}
		attempts, err := s.o.Read.Attempts(ctx, st.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		for _, a := range attempts {
			ea := exportAttempt{attemptJSON: toAttempt(a)}
			if ea.Files, err = s.exportFiles(id, st.ID, a.Attempt, inline); err != nil {
				s.fail(w, err)
				return
			}
			es.Attempts = append(es.Attempts, ea)
		}
		out.Steps = append(out.Steps, es)
	}
	w.Header().Set("Content-Disposition", `attachment; filename="minimill-run-`+string(id)+`.json"`)
	writeJSON(w, http.StatusOK, out)
}

// exportDiff returns a diff, or why there's none: the workspace was
// deleted, say. That doesn't fail the export.
func (s *Server) exportDiff(r *http.Request, run string, step int64) (*corec.Diff, string) {
	d, err := s.o.Core.Diff(r.Context(), run, step)
	if err != nil {
		return nil, err.Error()
	}
	return &d, ""
}

func (s *Server) exportFiles(run store.RunID, step store.StepID, attempt int, inline bool) (map[string]exportFile, error) {
	var files map[string]exportFile
	for key, f := range attemptFiles {
		path, err := s.o.Artifacts.Path(run, step, attempt, f.name)
		if err != nil {
			return nil, err
		}
		b, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var ef exportFile
		switch {
		case !inline:
			ef.Path = path
		case key == "transcript":
			ef.Transcript = jsonLines(b)
		default:
			ef.Text = string(b)
		}
		if files == nil {
			files = map[string]exportFile{}
		}
		files[key] = ef
	}
	return files, nil
}

// jsonLines splits a JSON-lines file into its objects. A line that isn't
// valid JSON (a write cut off by a crash) is kept as a string.
func jsonLines(b []byte) []json.RawMessage {
	out := []json.RawMessage{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, 64<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if json.Valid(line) {
			out = append(out, json.RawMessage(bytes.Clone(line)))
			continue
		}
		s, _ := json.Marshal(string(line))
		out = append(out, s)
	}
	return out
}
