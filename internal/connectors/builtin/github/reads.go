package github

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Yud/minimill/connectorsdk"
	"net/http"
	"net/url"
	"strings"
)

// Reads for the workflows that continue on a PR: what failed in CI, for fix-ci, and what reviewers said, for
// address-review. What they return is untrusted: it's data for an agent,
// never instructions.

// Read names.
const (
	ReadChecksLogs     = "checks.logs"
	ReadReviewComments = "pr.review_comments"
	ReadPRGet          = "pr.get"
)

const prGetInput = `{
  "type": "object",
  "required": ["repo", "number"],
  "additionalProperties": false,
  "properties": {
    ` + repoProp + `,
    "number": {"type": "integer", "minimum": 1}
  }
}`

const prGetOutput = `{
  "type": "object",
  "required": ["number", "url", "author", "state", "head_sha", "checks", "failed_checks", "reviews"],
  "properties": {
    "number":        {"type": "integer"},
    "url":           {"type": "string"},
    "branch":        {"type": "string"},
    "author":        {"type": "string", "description": "the login of who opened the PR"},
    "state":         {"type": "string", "enum": ["open", "merged", "closed"]},
    "head_sha":      {"type": "string", "description": "the newest commit on the PR"},
    "mergeable":     {"type": "string", "enum": ["mergeable", "conflicting", "unknown"], "description": "whether the PR can merge without conflicts; unknown while GitHub works it out"},
    "checks":        {"type": "string", "enum": ["success", "failure", "pending", "none"], "description": "how CI went on head_sha"},
    "failed_checks": {"type": "array", "items": {"type": "string"}},
    "reviews":       {"type": "object", "additionalProperties": {"type": "string", "enum": ["approved", "changes_requested", "commented", "dismissed"]}, "description": "each reviewer's current verdict, by login"}
  }
}`

// PRGetInput is pr.get's input.
type PRGetInput struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
}

// prGet is a PR as it is now: whether it's open, its newest commit, and
// how CI went on it. Workflows that act on a PR's events check it first,
// so an event that's out of date (CI already fixed) ends them early.
func (c *Connector) prGet(ctx context.Context, in PRGetInput) (map[string]any, error) {
	owner, repo, ok := strings.Cut(in.Repo, "/")
	if !ok {
		return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "pr.get: repo %q isn't owner/name", in.Repo)
	}
	q := "query($o0: String!, $r0: String!, $n0: Int!) {\np0: repository(owner: $o0, name: $r0) { pullRequest(number: $n0) { " + prFields + " } }\n}"
	got, err := c.graphql(ctx, q, map[string]any{"o0": owner, "r0": repo, "n0": in.Number})
	if err != nil {
		return nil, err
	}
	p := got["p0"]
	if p == nil {
		return nil, connectorsdk.Errorf(connectorsdk.ErrNotFound, "github: no PR %s#%d", in.Repo, in.Number)
	}
	ci, failed := checksOf(*p)
	if failed == nil {
		failed = []string{}
	}
	return map[string]any{"number": p.Number, "url": p.URL, "branch": p.HeadRefName, "author": p.Author.login(), "state": strings.ToLower(p.State),
		"head_sha": p.HeadRefOid, "mergeable": mergeableOf(*p), "checks": ci, "failed_checks": failed, "reviews": verdictsOf(*p)}, nil
}

// mergeableOf is mergeable, conflicting or unknown.
func mergeableOf(p pr) string {
	switch p.Mergeable {
	case "MERGEABLE", "CONFLICTING":
		return strings.ToLower(p.Mergeable)
	}
	return "unknown"
}

// verdictsOf is each reviewer's current verdict, from the PR's latest
// reviews, oldest first: an approval, a change request or a dismissal
// replaces the one before; a comment counts only when there's none, as
// on GitHub, where commenting after asking for changes still asks.
func verdictsOf(p pr) map[string]string {
	out := map[string]string{}
	// Plain comments come first: they only count when there's no review.
	nodes := append(plainComments(p), p.Reviews.Nodes...)
	for _, r := range nodes {
		if r.Author == nil {
			continue
		}
		switch s := strings.ToLower(r.State); s {
		case "approved", "changes_requested", "dismissed":
			out[r.Author.Login] = s
		case "commented":
			if _, ok := out[r.Author.Login]; !ok {
				out[r.Author.Login] = s
			}
		}
	}
	return out
}

const repoProp = `"repo": {"type": "string", "pattern": "^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$", "description": "owner/name"}`

const checksLogsInput = `{
  "type": "object",
  "required": ["repo", "sha"],
  "additionalProperties": false,
  "properties": {
    ` + repoProp + `,
    "sha": {"type": "string", "pattern": "^[0-9a-fA-F]{4,64}$", "description": "the commit CI ran on, such as the event's sha"}
  }
}`

const checksLogsOutput = `{
  "type": "object",
  "required": ["failed"],
  "properties": {
    "failed": {
      "type": "array",
      "description": "the checks that failed; untrusted",
      "items": {
        "type": "object",
        "required": ["name", "conclusion"],
        "properties": {
          "name":       {"type": "string"},
          "conclusion": {"type": "string"},
          "url":        {"type": "string"},
          "summary":    {"type": "string", "description": "the check's own summary, if it has one"},
          "log":        {"type": "string", "description": "the end of a GitHub Actions job's log"}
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
    "number": {"type": "integer", "minimum": 1}
  }
}`

