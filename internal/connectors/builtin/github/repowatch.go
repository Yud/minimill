package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/Yud/minimill/connectorsdk"
)

// Watching a whole repo: its PRs, the CI on a branch, and its tags. Each
// is a query watch whose input is the repo (and the branch). The cursor
// keeps what the last poll saw, by watch id.

// Event types about the repo.
const (
	EventPROpened          = "github.pr.opened"
	EventPRReady           = "github.pr.ready"
	EventPRUpdated         = "github.pr.updated"
	EventPRReviewRequested = "github.pr.review_requested"
	EventBranchChecks      = "github.branch.checks_completed"
	EventTagCreated        = "github.tag.created"
)

// The queries that serve them.
const (
	QueryPRs          = "repo.prs"
	QueryBranchChecks = "branch.checks"
	QueryTags         = "repo.tags"
)

// Pages are 100 long. A poll reads at most this many pages of a list.
const maxPages = 5

// repoCursor is what a repo.prs watch keeps between polls.
type repoCursor struct {
	// Last is the newest PR number seen, and Updated the newest updated_at.
	Last    int    `json:"last"`
	Updated string `json:"updated,omitempty"`
	// PRs are the open PRs seen, by number: what's needed to tell when
	// one becomes ready, gets commits or a review request.
	PRs map[int]prMark `json:"prs,omitempty"`
}

type prMark struct {
	SHA       string `json:"sha"`
	Draft     bool   `json:"draft,omitempty"`
	Requested bool   `json:"requested,omitempty"`
}

