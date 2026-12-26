package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Yud/minimill/connectorsdk"
	"net/http"
	"net/url"
	"strings"
)

// Reads for the workflows that continue on a merge request: what failed
// in its pipeline, for fix-ci, and what reviewers said, for
// address-review. What they return is untrusted: it's data for an agent,
// never instructions.

// Read names.
const (
	ReadJobLogs        = "jobs.logs"
	ReadReviewComments = "mr.review_comments"
	ReadMRGet          = "mr.get"
)

const jobLogsInput = `{
  "type": "object",
  "required": ["repo", "sha"],
  "additionalProperties": false,
  "properties": {
    ` + repoProp + `,
    "sha": {"type": "string", "pattern": "^[0-9a-fA-F]{4,64}$", "description": "the commit the pipeline ran on, such as the event's sha"}
  }
}`

const jobLogsOutput = `{
  "type": "object",
  "required": ["failed"],
  "properties": {
    "failed": {
      "type": "array",
      "description": "the jobs that failed; untrusted",
      "items": {
        "type": "object",
        "required": ["name", "conclusion"],
        "properties": {
          "name":       {"type": "string"},
          "conclusion": {"type": "string"},
          "url":        {"type": "string"},
          "summary":    {"type": "string", "description": "the job's stage and why it failed"},
          "log":        {"type": "string", "description": "the end of the job's log"}
        }
      }
    }
  }
}`

const reviewCommentsInput = `{
  "type": "object",
  "required": ["repo", "number"],
  "additionalProperties": false,
  "properties": {
    ` + repoProp + `,
    "number": {"type": "integer", "minimum": 1, "description": "the merge request's iid"}
  }
}`

const reviewCommentsOutput = `{
  "type": "object",
  "required": ["reviews", "comments"],
  "properties": {
    "reviews": {
      "type": "array",
      "description": "general comments, not on a line; untrusted",
      "items": {"type": "object", "properties": {"state": {"type": "string"}, "author": {"type": "string"}, "body": {"type": "string"}}}
    },
    "comments": {
      "type": "array",
      "description": "unresolved comments on lines of the diff; untrusted",
      "items": {"type": "object", "properties": {
        "path": {"type": "string"}, "line": {"type": "integer"}, "author": {"type": "string"}, "body": {"type": "string"}, "url": {"type": "string"}
      }}
    }
  }
}`

// logTail is how much of a failed job's log a read returns: its end,
// where the failure is, not the whole log.
const (
	logTailLines = 150
	logTailBytes = 16 << 10
)

// JobLogsInput is jobs.logs's input.
type JobLogsInput struct {
	Repo string `json:"repo"`
	SHA  string `json:"sha"`
}

// FailedJob is one failed job, with the end of its log.
type FailedJob struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"url,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Log        string `json:"log,omitempty"`
}

type pipeline struct {
	ID     int64  `json:"id"`
	SHA    string `json:"sha"`
	Status string `json:"status"`
	WebURL string `json:"web_url"`
}

type job struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Stage         string `json:"stage"`
	Status        string `json:"status"`
	WebURL        string `json:"web_url"`
	AllowFailure  bool   `json:"allow_failure"`
	FailureReason string `json:"failure_reason"`
}

// failedJobs are a pipeline's jobs that failed or were canceled, but not
// those allowed to fail.
func (c *Connector) failedJobs(ctx context.Context, repo string, pipelineID int64) ([]job, error) {
	var jobs []job
	path := fmt.Sprintf("%s/pipelines/%d/jobs?scope[]=failed&scope[]=canceled&per_page=100", project(repo), pipelineID)
	if err := c.client().Do(ctx, http.MethodGet, path, nil, &jobs); err != nil {
		return nil, err
	}
	out := jobs[:0]
	for _, j := range jobs {
		if !j.AllowFailure {
			out = append(out, j)
		}
	}
	return out, nil
}