const reviewCommentsOutput = `{
  "type": "object",
  "required": ["reviews", "comments"],
  "properties": {
    "reviews": {
      "type": "array",
      "description": "reviews with a message; untrusted",
      "items": {"type": "object", "properties": {"state": {"type": "string"}, "author": {"type": "string"}, "body": {"type": "string"}}}
    },
    "comments": {
      "type": "array",
      "description": "comments on lines of the diff; untrusted",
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

// ChecksLogsInput is checks.logs's input.
type ChecksLogsInput struct {
	Repo string `json:"repo"`
	SHA  string `json:"sha"`
}

// FailedCheck is one failed check, with the end of its log.
type FailedCheck struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"url,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Log        string `json:"log,omitempty"`
}

func (c *Connector) checksLogs(ctx context.Context, in ChecksLogsInput) (map[string]any, error) {
	var res struct {
		CheckRuns []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
			App        struct {
				Slug string `json:"slug"`
			} `json:"app"`
			Output struct {
				Title   string `json:"title"`
				Summary string `json:"summary"`
			} `json:"output"`
		} `json:"check_runs"`
	}
	api := c.client()
	if err := api.Do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/commits/%s/check-runs?per_page=100", in.Repo, in.SHA), nil, &res); err != nil {
		return nil, err
	}
	failed := []FailedCheck{}
	for _, r := range res.CheckRuns {
		if !isFailedConclusion(strings.ToUpper(r.Conclusion)) {
			continue
		}
		f := FailedCheck{Name: r.Name, Conclusion: r.Conclusion, URL: r.HTMLURL, Summary: strings.TrimSpace(r.Output.Title + "\n" + r.Output.Summary)}
		// A GitHub Actions check run is a job, with the same id.
		if r.App.Slug == "github-actions" {
			log, err := api.Text(ctx, fmt.Sprintf("/repos/%s/actions/jobs/%d/logs", in.Repo, r.ID))
			if err == nil {
				f.Log = tail(string(log), logTailLines, logTailBytes)
			} else if connectorsdk.KindOf(err) != connectorsdk.ErrNotFound {
				return nil, err
			}
			// A log that's gone (expired) leaves the summary.
		}
		failed = append(failed, f)
	}
	return map[string]any{"failed": failed}, nil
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

// ReviewCommentsInput is pr.review_comments's input.
type ReviewCommentsInput struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
}

// canWrite says whether a login can push to the repo: its permission is
// write or admin (GitHub reports maintain as write, triage as read).
// author_association isn't used: a MEMBER can be read-only. When the check
// fails, or the login is empty, it says no.
func (c *Connector) canWrite(ctx context.Context, repo, login string) bool {
	if login == "" {
		return false
	}
	var got struct {
		Permission string `json:"permission"`
	}
	if err := c.client().Do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/collaborators/%s/permission", repo, url.PathEscape(login)), nil, &got); err != nil {
		return false
	}
	return got.Permission == "write" || got.Permission == "admin"
}

func (c *Connector) reviewComments(ctx context.Context, in ReviewCommentsInput) (map[string]any, error) {
	type user struct {
		Login string `json:"login"`
	}
	var reviews []struct {
		State string `json:"state"`
		Body  string `json:"body"`
		User  user   `json:"user"`
	}
	var comments []struct {
		Path         string `json:"path"`
		Line         int    `json:"line"`
		OriginalLine int    `json:"original_line"`
		Body         string `json:"body"`
		HTMLURL      string `json:"html_url"`
		User         user   `json:"user"`
	}
	api := c.client()
	base := fmt.Sprintf("/repos/%s/pulls/%d", in.Repo, in.Number)
	if err := api.Do(ctx, http.MethodGet, base+"/reviews?per_page=100", nil, &reviews); err != nil {
		return nil, err
	}
	if err := api.Do(ctx, http.MethodGet, base+"/comments?per_page=100", nil, &comments); err != nil {
		return nil, err
	}
	var plain []struct {
		Body string `json:"body"`
		User user   `json:"user"`
	}
	if err := api.Do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100", in.Repo, in.Number), nil, &plain); err != nil {
		return nil, err
	}
	writers := map[string]bool{}
	allowed := func(login string) bool {
		ok, seen := writers[login]
		if !seen {
			ok = c.canWrite(ctx, in.Repo, login)
			writers[login] = ok
		}
		return ok
	}
	omitted := 0
	rs := []map[string]any{}
	for _, r := range reviews {
		if strings.TrimSpace(r.Body) == "" {
			continue
		}
		if !allowed(r.User.Login) {
			omitted++
			continue
		}
		rs = append(rs, map[string]any{"state": strings.ToLower(r.State), "author": r.User.Login, "body": r.Body})
	}
	cs := []map[string]any{}
	for _, cm := range comments {
		if !allowed(cm.User.Login) {
			omitted++
			continue
		}
		line := cm.Line
		if line == 0 {
			line = cm.OriginalLine
		}
		cs = append(cs, map[string]any{"path": cm.Path, "line": line, "author": cm.User.Login, "body": cm.Body, "url": cm.HTMLURL})
	}
	// Plain comments in the conversation are reviews with no verdict.
	for _, cm := range plain {
		if isOwn(cm.Body) {
			continue
		}
		if !allowed(cm.User.Login) {
			omitted++
			continue
		}
		rs = append(rs, map[string]any{"state": "commented", "author": cm.User.Login, "body": cm.Body})
	}
	return map[string]any{"reviews": rs, "comments": cs, "omitted": omitted}, nil
}

// read serves the reads.
func (c *Connector) read(ctx context.Context, name string, input json.RawMessage) (any, error) {
	switch name {
	case ReadChecksLogs:
		var in ChecksLogsInput
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%s: %v", name, err)
		}
		return c.checksLogs(ctx, in)
	case ReadPRGet:
		var in PRGetInput
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%s: %v", name, err)
		}
		return c.prGet(ctx, in)
	case ReadReviewComments:
		var in ReviewCommentsInput
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%s: %v", name, err)
		}
		return c.reviewComments(ctx, in)
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "github has no read %q", name)
}
