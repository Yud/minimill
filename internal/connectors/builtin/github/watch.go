package github

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"github.com/Yud/minimill/connectorsdk"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Watching PRs. Each poll fetches the current state of
// every watched PR in one GraphQL query, compares it with the snapshot in
// the cursor, and reports what changed: CI finishing on the head commit, a
// new review, the PR merged or closed. The cursor is that snapshot, so the
// connector keeps no state of its own.

// Event types.
const (
	EventChecks     = "github.checks.completed"
	EventReview     = "github.review.submitted"
	EventMerged     = "github.pr.merged"
	EventClosed     = "github.pr.closed"
	EventConflicted = "github.pr.conflicted"
	// EventBranchUpdated is a query event: QueryBranch's watch reports it.
	EventBranchUpdated = "github.branch.updated"
)

// QueryBranch is the query that watches a branch's newest commit. Its
// input is the repo and the branch; without one, it's the repo's default.
const QueryBranch = "branch.head"

// prRef is a PR's reference: github:{owner}/{repo}#{number}.
var prRef = regexp.MustCompile(`^github:([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#([0-9]+)$`)

// prsPerQuery caps one GraphQL query's PRs; more are fetched in several.
const prsPerQuery = 50

// prSnapshot is what the cursor keeps of a PR.
type prSnapshot struct {
	// SHA is the head commit, and CI its checks' state: pending,
	// success, failure, or none.
	SHA string `json:"sha"`
	CI  string `json:"ci"`
	// Review is the newest review's id, so newer ones are reported.
	Review int64 `json:"review,omitempty"`
	// Comment is the newest plain comment's id, likewise.
	Comment int64 `json:"comment,omitempty"`
	// State is open, merged or closed.
	State string `json:"state"`
	// Mergeable is mergeable or conflicting, the last known: GitHub's
	// UNKNOWN (not worked out yet) leaves it as it was. Conflict is the
	// "sha:base_sha" of the conflict last seen, empty when there is none,
	// so a conflict is reported once.
	Mergeable string `json:"mergeable,omitempty"`
	Conflict  string `json:"conflict,omitempty"`
}

// cursor is the poll's cursor: each watched PR's snapshot, by reference.
type cursor struct {
	PRs map[string]prSnapshot `json:"prs"`
	// Branches is each watched branch's newest commit seen, by watch id.
	Branches map[string]string `json:"branches,omitempty"`
	// Checks is each watched branch's "sha:result" last seen. Tags is each
	// watched repo's tag names, and Repos its PR marks, by watch id.
	Checks map[string]string     `json:"checks,omitempty"`
	Tags   map[string][]string   `json:"tags,omitempty"`
	Repos  map[string]repoCursor `json:"repos,omitempty"`
}

