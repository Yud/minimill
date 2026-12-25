package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	configc "github.com/Yud/minimill/internal/contracts/config"
	"github.com/Yud/minimill/internal/contracts/connector"
	"github.com/Yud/minimill/internal/contracts/store"
)

// Resources a run created, and notices from any step.

// createdOutput is what an action's output says of the resource it made.
type createdOutput struct {
	Resource string `json:"resource"`
	URL      string `json:"url"`
}

// manifestCreated is the resource an action created, as its manifest
// says: the action declares the type (creates:), the type its title. ok
// is false when the action creates none, or its output doesn't name one
// with an https link.
func manifestCreated(m connector.Manifest, op string, out json.RawMessage) (store.Resource, bool) {
	a, isAct := m.Actions[op]
	if !isAct || a.Creates == "" {
		return store.Resource{}, false
	}
	var o createdOutput
	if json.Unmarshal(out, &o) != nil || !isResourceRef(o.Resource) || !isHTTPS(o.URL) {
		return store.Resource{}, false
	}
	var fields map[string]any
	_ = json.Unmarshal(out, &fields)
	title, ok := fillTitle(m.Resources[a.Creates].Title, fields)
	if !ok {
		title = o.Resource
	}
	return store.Resource{Ref: o.Resource, Title: title, URL: o.URL}, true
}

var titleField = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// fillTitle fills a resource type's title, "PR #{number}", from an
// action's output. ok is false if a field is missing.
func fillTitle(pattern string, fields map[string]any) (string, bool) {
	if pattern == "" {
		return "", false
	}
	ok := true
	title := titleField.ReplaceAllStringFunc(pattern, func(m string) string {
		v, has := fields[m[1:len(m)-1]]
		switch v := v.(type) {
		case string:
			return v
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		case bool:
			return strconv.FormatBool(v)
		}
		if !has || v == nil {
			ok = false
		}
		return m
	})
	return title, ok
}

func isHTTPS(u string) bool { return strings.HasPrefix(u, "https://") && len(u) > len("https://") }

// recordCreated records the resource an action step created, from its
// manifest, unless the step lists its own (creates:), which replace it.
// Doing it again changes only the title.
func (r *runState) recordCreated(ctx context.Context, s *configc.Step, step store.StepID, m connector.Manifest, op string, out json.RawMessage) {
	if s.CreatesList != "" || slices.ContainsFunc(s.Creates, func(c configc.Created) bool { return c.URL != "" }) {
		return
	}
	res, ok := manifestCreated(m, op, out)
	if !ok {
		return
	}
	res.Run, res.Step = r.run, step
	if err := r.c.o.Store.Tx(ctx, func(q store.Querier) error {
		return r.c.o.Store.RecordResource(ctx, q, res, time.Now())
	}); err != nil {
		// The action happened; only the run's list of what it made misses it.
		r.c.o.Logger.Warn("couldn't record the resource the action created", "run", r.run, "step", s.ID, "err", err)
	}
}

// afterStepResult is a succeeded step's creates: and notify:, rendered.
type afterStepResult struct {
	Step      store.StepID     `json:"step"`
	Attempt   int              `json:"attempt"`
	Resources []store.Resource `json:"resources,omitempty"`
	Files     []createdFile    `json:"files,omitempty"`
	Notice    *noticeBody      `json:"notice,omitempty"`
	// Error fails the step: a template that didn't render, or a link
	// that isn't https.
	Error string `json:"error,omitempty"`
}

// noticeBody is the body of a notice a step's notify: writes.
type noticeBody struct {
	Message string `json:"message"`
	Body    string `json:"body,omitempty"`
	Link    string `json:"link,omitempty"`
	Step    int64  `json:"step"`
}

