package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/Yud/minimill/connectorsdk"
)

// Watching a whole project: its merge requests, a branch and the pipeline
// on it, and its tags. Each is a query watch whose input is the project
// (and the branch). The cursor keeps what the last poll saw, by watch id.

// Event types about the project.
const (
	EventBranchUpdated    = "gitlab.branch.updated"
	EventMROpened         = "gitlab.mr.opened"
	EventMRReady          = "gitlab.mr.ready"
	EventMRUpdated        = "gitlab.mr.updated"
	EventMRReviewRequired = "gitlab.mr.review_requested"
	EventBranchChecks     = "gitlab.branch.pipeline_completed"
	EventTagCreated       = "gitlab.tag.created"
)

// The queries that serve them.
const (
	QueryBranch       = "branch.head"
	QueryMRs          = "project.mrs"
	QueryBranchChecks = "branch.pipelines"
	QueryTags         = "project.tags"
)

// Pages are 100 long. A poll reads at most this many pages of a list.
const maxPages = 5

// repoName is a project's path.
var repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)+$`)

// CommentMarker is the hidden note mr.comment adds to a comment's body. The
// connector skips notes that have it: they're Minimill's own.
const CommentMarker = "<!-- minimill:comment -->"

// isOwn says a note was posted by the comment action.
func isOwn(body string) bool { return strings.Contains(body, CommentMarker) }

// repoCursor is what a project.mrs watch keeps between polls.
type repoCursor struct {
	// Last is the newest iid seen, and Updated the newest updated_at.
	Last    int    `json:"last"`
	Updated string `json:"updated,omitempty"`
	// MRs are the open merge requests seen, by iid: what's needed to tell
	// when one becomes ready, gets commits or a review request.
	MRs map[int]mrMark `json:"mrs,omitempty"`
}

type mrMark struct {
	SHA       string `json:"sha"`
	Draft     bool   `json:"draft,omitempty"`
	Requested bool   `json:"requested,omitempty"`
}

// stateOf is a merge request's state in code_host's words.
func stateOf(m mr) string {
	switch m.State {
	case "merged", "closed":
		return m.State
	}
	return "open"
}

// watchRepo reads the project and branch from a query watch's input.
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

// listMRs lists a project's merge requests, newest first by created or
// updated, and stops before the first one stop says is already seen.
func (c *Connector) listMRs(ctx context.Context, repo, orderBy, state string, stop func(mr) bool) ([]mr, error) {
	const perPage = 100
	var out []mr
	for page := 1; page <= maxPages; page++ {
		q := url.Values{"state": {state}, "order_by": {orderBy}, "sort": {"desc"}, "per_page": {fmt.Sprint(perPage)}, "page": {fmt.Sprint(page)}}
		var got []mr
		if err := c.client().Do(ctx, http.MethodGet, project(repo)+"/merge_requests?"+q.Encode(), nil, &got); err != nil {
			return nil, err
		}
		for _, m := range got {
			if stop != nil && stop(m) {
				return out, nil
			}
			out = append(out, m)
		}
		if len(got) < perPage {
			break
		}
	}
	return out, nil
}

// pollMRs reports the merge requests opened since the last poll, in
// whatever state they are now, and the changes to ones already known. The
// first time, it only records. Several changes to one between two polls
// are one event. It returns the cursor to keep: the old one when the poll
// fails, nil when the project is gone.
func (c *Connector) pollMRs(ctx context.Context, w connectorsdk.Watch, prev *repoCursor) ([]connectorsdk.Event, *repoCursor, error) {
	repo, _, ok := watchRepo(w)
	if !ok {
		return nil, prev, nil
	}
	events, next, err := c.pollMRsOf(ctx, w, repo, prev)
	if connectorsdk.KindOf(err) == connectorsdk.ErrNotFound {
		return nil, nil, nil // gone: forget it
	}
	if err != nil {
		return nil, prev, err
	}
	return events, next, nil
}

func (c *Connector) pollMRsOf(ctx context.Context, w connectorsdk.Watch, repo string, prev *repoCursor) ([]connectorsdk.Event, *repoCursor, error) {
	wants := func(t string) bool { return slices.Contains(w.Events, t) }
	var me string
	requested := func(m mr) bool {
		if !wants(EventMRReviewRequired) {
			return false
		}
		if me == "" {
			var u struct {
				Username string `json:"username"`
			}
			if err := c.client().Do(ctx, http.MethodGet, "/user", nil, &u); err == nil {
				me = u.Username
			}
		}
		return me != "" && slices.ContainsFunc(m.Reviewers, func(u user) bool { return strings.EqualFold(u.Username, me) })
	}
	mark := func(m mr) mrMark { return mrMark{SHA: m.SHA, Draft: m.Draft, Requested: requested(m)} }
	event := func(id, typ string, m mr, extra map[string]any) connectorsdk.Event {
		payload := map[string]any{
			"key": ref(repo, m.IID), "repo": repo, "number": m.IID, "url": m.WebURL, "title": m.Title,
			"branch": m.SourceBranch, "base": m.TargetBranch, "draft": m.Draft, "author": m.Author.Username, "state": stateOf(m),
		}
		for k, v := range extra {
			payload[k] = v
		}
		b, _ := json.Marshal(payload)
		return connectorsdk.Event{ID: fmt.Sprintf("%s!%d:%s", repo, m.IID, id), Type: typ, Payload: b, Watches: []string{w.ID}}
	}

	if prev == nil {
		// First sight: record the open merge requests and the newest iid.
		next := &repoCursor{MRs: map[int]mrMark{}}
		open, err := c.listMRs(ctx, repo, "updated_at", "opened", nil)
		if err != nil {
			return nil, nil, err
		}
		for _, m := range open {
			next.MRs[m.IID] = mark(m)
			next.Last = max(next.Last, m.IID)
			next.Updated = max(next.Updated, m.UpdatedAt)
		}
		var newest []mr
		q := project(repo) + "/merge_requests?state=all&order_by=created_at&sort=desc&per_page=1"
		if err := c.client().Do(ctx, http.MethodGet, q, nil, &newest); err != nil {
			return nil, nil, err
		}
		for _, m := range newest {
			next.Last = max(next.Last, m.IID)
			next.Updated = max(next.Updated, m.UpdatedAt)
		}
		return nil, next, nil
	}

	next := &repoCursor{Last: prev.Last, Updated: prev.Updated, MRs: map[int]mrMark{}}
	for n, m := range prev.MRs {
		next.MRs[n] = m
	}
	var events []connectorsdk.Event
	// Opened: every merge request numbered above the last seen, in any state.
	fresh, err := c.listMRs(ctx, repo, "created_at", "all", func(m mr) bool { return m.IID <= prev.Last })
	if err != nil {
		return nil, nil, err
	}
	isNew := map[int]bool{}
	for _, m := range slices.Backward(fresh) {
		isNew[m.IID] = true
		next.Last = max(next.Last, m.IID)
		next.Updated = max(next.Updated, m.UpdatedAt)
		if stateOf(m) == "open" {
			k := mark(m)
			next.MRs[m.IID] = k
			if k.Requested {
				events = append(events, event("review_requested:"+m.UpdatedAt, EventMRReviewRequired, m, nil))
			}
		}
		if wants(EventMROpened) {
			events = append(events, event("opened", EventMROpened, m, nil))
		}
	}
	// Changed: merge requests updated since the last poll that were already known.
	if wants(EventMRReady) || wants(EventMRUpdated) || wants(EventMRReviewRequired) {
		changed, err := c.listMRs(ctx, repo, "updated_at", "all", func(m mr) bool { return m.UpdatedAt < prev.Updated })
		if err != nil {
			return nil, nil, err
		}
		for _, m := range slices.Backward(changed) {
			next.Updated = max(next.Updated, m.UpdatedAt)
			if isNew[m.IID] {
				continue
			}
			old, known := prev.MRs[m.IID]
			if stateOf(m) != "open" {
				delete(next.MRs, m.IID)
				continue
			}
			k := mark(m)
			next.MRs[m.IID] = k
			if !known {
				continue // older than the trigger, or reopened: only recorded
			}
			if old.Draft && !m.Draft && wants(EventMRReady) {
				events = append(events, event("ready:"+m.UpdatedAt, EventMRReady, m, nil))
			}
			if old.SHA != m.SHA && wants(EventMRUpdated) {
				events = append(events, event("updated:"+m.SHA, EventMRUpdated, m, map[string]any{"sha": m.SHA, "previous_sha": old.SHA}))
			}
			if k.Requested && !old.Requested {
				events = append(events, event("review_requested:"+m.UpdatedAt, EventMRReviewRequired, m, nil))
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
			ID string `json:"id"`
		} `json:"commit"`
	}
	var all []tag
	for page := 1; page <= maxPages; page++ {
		var got []tag
		path := fmt.Sprintf("%s/repository/tags?per_page=100&page=%d", project(repo), page)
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
	web := ""
	for _, t := range all {
		names = append(names, t.Name)
		if seen && !slices.Contains(prev, t.Name) {
			if web == "" {
				info, err := c.projectInfo(ctx, repo)
				if err != nil {
					return nil, prev, err
				}
				web = info.WebURL
			}
			payload, _ := json.Marshal(map[string]any{"repo": repo, "tag": t.Name, "sha": t.Commit.ID, "url": web + "/-/tags/" + url.PathEscape(t.Name)})
			events = append(events, connectorsdk.Event{ID: repo + ":tag:" + t.Name, Type: EventTagCreated, Payload: payload, Watches: []string{w.ID}})
		}
	}
	return events, names, nil
}

// projectInfo is what a poll reads of a project itself.
type projectInfo struct {
	DefaultBranch string `json:"default_branch"`
	WebURL        string `json:"web_url"`
}

func (c *Connector) projectInfo(ctx context.Context, repo string) (projectInfo, error) {
	var p projectInfo
	err := c.client().Do(ctx, http.MethodGet, project(repo), nil, &p)
	return p, err
}

// pollBranch checks a branch's newest commit against the last one seen.
// The first time, it only records it, so turning a trigger on doesn't
// start a run for the commit that's already there. When it moved, it
// reports one event for the newest commit, however many came in between.
// It returns the commit to keep in the cursor: empty when the branch is
// gone, and the old one when the watch's input can't be read.
func (c *Connector) pollBranch(ctx context.Context, w connectorsdk.Watch, prev string) (*connectorsdk.Event, string, error) {
	h, err := c.branchHead(ctx, w)
	if err != nil {
		return nil, "", err
	}
	if h == nil {
		return nil, prev, nil
	}
	if h.gone || prev == "" || prev == h.sha {
		return nil, h.sha, nil
	}
	payload, _ := json.Marshal(map[string]any{"repo": h.repo, "branch": h.branch, "sha": h.sha, "previous_sha": prev, "url": h.url})
	return &connectorsdk.Event{
		ID: h.repo + ":" + h.branch + ":" + h.sha, Type: EventBranchUpdated,
		Payload: payload, Watches: []string{w.ID},
	}, h.sha, nil
}

// head is a branch's newest commit. gone says the project or the branch
// doesn't exist.
type head struct {
	repo, branch, sha, url string
	gone                   bool
}

// branchHead finds the newest commit of the branch a watch's input names,
// the project's default branch when it names none. It returns nil when the
// input can't be read.
func (c *Connector) branchHead(ctx context.Context, w connectorsdk.Watch) (*head, error) {
	repo, branch, ok := watchRepo(w)
	if !ok {
		return nil, nil
	}
	if branch == "" {
		info, err := c.projectInfo(ctx, repo)
		if connectorsdk.KindOf(err) == connectorsdk.ErrNotFound {
			return &head{gone: true}, nil
		}
		if err != nil {
			return nil, err
		}
		branch = info.DefaultBranch
	}
	var got struct {
		Commit struct {
			ID     string `json:"id"`
			WebURL string `json:"web_url"`
		} `json:"commit"`
	}
	// The branch's name is one part of the URL: its slashes are encoded.
	err := c.client().Do(ctx, http.MethodGet, project(repo)+"/repository/branches/"+url.PathEscape(branch), nil, &got)
	if connectorsdk.KindOf(err) == connectorsdk.ErrNotFound {
		return &head{gone: true}, nil
	}
	if err != nil {
		return nil, err
	}
	return &head{repo: repo, branch: branch, sha: got.Commit.ID, url: got.Commit.WebURL}, nil
}

// pollBranchChecks reports the pipeline finishing on a branch's newest
// commit, once per commit and result. The first time, it only records. It
// returns the "sha:result" to keep: empty when the branch is gone.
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
	q := url.Values{"sha": {h.sha}, "order_by": {"id"}, "sort": {"desc"}, "per_page": {"1"}}
	var pipelines []pipeline
	if err := c.client().Do(ctx, http.MethodGet, project(h.repo)+"/pipelines?"+q.Encode(), nil, &pipelines); err != nil {
		return nil, "", err
	}
	conclusion := "none"
	if len(pipelines) > 0 {
		conclusion = pipelineState(pipelines[0].Status)
	}
	now := h.sha + ":" + conclusion
	if prev == "" || prev == now || (conclusion != "success" && conclusion != "failure") {
		return nil, now, nil
	}
	failed := []string{}
	if conclusion == "failure" {
		jobs, err := c.failedJobs(ctx, h.repo, pipelines[0].ID)
		if err != nil {
			return nil, "", err
		}
		for _, j := range jobs {
			failed = append(failed, j.Name)
		}
	}
	link := h.url
	if link == "" {
		link = pipelines[0].WebURL
	}
	payload, _ := json.Marshal(map[string]any{"repo": h.repo, "branch": h.branch, "sha": h.sha, "conclusion": conclusion, "failed_checks": failed, "url": link})
	return &connectorsdk.Event{
		ID: h.repo + ":" + h.branch + ":checks:" + h.sha + ":" + conclusion, Type: EventBranchChecks,
		Payload: payload, Watches: []string{w.ID},
	}, now, nil
}

const mrCommentInput = `{
  "type": "object",
  "required": ["repo", "number", "body"],
  "additionalProperties": false,
  "properties": {
    ` + repoProp + `,
    "number": {"type": "integer", "minimum": 1, "description": "the merge request's iid"},
    "body":   {"type": "string", "minLength": 1}
  }
}`

const mrCommentOutput = `{
  "type": "object",
  "required": ["url"],
  "properties": {"url": {"type": "string"}}
}`

const repoOnlyInput = `{
  "type": "object",
  "required": ["repo"],
  "additionalProperties": false,
  "properties": {
    ` + repoProp + `
  }
}`

const branchInput = `{
  "type": "object",
  "required": ["repo"],
  "additionalProperties": false,
  "properties": {
    ` + repoProp + `,
    "branch": {"type": "string", "description": "the branch to watch; empty for the default branch"}
  }
}`

const repoMRFields = mrProperties + `,
    "draft":  {"type": "boolean"},
    "author": {"type": "string", "description": "the username of who opened the merge request"},
    "state":  {"type": "string", "enum": ["open", "merged", "closed"], "description": "the merge request's state when reported"}`

const repoMRSchema = `{"type": "object", "properties": {` + repoMRFields + `}}`

const mrUpdatedSchema = `{"type": "object", "properties": {` + repoMRFields + `,
    "sha":          {"type": "string", "description": "the merge request's newest commit"},
    "previous_sha": {"type": "string", "description": "its newest commit at the check before"}}}`

const branchUpdatedSchema = `{"type": "object", "required": ["repo", "branch", "sha", "previous_sha", "url"], "properties": {
    "repo":         {"type": "string", "description": "the project's path"},
    "branch":       {"type": "string"},
    "sha":          {"type": "string", "description": "the branch's newest commit"},
    "previous_sha": {"type": "string", "description": "its newest commit at the check before"},
    "url":          {"type": "string", "description": "the newest commit's page"}}}`

const branchChecksSchema = `{"type": "object", "properties": {
    "repo":          {"type": "string", "description": "the project's path"},
    "branch":        {"type": "string"},
    "sha":           {"type": "string", "description": "the commit the pipeline ran on"},
    "conclusion":    {"type": "string", "enum": ["success", "failure"]},
    "failed_checks": {"type": "array", "items": {"type": "string"}, "description": "the names of the jobs that failed"},
    "url":           {"type": "string", "description": "the commit's page"}}}`

const tagCreatedSchema = `{"type": "object", "properties": {
    "repo": {"type": "string", "description": "the project's path"},
    "tag":  {"type": "string"},
    "sha":  {"type": "string", "description": "the commit the tag points to"},
    "url":  {"type": "string", "description": "the tag's page"}}}`

const repoMRExample = `{"key": "gitlab:acme/billing!481", "repo": "acme/billing", "number": 481, "url": "https://gitlab.com/acme/billing/-/merge_requests/481",
  "title": "Add rate limiting to /login", "branch": "feature/rate-limit", "base": "main", "draft": false, "author": "lee", "state": "open"}`

const mrUpdatedExample = `{"key": "gitlab:acme/billing!481", "repo": "acme/billing", "number": 481, "url": "https://gitlab.com/acme/billing/-/merge_requests/481",
  "title": "Add rate limiting to /login", "branch": "feature/rate-limit", "base": "main", "draft": false, "author": "lee", "state": "open",
  "sha": "9f2c1e7", "previous_sha": "4b8a0d3"}`

const branchUpdatedExample = `{"repo": "acme/billing", "branch": "main", "sha": "9f2c1e7", "previous_sha": "4b8a0d3",
  "url": "https://gitlab.com/acme/billing/-/commit/9f2c1e7"}`

const branchChecksExample = `{"repo": "acme/billing", "branch": "main", "sha": "9f2c1e7", "conclusion": "failure", "failed_checks": ["test"],
  "url": "https://gitlab.com/acme/billing/-/commit/9f2c1e7"}`

const tagCreatedExample = `{"repo": "acme/billing", "tag": "v1.4.0", "sha": "9f2c1e7", "url": "https://gitlab.com/acme/billing/-/tags/v1.4.0"}`