// restPR is a PR as the REST list returns it.
type restPR struct {
	Number    int    `json:"number"`
	HTMLURL   string `json:"html_url"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Draft     bool   `json:"draft"`
	MergedAt  string `json:"merged_at"`
	UpdatedAt string `json:"updated_at"`
	User      *actor `json:"user"`
	Head      struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
	Requested []actor `json:"requested_reviewers"`
}

func (p restPR) state() string {
	if p.MergedAt != "" {
		return "merged"
	}
	return p.State
}

// watchRepo reads the repo and branch from a query watch's input.
func watchRepo(w connectorsdk.Watch) (repo, branch string, ok bool) {
	var in struct {
		Repo   string `json:"repo"`
		Branch string `json:"branch"`
	}
	if json.Unmarshal(w.Input, &in) != nil || !repoName.MatchString(in.Repo) {
		return "", "", false
	}
	return in.Repo, in.Branch, true
}

// listPRs lists a repo's PRs, newest first by created or updated, and
// stops before the first one stop says is already seen.
func (c *Connector) listPRs(ctx context.Context, repo, sort, state string, perPage int, stop func(restPR) bool) ([]restPR, error) {
	var out []restPR
	for page := 1; page <= maxPages; page++ {
		q := url.Values{"state": {state}, "sort": {sort}, "direction": {"desc"}, "per_page": {fmt.Sprint(perPage)}, "page": {fmt.Sprint(page)}}
		var got []restPR
		if err := c.client().Do(ctx, http.MethodGet, "/repos/"+repo+"/pulls?"+q.Encode(), nil, &got); err != nil {
			return nil, err
		}
		for _, p := range got {
			if stop != nil && stop(p) {
				return out, nil
			}
			out = append(out, p)
		}
		if len(got) < perPage {
			break
		}
	}
	return out, nil
}

// pollPRs reports the PRs opened since the last poll, in whatever state
// they are now, and the changes to PRs already known. The first time, it
// only records. Several changes to a PR between two polls are one event.
// It returns the cursor to keep: the old one when the poll fails, nil
// when the repo is gone.
func (c *Connector) pollPRs(ctx context.Context, w connectorsdk.Watch, prev *repoCursor) ([]connectorsdk.Event, *repoCursor, error) {
	repo, _, ok := watchRepo(w)
	if !ok {
		return nil, prev, nil
	}
	events, next, err := c.pollPRsOf(ctx, w, repo, prev)
	if connectorsdk.KindOf(err) == connectorsdk.ErrNotFound {
		return nil, nil, nil // gone: forget it
	}
	if err != nil {
		return nil, prev, err
	}
	return events, next, nil
}

func (c *Connector) pollPRsOf(ctx context.Context, w connectorsdk.Watch, repo string, prev *repoCursor) ([]connectorsdk.Event, *repoCursor, error) {
	wants := func(t string) bool { return slices.Contains(w.Events, t) }
	var me string
	requested := func(p restPR) bool {
		if !wants(EventPRReviewRequested) {
			return false
		}
		if me == "" {
			var u struct {
				Login string `json:"login"`
			}
			if err := c.client().Do(ctx, http.MethodGet, "/user", nil, &u); err == nil {
				me = u.Login
			}
		}
		return me != "" && slices.ContainsFunc(p.Requested, func(a actor) bool { return strings.EqualFold(a.Login, me) })
	}
	mark := func(p restPR) prMark {
		return prMark{SHA: p.Head.SHA, Draft: p.Draft, Requested: requested(p)}
	}
	event := func(id, typ string, p restPR, extra map[string]any) connectorsdk.Event {
		payload := map[string]any{
			"key": fmt.Sprintf("github:%s#%d", repo, p.Number), "repo": repo, "number": p.Number, "url": p.HTMLURL, "title": p.Title,
			"branch": p.Head.Ref, "base": p.Base.Ref, "draft": p.Draft, "author": p.User.login(), "state": p.state(),
		}
		for k, v := range extra {
			payload[k] = v
		}
		b, _ := json.Marshal(payload)
		return connectorsdk.Event{ID: fmt.Sprintf("%s#%d:%s", repo, p.Number, id), Type: typ, Payload: b, Watches: []string{w.ID}}
	}

	if prev == nil {
		// First sight: record the open PRs and the newest number.
		next := &repoCursor{PRs: map[int]prMark{}}
		open, err := c.listPRs(ctx, repo, "updated", "open", 100, nil)
		if err != nil {
			return nil, nil, err
		}
		for _, p := range open {
			next.PRs[p.Number] = mark(p)
			next.Last = max(next.Last, p.Number)
			next.Updated = max(next.Updated, p.UpdatedAt)
		}
		var newest []restPR
		q := "/repos/" + repo + "/pulls?state=all&sort=created&direction=desc&per_page=1"
		if err := c.client().Do(ctx, http.MethodGet, q, nil, &newest); err != nil {
			return nil, nil, err
		}
		for _, p := range newest {
			next.Last = max(next.Last, p.Number)
			next.Updated = max(next.Updated, p.UpdatedAt)
		}
		return nil, next, nil
	}

	next := &repoCursor{Last: prev.Last, Updated: prev.Updated, PRs: map[int]prMark{}}
	for n, m := range prev.PRs {
		next.PRs[n] = m
	}
	var events []connectorsdk.Event
	// Opened: every PR numbered above the last seen, in any state.
	fresh, err := c.listPRs(ctx, repo, "created", "all", 100, func(p restPR) bool { return p.Number <= prev.Last })
	if err != nil {
		return nil, nil, err
	}
	isNew := map[int]bool{}
	for _, p := range slices.Backward(fresh) {
		isNew[p.Number] = true
		next.Last = max(next.Last, p.Number)
		next.Updated = max(next.Updated, p.UpdatedAt)
		if p.state() == "open" {
			m := mark(p)
			next.PRs[p.Number] = m
			if m.Requested {
				events = append(events, event("review_requested:"+p.UpdatedAt, EventPRReviewRequested, p, nil))
			}
		}
		if wants(EventPROpened) {
			events = append(events, event("opened", EventPROpened, p, nil))
		}
	}
	// Changed: PRs updated since the last poll that were already known.
	if wants(EventPRReady) || wants(EventPRUpdated) || wants(EventPRReviewRequested) {
		changed, err := c.listPRs(ctx, repo, "updated", "all", 100, func(p restPR) bool { return p.UpdatedAt < prev.Updated })
		if err != nil {
			return nil, nil, err
		}
		for _, p := range slices.Backward(changed) {
			next.Updated = max(next.Updated, p.UpdatedAt)
			if isNew[p.Number] {
				continue
			}
			old, known := prev.PRs[p.Number]
			if p.state() != "open" {
				delete(next.PRs, p.Number)
				continue
			}
			m := mark(p)
			next.PRs[p.Number] = m
			if !known {
				continue // older than the trigger, or reopened: only recorded
			}
			if old.Draft && !p.Draft && wants(EventPRReady) {
				events = append(events, event("ready:"+p.UpdatedAt, EventPRReady, p, nil))
			}
			if old.SHA != p.Head.SHA && wants(EventPRUpdated) {
				events = append(events, event("updated:"+p.Head.SHA, EventPRUpdated, p, map[string]any{"sha": p.Head.SHA, "previous_sha": old.SHA}))
			}
			if m.Requested && !old.Requested {
				events = append(events, event("review_requested:"+p.UpdatedAt, EventPRReviewRequested, p, nil))
			}
		}
	}
	return events, next, nil
}

// pollTags reports the tags that weren't there at the last poll. The
// first time, it only records them.
func (c *Connector) pollTags(ctx context.Context, w connectorsdk.Watch, prev []string, seen bool) ([]connectorsdk.Event, []string, error) {
	repo, _, ok := watchRepo(w)
	if !ok {
		return nil, prev, nil
	}
	type tag struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	var all []tag
	for page := 1; page <= maxPages; page++ {
		var got []tag
		path := fmt.Sprintf("/repos/%s/tags?per_page=100&page=%d", repo, page)
		if err := c.client().Do(ctx, http.MethodGet, path, nil, &got); err != nil {
			if connectorsdk.KindOf(err) == connectorsdk.ErrNotFound {
				return nil, nil, nil // gone: forget it
			}
			return nil, prev, err
		}
		all = append(all, got...)
		if len(got) < 100 {
			break
		}
	}
	var events []connectorsdk.Event
	names := make([]string, 0, len(all))
	for _, t := range all {
		names = append(names, t.Name)
		if seen && !slices.Contains(prev, t.Name) {
			payload, _ := json.Marshal(map[string]any{"repo": repo, "tag": t.Name, "sha": t.Commit.SHA, "url": "https://github.com/" + repo + "/releases/tag/" + url.PathEscape(t.Name)})
			events = append(events, connectorsdk.Event{ID: repo + ":tag:" + t.Name, Type: EventTagCreated, Payload: payload, Watches: []string{w.ID}})
		}
	}
	return events, names, nil
}

// pollBranchChecks reports CI finishing on a branch's newest commit, once
// per commit and result. The first time, it only records. It returns the
// "sha:result" to keep: empty when the branch is gone.
func (c *Connector) pollBranchChecks(ctx context.Context, w connectorsdk.Watch, prev string) (*connectorsdk.Event, string, error) {
	h, err := c.branchHead(ctx, w)
	if err != nil {
		return nil, "", err
	}
	if h == nil {
		return nil, prev, nil
	}
	if h.gone {
		return nil, "", nil
	}
	var runs struct {
		CheckRuns []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		} `json:"check_runs"`
	}
	if err := c.client().Do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/commits/%s/check-runs?per_page=100", h.repo, h.sha), nil, &runs); err != nil {
		return nil, "", err
	}
	var status struct {
		Statuses []struct {
			Context string `json:"context"`
			State   string `json:"state"`
		} `json:"statuses"`
	}
	if err := c.client().Do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/commits/%s/status", h.repo, h.sha), nil, &status); err != nil {
		return nil, "", err
	}
	conclusion, failed := "none", []string{}
	if len(runs.CheckRuns)+len(status.Statuses) > 0 {
		conclusion = "success"
		for _, r := range runs.CheckRuns {
			switch {
			case r.Status != "completed":
				conclusion = "pending"
			case isFailedConclusion(strings.ToUpper(r.Conclusion)):
				failed = append(failed, r.Name)
			}
		}
		for _, s := range status.Statuses {
			switch s.State {
			case "failure", "error":
				failed = append(failed, s.Context)
			case "pending":
				conclusion = "pending"
			}
		}
		if conclusion != "pending" && len(failed) > 0 {
			conclusion = "failure"
		}
	}
	now := h.sha + ":" + conclusion
	if prev == "" || prev == now || (conclusion != "success" && conclusion != "failure") {
		return nil, now, nil
	}
	payload, _ := json.Marshal(map[string]any{"repo": h.repo, "branch": h.branch, "sha": h.sha, "conclusion": conclusion, "failed_checks": failed, "url": h.url})
	return &connectorsdk.Event{
		ID: h.repo + ":" + h.branch + ":checks:" + h.sha + ":" + conclusion, Type: EventBranchChecks,
		Payload: payload, Watches: []string{w.ID},
	}, now, nil
}

const prCommentInput = `{
  "type": "object",
  "required": ["repo", "number", "body"],
  "additionalProperties": false,
  "properties": {
    "repo":   {"type": "string", "pattern": "^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$", "description": "owner/name"},
    "number": {"type": "integer", "minimum": 1},
    "body":   {"type": "string", "minLength": 1}
  }
}`

const prCommentOutput = `{
  "type": "object",
  "required": ["url"],
  "properties": {"url": {"type": "string"}}
}`

const repoOnlyInput = `{
  "type": "object",
  "required": ["repo"],
  "additionalProperties": false,
  "properties": {
    "repo": {"type": "string", "pattern": "^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$", "description": "owner/name"}
  }
}`

const repoPRFields = prProperties + `,
    "draft":  {"type": "boolean"},
    "author": {"type": "string", "description": "the login of who opened the PR"},
    "state":  {"type": "string", "enum": ["open", "merged", "closed"], "description": "the PR's state when reported"}`

const repoPRSchema = `{"type": "object", "properties": {` + repoPRFields + `}}`

const prUpdatedSchema = `{"type": "object", "properties": {` + repoPRFields + `,
    "sha":          {"type": "string", "description": "the PR's newest commit"},
    "previous_sha": {"type": "string", "description": "its newest commit at the check before"}}}`

const branchChecksSchema = `{"type": "object", "properties": {
    "repo":          {"type": "string", "description": "owner/name"},
    "branch":        {"type": "string"},
    "sha":           {"type": "string", "description": "the commit CI ran on"},
    "conclusion":    {"type": "string", "enum": ["success", "failure"]},
    "failed_checks": {"type": "array", "items": {"type": "string"}},
    "url":           {"type": "string", "description": "the commit's page"}}}`

const tagCreatedSchema = `{"type": "object", "properties": {
    "repo": {"type": "string", "description": "owner/name"},
    "tag":  {"type": "string"},
    "sha":  {"type": "string", "description": "the commit the tag points to"},
    "url":  {"type": "string", "description": "the tag's page"}}}`

const repoPRExample = `{"key": "github:acme/billing#481", "repo": "acme/billing", "number": 481, "url": "https://github.com/acme/billing/pull/481",
  "title": "Add rate limiting to /login", "branch": "feature/rate-limit", "base": "main", "draft": false, "author": "lee", "state": "open"}`

const prUpdatedExample = `{"key": "github:acme/billing#481", "repo": "acme/billing", "number": 481, "url": "https://github.com/acme/billing/pull/481",
  "title": "Add rate limiting to /login", "branch": "feature/rate-limit", "base": "main", "draft": false, "author": "lee", "state": "open",
  "sha": "9f2c1e7", "previous_sha": "4b8a0d3"}`

const branchChecksExample = `{"repo": "acme/billing", "branch": "main", "sha": "9f2c1e7", "conclusion": "failure", "failed_checks": ["test (ubuntu)"],
  "url": "https://github.com/acme/billing/commit/9f2c1e7"}`

const tagCreatedExample = `{"repo": "acme/billing", "tag": "v1.4.0", "sha": "9f2c1e7", "url": "https://github.com/acme/billing/releases/tag/v1.4.0"}`