// afterStep records what a succeeded step's creates: lists and writes its
// notify: notice. Their templates see the step's own result as
// steps.<id>, and also as steps.<also> when also is set: a branch case's
// step is seen as its branch. A template that fails, a link that isn't
// https, or a file that can't be kept, fails the step.
func (r *runState) afterStep(f *frame, s *configc.Step, res map[string]any, also string) error {
	if len(s.Creates) == 0 && s.CreatesList == "" && s.Notify == nil {
		return nil
	}
	name := f.path + s.ID + ".after"
	a, err := dbos.RunAsStep(r.ctx, func(cx context.Context) (afterStepResult, error) {
		row, ok, err := r.stepRow(cx, f, s)
		if err != nil || !ok || row.Status != store.StepSucceeded {
			return afterStepResult{}, err
		}
		out := afterStepResult{Step: row.ID, Attempt: max(row.Attempts, 1)}
		d, err := r.stepData(f, s)
		if err != nil {
			out.Error = err.Error()
			return out, nil
		}
		steps := map[string]any{}
		if m, ok := d["steps"].(map[string]any); ok {
			for k, v := range m {
				steps[k] = v
			}
		}
		steps[s.ID] = res
		if also != "" {
			steps[also] = res
		}
		d = with(d, map[string]any{"steps": steps})
		if err := renderAfter(s, d, row.Output, &out); err != nil {
			out.Error = err.Error()
			return out, nil
		}
		if err := r.checkFiles(cx, s, out.Files); err != nil {
			out.Error = err.Error()
		}
		return out, nil
	}, dbos.WithStepName(name+".render"))
	if err != nil || a.Step == 0 {
		return err
	}
	if a.Error != "" {
		if _, err := r.tx(name+".fail", func(cx context.Context, q store.Querier) (int64, error) {
			return 0, r.c.o.Store.FailStep(cx, q, r.run, a.Step, a.Attempt, store.Failure{Error: a.Error}, time.Now())
		}); err != nil {
			return err
		}
		return &stepFailed{step: a.Step, msg: a.Error}
	}
	// Files are copied in the transaction that records them. One that
	// can't be copied fails the step, in the same transaction, with no
	// record of the step's files: failed is 1, and msg says why.
	msg := "a file couldn't be kept"
	failed, err := r.tx(name, func(cx context.Context, q store.Querier) (int64, error) {
		now := time.Now()
		sizes := make([]int64, len(a.Files))
		for i, x := range a.Files {
			n, err := r.copyFile(a.Step, a.Attempt, x)
			var ff *fileFailed
			if errors.As(err, &ff) {
				msg = ff.Error()
				return 1, r.c.o.Store.FailStep(cx, q, r.run, a.Step, a.Attempt, store.Failure{Error: msg}, now)
			}
			if err != nil {
				return 0, err
			}
			sizes[i] = n
		}
		for i, x := range a.Files {
			if _, err := r.c.o.Store.RecordFile(cx, q, store.File{Run: r.run, Step: a.Step, Attempt: a.Attempt, Name: x.Name, Title: x.Title, Type: x.Type, Size: sizes[i]}, now); err != nil {
				return 0, err
			}
		}
		for _, x := range a.Resources {
			x.Run, x.Step = r.run, a.Step
			if err := r.c.o.Store.RecordResource(cx, q, x, now); err != nil {
				return 0, err
			}
		}
		if a.Notice == nil {
			return 0, nil
		}
		a.Notice.Step = int64(a.Step)
		body, err := json.Marshal(a.Notice)
		if err != nil {
			return 0, err
		}
		_, err = r.c.o.Store.Notify(cx, q, r.run, a.Step, a.Attempt, store.InboxRequest{Kind: store.InboxNotice, Title: a.Notice.Message, Body: body}, now)
		return 0, err
	})
	if err == nil && failed == 1 {
		return &stepFailed{step: a.Step, msg: msg}
	}
	return err
}

// renderAfter renders a step's creates: and notify: into out. A created
// resource whose URL is the action's own output URL takes the output's
// ref, so it is the same resource as the manifest's.
func renderAfter(s *configc.Step, d map[string]any, output json.RawMessage, out *afterStepResult) error {
	var own createdOutput
	_ = json.Unmarshal(output, &own)
	items, err := renderCreates(s, d)
	if err != nil {
		return err
	}
	for i, c := range items {
		title, url, file := strings.TrimSpace(c.Title), strings.TrimSpace(c.URL), strings.TrimSpace(c.File)
		switch {
		case url != "" && file != "":
			return fmt.Errorf("creates[%d]: an item has url or file, not both", i)
		case url == "" && file == "":
			return fmt.Errorf("creates[%d]: an item needs a url or a file", i)
		case title == "":
			return fmt.Errorf("creates[%d].title is empty", i)
		case file != "":
			out.Files = append(out.Files, createdFile{Title: title, Path: file})
			continue
		case !isHTTPS(url):
			return fmt.Errorf("creates[%d].url: %q isn't an https link", i, url)
		}
		x := store.Resource{Title: title, URL: url}
		if url == own.URL && isResourceRef(own.Resource) {
			x.Ref = own.Resource
		}
		out.Resources = append(out.Resources, x)
	}
	if len(out.Files) > maxFilesPerStep {
		return fmt.Errorf("creates: %d files, but a step may keep at most %d", len(out.Files), maxFilesPerStep)
	}
	if n := s.Notify; n != nil {
		title, err := renderText(n.Title, d)
		if err != nil {
			return fmt.Errorf("notify.title: %w", err)
		}
		body, err := renderText(n.Body, d)
		if err != nil {
			return fmt.Errorf("notify.body: %w", err)
		}
		link, err := renderText(n.Link, d)
		if err != nil {
			return fmt.Errorf("notify.link: %w", err)
		}
		title, link = strings.TrimSpace(title), strings.TrimSpace(link)
		if title == "" {
			return errors.New("notify.title is empty")
		}
		if link != "" && !isHTTPS(link) {
			return fmt.Errorf("notify.link: %q isn't an https link", link)
		}
		out.Notice = &noticeBody{Message: title, Body: body, Link: link}
	}
	return nil
}

// stepRow is the run_steps row of a step that just ran in frame f: the
// newest one at its place in the tree that a retry hasn't superseded.
func (r *runState) stepRow(ctx context.Context, f *frame, s *configc.Step) (store.Step, bool, error) {
	steps, err := r.c.o.Store.ReadModel().Steps(ctx, r.run)
	if err != nil {
		return store.Step{}, false, err
	}
	var found store.Step
	for _, st := range steps {
		if st.Parent == f.parent && st.Round == f.round && st.Workflow == f.wf.Name && st.StepID == s.ID &&
			st.Status != store.StepSuperseded && st.ID > found.ID {
			found = st
		}
	}
	return found, found.ID != 0, nil
}