// pr is a PR as the GraphQL query returns it.
type pr struct {
	Number      int    `json:"number"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	State       string `json:"state"` // OPEN, CLOSED, MERGED
	HeadRefName string `json:"headRefName"`
	BaseRefName string `json:"baseRefName"`
	HeadRefOid  string `json:"headRefOid"`
	BaseRefOid  string `json:"baseRefOid"`
	Mergeable   string `json:"mergeable"` // MERGEABLE, CONFLICTING, UNKNOWN
	Author      *actor `json:"author"`
	Reviews     struct {
		Nodes []reviewNode `json:"nodes"`
	} `json:"reviews"`
	// Comments are the plain comments in the PR's conversation.
	Comments struct {
		Nodes []reviewNode `json:"nodes"`
	} `json:"comments"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				Oid    string `json:"oid"`
				Rollup *struct {
					State    string `json:"state"`
					Contexts struct {
						Nodes []struct {
							Typename   string `json:"__typename"`
							Name       string `json:"name"`
							Conclusion string `json:"conclusion"`
							Context    string `json:"context"`
							State      string `json:"state"`
						} `json:"nodes"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

// reviewNode is a review as the GraphQL query returns it.
type reviewNode struct {
	DatabaseID  int64  `json:"databaseId"`
	State       string `json:"state"`
	Body        string `json:"body"`
	URL         string `json:"url"`
	Author      *actor `json:"author"`
	SubmittedAt string `json:"submittedAt"`
	// CreatedAt is a plain comment's time; it stands in for SubmittedAt.
	CreatedAt string `json:"createdAt"`
	// comment says it came from plainComments.
	comment bool
}

// CommentMarker is the hidden note pr.comment adds to a comment's body. The
// connector skips comments that have it: they're Minimill's own.
const CommentMarker = "<!-- minimill:comment -->"

// isOwn says a comment was posted by pr.comment.
func isOwn(body string) bool { return strings.Contains(body, CommentMarker) }

// plainComments are a PR's conversation comments, as reviews with the state
// COMMENTED, without Minimill's own.
func plainComments(p pr) []reviewNode {
	var out []reviewNode
	for _, c := range p.Comments.Nodes {
		if isOwn(c.Body) {
			continue
		}
		c.State, c.SubmittedAt = "COMMENTED", c.CreatedAt
		out = append(out, c)
	}
	return out
}

// hasVerdict says a review approves or asks for changes, rather than
// only commenting.
func hasVerdict(state string) bool { return state == "APPROVED" || state == "CHANGES_REQUESTED" }

// actor is a GitHub account; nil when it was deleted.
type actor struct {
	Login string `json:"login"`
}

func (a *actor) login() string {
	if a == nil {
		return ""
	}
	return a.Login
}

const prFields = `number url title state headRefName baseRefName headRefOid baseRefOid mergeable author { login }
reviews(last: 20) { nodes { databaseId state body url author { login } submittedAt } }
comments(last: 20) { nodes { databaseId body url author { login } createdAt } }
commits(last: 1) { nodes { commit { oid statusCheckRollup { state contexts(first: 50) { nodes { __typename ... on CheckRun { name conclusion } ... on StatusContext { context state } } } } } } }`

// Poll reports what changed on the watched PRs.
func (c *Connector) Poll(ctx context.Context, watches []connectorsdk.Watch, raw json.RawMessage) (connectorsdk.PollResult, error) {
	var last cursor
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &last); err != nil {
			return connectorsdk.PollResult{}, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "github: cursor: %v", err)
		}
	}
	type watched struct {
		ref         string
		owner, repo string
		number      int
		wanted      map[string]bool
		since       time.Time
	}
	var ws []watched
	for _, w := range watches {
		m := prRef.FindStringSubmatch(w.Resource)
		if m == nil {
			continue // only PRs can be watched, for now
		}
		n, _ := strconv.Atoi(m[3])
		wanted := map[string]bool{}
		for _, e := range w.Events {
			wanted[e] = true
		}
		ws = append(ws, watched{ref: w.Resource, owner: m[1], repo: m[2], number: n, wanted: wanted, since: w.Since})
	}

	next := cursor{PRs: map[string]prSnapshot{}, Branches: map[string]string{}}
	events := []connectorsdk.Event{}
	for _, w := range watches {
		if w.Current {
			continue
		}
		switch {
		case w.Query == QueryBranch && slices.Contains(w.Events, EventBranchUpdated):
			ev, sha, err := c.pollBranch(ctx, w, last.Branches[w.ID])
			if err != nil {
				return connectorsdk.PollResult{}, err
			}
			if sha != "" {
				next.Branches[w.ID] = sha
			}
			if ev != nil {
				events = append(events, *ev)
			}
		case w.Query == QueryBranchChecks && slices.Contains(w.Events, EventBranchChecks):
			ev, mark, err := c.pollBranchChecks(ctx, w, last.Checks[w.ID])
			if err != nil {
				return connectorsdk.PollResult{}, err
			}
			if mark != "" {
				if next.Checks == nil {
					next.Checks = map[string]string{}
				}
				next.Checks[w.ID] = mark
			}
			if ev != nil {
				events = append(events, *ev)
			}
		case w.Query == QueryTags && slices.Contains(w.Events, EventTagCreated):
			prev, seen := last.Tags[w.ID]
			evs, tags, err := c.pollTags(ctx, w, prev, seen)
			if err != nil {
				return connectorsdk.PollResult{}, err
			}
			if tags != nil {
				if next.Tags == nil {
					next.Tags = map[string][]string{}
				}
				next.Tags[w.ID] = tags
			}
			events = append(events, evs...)
		case w.Query == QueryPRs:
			var prev *repoCursor
			if p, ok := last.Repos[w.ID]; ok {
				prev = &p
			}
			evs, rc, err := c.pollPRs(ctx, w, prev)
			if err != nil {
				return connectorsdk.PollResult{}, err
			}
			if rc != nil {
				if next.Repos == nil {
					next.Repos = map[string]repoCursor{}
				}
				next.Repos[w.ID] = *rc
			}
			events = append(events, evs...)
		}
	}
	for start := 0; start < len(ws); start += prsPerQuery {
		chunk := ws[start:min(start+prsPerQuery, len(ws))]
		var q strings.Builder
		q.WriteString("query(")
		vars := map[string]any{}
		for i := range chunk {
			if i > 0 {
				q.WriteString(", ")
			}
			fmt.Fprintf(&q, "$o%d: String!, $r%d: String!, $n%d: Int!", i, i, i)
			vars[fmt.Sprintf("o%d", i)], vars[fmt.Sprintf("r%d", i)], vars[fmt.Sprintf("n%d", i)] = chunk[i].owner, chunk[i].repo, chunk[i].number
		}
		q.WriteString(") {\n")
		for i := range chunk {
			fmt.Fprintf(&q, "p%d: repository(owner: $o%d, name: $r%d) { pullRequest(number: $n%d) { %s } }\n", i, i, i, i, prFields)
		}
		q.WriteString("}")
		got, err := c.graphql(ctx, q.String(), vars)
		if err != nil {
			return connectorsdk.PollResult{}, err
		}
		for i, w := range chunk {
			p := got[fmt.Sprintf("p%d", i)]
			if p == nil {
				// Gone, or no longer visible: forget it.
				continue
			}
			prev, seen := last.PRs[w.ref]
			snap, evs := compare(w.ref, w.owner+"/"+w.repo, *p, prev, seen, w.since)
			next.PRs[w.ref] = snap
			for _, e := range evs {
				if w.wanted[e.Type] {
					if e.Type == EventReview {
						e = c.withWriteAccess(ctx, w.owner+"/"+w.repo, e)
					}
					events = append(events, e)
				}
			}
		}
	}
	b, err := json.Marshal(next)
	if err != nil {
		return connectorsdk.PollResult{}, err
	}
	return connectorsdk.PollResult{Events: events, Cursor: b}, nil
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

// head is a branch's newest commit. gone says the repo or the branch
// doesn't exist.
type head struct {
	repo, branch, sha, url string
	gone                   bool
}

// branchHead finds the newest commit of the branch a watch's input names,
// the repo's default branch when it names none. It returns nil when the
// input can't be read.
func (c *Connector) branchHead(ctx context.Context, w connectorsdk.Watch) (*head, error) {
	repo, branch, ok := watchRepo(w)
	if !ok {
		return nil, nil
	}
	if branch == "" {
		var r struct {
			DefaultBranch string `json:"default_branch"`
		}
		err := c.client().Do(ctx, http.MethodGet, "/repos/"+repo, nil, &r)
		if connectorsdk.KindOf(err) == connectorsdk.ErrNotFound {
			return &head{gone: true}, nil
		}
		if err != nil {
			return nil, err
		}
		branch = r.DefaultBranch
	}
	var got struct {
		Commit struct {
			SHA     string `json:"sha"`
			HTMLURL string `json:"html_url"`
		} `json:"commit"`
	}
	err := c.client().Do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/branches/%s", repo, url.PathEscape(branch)), nil, &got)
	if connectorsdk.KindOf(err) == connectorsdk.ErrNotFound {
		return &head{gone: true}, nil
	}
	if err != nil {
		return nil, err
	}
	return &head{repo: repo, branch: branch, sha: got.Commit.SHA, url: got.Commit.HTMLURL}, nil
}

// repoName is a repo as owner/name.
var repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// withWriteAccess adds author_can_write to a review event's payload: whether
// the reviewer can push to the repo. Workflows only act on reviews from people who can.
func (c *Connector) withWriteAccess(ctx context.Context, repo string, e connectorsdk.Event) connectorsdk.Event {
	var payload map[string]any
	if json.Unmarshal(e.Payload, &payload) != nil {
		return e
	}
	author, _ := payload["author"].(string)
	payload["author_can_write"] = c.canWrite(ctx, repo, author)
	if b, err := json.Marshal(payload); err == nil {
		e.Payload = b
	}
	return e
}

// compare returns a PR's snapshot and the events since the last one.
// The first time a PR is seen, the reviews submitted after since (when
// it was linked to a work item) are reported and older ones only
// recorded, so a review in the minute before the first poll isn't lost
// and a PR linked late doesn't replay old ones. With no since, every
// review is only recorded. CI that already finished, a conflict and a PR
// already merged or closed are reported: fast CI can finish before the
// first poll.
func compare(ref, repo string, p pr, prev prSnapshot, seen bool, since time.Time) (prSnapshot, []connectorsdk.Event) {
	snap := prSnapshot{SHA: p.HeadRefOid, CI: "none", State: strings.ToLower(p.State), Review: prev.Review, Comment: prev.Comment, Mergeable: prev.Mergeable, Conflict: prev.Conflict}
	base := map[string]any{"key": ref, "repo": repo, "number": p.Number, "url": p.URL, "title": p.Title, "branch": p.HeadRefName, "base": p.BaseRefName}
	event := func(id, typ string, extra map[string]any) connectorsdk.Event {
		payload := map[string]any{}
		for k, v := range base {
			payload[k] = v
		}
		for k, v := range extra {
			payload[k] = v
		}
		b, _ := json.Marshal(payload)
		return connectorsdk.Event{ID: ref + ":" + id, Type: typ, Resource: ref, Links: []string{ref}, Payload: b}
	}
	var out []connectorsdk.Event

	var failed []string
	snap.CI, failed = checksOf(p)
	if (snap.CI == "success" || snap.CI == "failure") && (!seen || prev.SHA != snap.SHA || prev.CI != snap.CI) {
		if failed == nil {
			failed = []string{}
		}
		out = append(out, event(fmt.Sprintf("checks:%s:%s", snap.SHA, snap.CI), EventChecks,
			map[string]any{"sha": snap.SHA, "conclusion": snap.CI, "failed_checks": failed}))
	}

	var fresh []reviewNode
	for _, r := range p.Reviews.Nodes {
		// A pending review already has the id it keeps once submitted, and
		// its author sees it (here, the account Minimill polls with). It
		// mustn't move the mark, or submitting it would look old.
		if r.State == "PENDING" {
			continue
		}
		if r.DatabaseID <= snap.Review && seen {
			continue
		}
		if r.DatabaseID > snap.Review {
			snap.Review = r.DatabaseID
		}
		if !seen && !submittedAfter(r.SubmittedAt, since) {
			continue
		}
		fresh = append(fresh, r)
	}
	// Plain comments count as feedback, like a review with no verdict.
	for _, r := range plainComments(p) {
		if r.DatabaseID <= snap.Comment && seen {
			continue
		}
		if r.DatabaseID > snap.Comment {
			snap.Comment = r.DatabaseID
		}
		if !seen && !submittedAfter(r.SubmittedAt, since) {
			continue
		}
		r.comment = true
		fresh = append(fresh, r)
	}
	slices.SortStableFunc(fresh, func(a, b reviewNode) int {
		return cmp.Or(cmp.Compare(a.SubmittedAt, b.SubmittedAt), cmp.Compare(a.DatabaseID, b.DatabaseID))
	})
	// One event per person per check: a verdict beats a comment, and
	// among the same kind the newest wins.
	var reviews []reviewNode
	for _, r := range fresh {
		i := slices.IndexFunc(reviews, func(x reviewNode) bool { return x.Author.login() == r.Author.login() })
		if i < 0 {
			reviews = append(reviews, r)
		} else if hasVerdict(r.State) || !hasVerdict(reviews[i].State) {
			reviews[i] = r
		}
	}
	for _, r := range reviews {
		id := fmt.Sprintf("review:%d", r.DatabaseID)
		if r.comment {
			id = fmt.Sprintf("comment:%d", r.DatabaseID)
		}
		out = append(out, event(id, EventReview,
			map[string]any{"state": strings.ToLower(r.State), "author": r.Author.login(), "pr_author": p.Author.login(), "body": r.Body, "review_url": r.URL}))
	}

	switch p.Mergeable {
	case "MERGEABLE":
		snap.Mergeable, snap.Conflict = "mergeable", ""
	case "CONFLICTING":
		snap.Mergeable = "conflicting"
		snap.Conflict = p.HeadRefOid + ":" + p.BaseRefOid
		if snap.Conflict != prev.Conflict {
			out = append(out, event("conflict:"+snap.Conflict, EventConflicted,
				map[string]any{"sha": p.HeadRefOid, "base_sha": p.BaseRefOid}))
		}
	}

	if snap.State != prev.State || !seen {
		switch snap.State {
		case "merged":
			out = append(out, event("merged", EventMerged, nil))
		case "closed":
			out = append(out, event("closed", EventClosed, nil))
		}
	}
	return snap, out
}

// submittedAfter says a review's submittedAt is after since; false when
// since is unknown or the time doesn't parse.
func submittedAfter(at string, since time.Time) bool {
	if since.IsZero() {
		return false
	}
	t, err := time.Parse(time.RFC3339, at)
	return err == nil && t.After(since)
}

// checksOf is how CI went on a PR's newest commit: success, failure,
// pending or none, and the checks that failed.
func checksOf(p pr) (string, []string) {
	n := p.Commits.Nodes
	if len(n) == 0 || n[0].Commit.Rollup == nil {
		return "none", nil
	}
	r := n[0].Commit.Rollup
	ci := "pending"
	switch r.State {
	case "SUCCESS":
		ci = "success"
	case "FAILURE", "ERROR":
		ci = "failure"
	}
	var failed []string
	for _, x := range r.Contexts.Nodes {
		switch {
		case x.Typename == "CheckRun" && isFailedConclusion(x.Conclusion):
			failed = append(failed, x.Name)
		case x.Typename == "StatusContext" && (x.State == "FAILURE" || x.State == "ERROR"):
			failed = append(failed, x.Context)
		}
	}
	return ci, failed
}

func isFailedConclusion(c string) bool {
	switch c {
	case "FAILURE", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE":
		return true
	}
	return false
}

// graphql runs a query of aliased repositories and returns each alias's
// pull request, nil where GitHub found none.
func (c *Connector) graphql(ctx context.Context, query string, vars map[string]any) (map[string]*pr, error) {
	var res struct {
		Data map[string]*struct {
			PullRequest *pr `json:"pullRequest"`
		} `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := c.gqlClient().Do(ctx, http.MethodPost, "", map[string]any{"query": query, "variables": vars}, &res); err != nil {
		return nil, err
	}
	for _, e := range res.Errors {
		// A PR or repo that's gone is null in data; anything else fails
		// the poll.
		if e.Type != "NOT_FOUND" {
			return nil, connectorsdk.Errorf(connectorsdk.ErrUnavailable, "github: %s", e.Message)
		}
	}
	out := map[string]*pr{}
	for alias, repo := range res.Data {
		if repo != nil {
			out[alias] = repo.PullRequest
		}
	}
	return out, nil
}

// graphqlURL is the GraphQL endpoint for a REST API root: api.github.com's
// /graphql, or a GitHub Enterprise Server's /api/graphql.
func graphqlURL(api string) string {
	api = strings.TrimRight(api, "/")
	if root, ok := strings.CutSuffix(api, "/api/v3"); ok {
		return root + "/api/graphql"
	}
	return api + "/graphql"
}