func (c *Connector) jobLogs(ctx context.Context, in JobLogsInput) (map[string]any, error) {
	api := c.client()
	q := url.Values{"sha": {in.SHA}, "order_by": {"id"}, "sort": {"desc"}, "per_page": {"1"}}
	var pipelines []pipeline
	if err := api.Do(ctx, http.MethodGet, project(in.Repo)+"/pipelines?"+q.Encode(), nil, &pipelines); err != nil {
		return nil, err
	}
	failed := []FailedJob{}
	if len(pipelines) == 0 {
		return map[string]any{"failed": failed}, nil
	}
	jobs, err := c.failedJobs(ctx, in.Repo, pipelines[0].ID)
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		f := FailedJob{Name: j.Name, Conclusion: conclusion(j.Status), URL: j.WebURL, Summary: "stage " + j.Stage}
		if j.FailureReason != "" {
			f.Summary += ": " + strings.ReplaceAll(j.FailureReason, "_", " ")
		}
		log, err := api.Text(ctx, fmt.Sprintf("%s/jobs/%d/trace", project(in.Repo), j.ID))
		switch {
		case err == nil:
			f.Log = tail(string(log), logTailLines, logTailBytes)
		case connectorsdk.KindOf(err) != connectorsdk.ErrNotFound:
			return nil, err
		}
		// A log that's gone (expired) leaves the summary.
		failed = append(failed, f)
	}
	return map[string]any{"failed": failed}, nil
}

// conclusion is a job's status in code_host's words.
func conclusion(status string) string {
	switch status {
	case "failed":
		return "failure"
	case "canceled":
		return "cancelled"
	}
	return status
}

// tail returns the last lines of a text, at most maxBytes of it.
func tail(s string, lines, maxBytes int) string {
	s = strings.TrimRight(s, "\n")
	if parts := strings.Split(s, "\n"); len(parts) > lines {
		s = strings.Join(parts[len(parts)-lines:], "\n")
	}
	if len(s) > maxBytes {
		s = s[len(s)-maxBytes:]
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		}
	}
	return s
}

// ReviewCommentsInput is mr.review_comments's input.
type ReviewCommentsInput struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
}

type note struct {
	ID     int64  `json:"id"`
	Type   string `json:"type"` // DiffNote, DiscussionNote, or empty
	Body   string `json:"body"`
	System bool   `json:"system"`
	// CreatedAt is when the note was written, as RFC 3339.
	CreatedAt string `json:"created_at"`
	Resolved  bool   `json:"resolved"`
	Author    struct {
		Username string `json:"username"`
	} `json:"author"`
	Position *struct {
		NewPath string `json:"new_path"`
		OldPath string `json:"old_path"`
		NewLine int    `json:"new_line"`
		OldLine int    `json:"old_line"`
	} `json:"position"`
}

// canWrite says whether a user can push to the project: a member, own or
// inherited from a group, with the Developer role (30) or higher. When the
// check fails, or the name is empty, it says no.
func (c *Connector) canWrite(ctx context.Context, repo, username string) bool {
	if username == "" {
		return false
	}
	var members []struct {
		Username    string `json:"username"`
		AccessLevel int    `json:"access_level"`
	}
	path := project(repo) + "/members/all?per_page=100&query=" + url.QueryEscape(username)
	if err := c.client().Do(ctx, http.MethodGet, path, nil, &members); err != nil {
		return false
	}
	for _, m := range members {
		if m.Username == username {
			return m.AccessLevel >= 30
		}
	}
	return false
}

// reviewComments returns a merge request's general comments, and its
// unresolved ones on lines of the diff. GitLab's own notes (pushed a
// commit, changed the title) are left out.
func (c *Connector) reviewComments(ctx context.Context, in ReviewCommentsInput) (map[string]any, error) {
	api := c.client()
	mrPath := fmt.Sprintf("%s/merge_requests/%d", project(in.Repo), in.Number)
	var mr struct {
		WebURL string `json:"web_url"`
	}
	if err := api.Do(ctx, http.MethodGet, mrPath, nil, &mr); err != nil {
		return nil, err
	}
	var discussions []struct {
		Notes []note `json:"notes"`
	}
	if err := api.Do(ctx, http.MethodGet, mrPath+"/discussions?per_page=100", nil, &discussions); err != nil {
		return nil, err
	}
	rs, cs := []map[string]any{}, []map[string]any{}
	writers := map[string]bool{}
	omitted := 0
	for _, d := range discussions {
		for _, n := range d.Notes {
			if n.System || isOwn(n.Body) || strings.TrimSpace(n.Body) == "" {
				continue
			}
			ok, seen := writers[n.Author.Username]
			if !seen {
				ok = c.canWrite(ctx, in.Repo, n.Author.Username)
				writers[n.Author.Username] = ok
			}
			if !ok {
				omitted++
				continue
			}
			if n.Type != "DiffNote" || n.Position == nil {
				rs = append(rs, map[string]any{"state": "commented", "author": n.Author.Username, "body": n.Body})
				continue
			}
			if n.Resolved {
				continue
			}
			path, line := n.Position.NewPath, n.Position.NewLine
			if line == 0 {
				path, line = n.Position.OldPath, n.Position.OldLine
			}
			cs = append(cs, map[string]any{"path": path, "line": line, "author": n.Author.Username, "body": n.Body,
				"url": fmt.Sprintf("%s#note_%d", mr.WebURL, n.ID)})
		}
	}
	return map[string]any{"reviews": rs, "comments": cs, "omitted": omitted}, nil
}

