package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Yud/minimill/internal/contracts/store"
)

// sse writes server-sent events.
type sse struct {
	w http.ResponseWriter
	f http.Flusher
}

func startSSE(w http.ResponseWriter) (*sse, bool) {
	f, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming isn't supported here")
		return nil, false
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	f.Flush()
	return &sse{w: w, f: f}, true
}

// sendNamed writes an event with a name and no id, which leaves the
// stream's place in the event log alone.
func (s *sse) sendNamed(name string, data []byte) error {
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", name, data); err != nil {
		return err
	}
	s.f.Flush()
	return nil
}

// send writes one event; data must be a single line.
func (s *sse) send(id string, data []byte) error {
	if _, err := fmt.Fprintf(s.w, "id: %s\ndata: %s\n\n", id, data); err != nil {
		return err
	}
	s.f.Flush()
	return nil
}

func (s *sse) ping() error {
	if _, err := io.WriteString(s.w, ": ping\n\n"); err != nil {
		return err
	}
	s.f.Flush()
	return nil
}

// resumeFrom is where a stream picks up: the browser's Last-Event-ID when
// it reconnects, or ?after=, or -1 when neither is given.
func resumeFrom(r *http.Request) (int64, error) {
	v := r.Header.Get("Last-Event-ID")
	if v == "" {
		v = r.URL.Query().Get("after")
	}
	if v == "" {
		return -1, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("Last-Event-ID or after must be a whole number")
	}
	return n, nil
}

// events streams the event log of every run, or of one with ?run=, from
// the given event id. Without one it starts at the newest event: a client
// that read a snapshot passes its LastEventHeader as after. Without ?run=
// it also sends notices (notices.go), checked once per poll.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	after, err := resumeFrom(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if after < 0 {
		if after, err = s.o.Read.LastEventID(ctx); err != nil {
			s.fail(w, err)
			return
		}
	}
	run := store.RunID(r.URL.Query().Get("run"))
	var notices *noticeSub
	if run == "" {
		sub, unsubscribe := s.notices.subscribe()
		defer unsubscribe()
		notices = sub
	}
	out, ok := startSSE(w)
	if !ok {
		return
	}
	tick := time.NewTicker(s.o.Poll)
	defer tick.Stop()
	quiet := time.Now()
	for {
		if notices != nil {
			for _, n := range notices.take() {
				b, err := json.Marshal(n)
				if err != nil || out.sendNamed("notice", b) != nil {
					return
				}
				quiet = time.Now()
			}
		}
		events, err := s.o.Read.Since(ctx, after, 500)
		if err != nil {
			if ctx.Err() == nil {
				s.o.Logger.Warn("event stream", "err", err)
			}
			return
		}
		for _, e := range events {
			after = e.ID
			if run != "" && e.Run != run {
				continue
			}
			b, err := json.Marshal(toEvent(e))
			if err != nil {
				return
			}
			if out.send(strconv.FormatInt(e.ID, 10), b) != nil {
				return
			}
			quiet = time.Now()
		}
		if len(events) == 500 {
			continue // more are waiting
		}
		if time.Since(quiet) >= s.o.Heartbeat {
			// A named event, not a comment: the GUI can see it, and
			// reopens a stream that has gone quiet for too long.
			if out.sendNamed("ping", []byte("{}")) != nil {
				return
			}
			quiet = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// attemptFiles are the files Core writes for an attempt, by the name the
// API serves them under: an agent's session updates, one JSON object per
// line, and the output of a shell step and of setup hooks.
var attemptFiles = map[string]struct{ name, contentType string }{
	"transcript": {"transcript.jsonl", "application/x-ndjson"},
	"output":     {"output.log", "text/plain; charset=utf-8"},
	"setup":      {"setup.log", "text/plain; charset=utf-8"},
}

// attemptFile returns one of an attempt's files; asked for as
// text/event-stream, it follows the file, one event per line, until you
// close the stream. Event ids are byte offsets, so a reconnect resumes
// where it left off.
func (s *Server) attemptFile(w http.ResponseWriter, r *http.Request) {
	file, ok := attemptFiles[r.PathValue("file")]
	if !ok {
		writeError(w, http.StatusNotFound, "no such file: transcript, output or setup")
		return
	}
	step, ok := pathInt(w, r, "step")
	if !ok {
		return
	}
	attempt, ok := pathInt(w, r, "attempt")
	if !ok {
		return
	}
	path, err := s.o.Artifacts.Path(store.RunID(r.PathValue("run")), store.StepID(step), int(attempt), file.name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if from := r.URL.Query().Get("from"); from != "" {
		s.fileFrom(w, path, from, file.contentType)
		return
	}
	if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		b, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.fail(w, err)
			return
		}
		w.Header().Set("Content-Type", file.contentType)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(b)
		return
	}
	offset, err := resumeFrom(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset = max(offset, 0)
	out, ok := startSSE(w)
	if !ok {
		return
	}
	ctx := r.Context()
	tick := time.NewTicker(s.o.Poll)
	defer tick.Stop()
	quiet := time.Now()
	var pending []byte // a line not yet ended
	for {
		chunk, err := readFrom(path, offset+int64(len(pending)))
		if err != nil {
			s.o.Logger.Warn("file stream", "path", path, "err", err)
			return
		}
		pending = append(pending, chunk...)
		for {
			i := bytes.IndexByte(pending, '\n')
			if i < 0 {
				break
			}
			line := pending[:i]
			offset += int64(i + 1)
			pending = pending[i+1:]
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			// A data line can't hold a carriage return.
			line = bytes.ReplaceAll(line, []byte("\r"), nil)
			if out.send(strconv.FormatInt(offset, 10), line) != nil {
				return
			}
			quiet = time.Now()
		}
		if time.Since(quiet) >= s.o.Heartbeat {
			if out.ping() != nil {
				return
			}
			quiet = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// NextOffsetHeader says, on a read of a file ?from= an offset, where to
// read from next.
const NextOffsetHeader = "Minimill-Next-Offset"

// fileFrom serves the whole lines a file has past a byte offset (up to
// 1 MiB of them), for a client that polls instead of holding a stream
// open: browsers allow only six connections to a host, open tabs share
// them, and a stream holds one for as long as it's open.
func (s *Server) fileFrom(w http.ResponseWriter, path, from, contentType string) {
	offset, err := strconv.ParseInt(from, 10, 64)
	if err != nil || offset < 0 {
		writeError(w, http.StatusBadRequest, "from must be a byte offset")
		return
	}
	chunk, err := readFrom(path, offset)
	if err != nil {
		s.fail(w, err)
		return
	}
	// Only whole lines: the rest comes with the next read.
	chunk = chunk[:bytes.LastIndexByte(chunk, '\n')+1]
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(NextOffsetHeader, strconv.FormatInt(offset+int64(len(chunk)), 10))
	_, _ = w.Write(chunk)
}

// readFrom reads what a file has past offset; a file not yet created has
// nothing.
func readFrom(path string, offset int64) ([]byte, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(f, 1<<20))
}