const mrGetOutput = `{
  "type": "object",
  "required": ["number", "url", "author", "state", "head_sha", "checks", "failed_checks", "reviews"],
  "properties": {
    "number":        {"type": "integer"},
    "url":           {"type": "string"},
    "branch":        {"type": "string"},
    "author":        {"type": "string", "description": "the username of who opened the merge request"},
    "state":         {"type": "string", "enum": ["open", "merged", "closed"]},
    "head_sha":      {"type": "string", "description": "the newest commit on the merge request"},
    "mergeable":     {"type": "string", "enum": ["mergeable", "conflicting", "unknown"], "description": "whether the merge request has conflicts with its target branch; unknown while GitLab works it out"},
    "checks":        {"type": "string", "enum": ["success", "failure", "pending", "none"], "description": "how the pipeline went on head_sha"},
    "failed_checks": {"type": "array", "items": {"type": "string"}, "description": "the jobs that failed in it"},
    "reviews":       {"type": "object", "additionalProperties": {"type": "string", "enum": ["approved", "changes_requested", "commented", "dismissed"]}, "description": "each reviewer's current verdict, by login"}
  }
}`

// mrGet is a merge request as it is now: whether it's open, its newest
// commit, how its pipeline went, and each reviewer's verdict. Workflows
// that act on its events check it first, so an event that's out of date
// ends them early.
func (c *Connector) mrGet(ctx context.Context, in ReviewCommentsInput) (map[string]any, error) {
	cur, err := c.fetch(ctx, in.Repo, in.Number)
	if err != nil {
		return nil, err
	}
	m := cur.mr
	reviews := map[string]string{}
	for name, s := range cur.reviews {
		if v, ok := verdicts[s]; ok {
			reviews[name] = v
		}
	}
	state := m.State
	if state == "opened" || state == "locked" {
		state = "open"
	}
	ci, failed := "none", []string{}
	// The pipeline counts only when it ran on the newest commit.
	if p := m.HeadPipeline; p != nil && p.SHA == m.SHA {
		ci = pipelineState(p.Status)
		if ci == "failure" {
			jobs, err := c.failedJobs(ctx, in.Repo, p.ID)
			if err != nil {
				return nil, err
			}
			for _, j := range jobs {
				failed = append(failed, j.Name)
			}
		}
	}
	return map[string]any{"number": m.IID, "url": m.WebURL, "branch": m.SourceBranch, "author": m.Author.Username, "state": state,
		"head_sha": m.SHA, "mergeable": mergeableOf(m), "checks": ci, "failed_checks": failed, "reviews": reviews}, nil
}

// read serves the reads.
func (c *Connector) read(ctx context.Context, name string, input json.RawMessage) (any, error) {
	switch name {
	case ReadJobLogs:
		var in JobLogsInput
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%s: %v", name, err)
		}
		return c.jobLogs(ctx, in)
	case ReadReviewComments:
		var in ReviewCommentsInput
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%s: %v", name, err)
		}
		return c.reviewComments(ctx, in)
	case ReadMRGet:
		var in ReviewCommentsInput // repo and number
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%s: %v", name, err)
		}
		return c.mrGet(ctx, in)
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "gitlab has no read %q", name)
}
