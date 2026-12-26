package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Yud/minimill/connectorsdk"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Watching merge requests. Each poll fetches every watched merge request's
// state, its reviewers and its approvals, compares them with the snapshot
// in the cursor, and reports what changed: the pipeline on the newest
// commit finishing, a reviewer's new verdict, the merge request merged or
// closed. The cursor is that snapshot, so the connector keeps no state of
// its own.

// Event types.
const (
	EventPipeline   = "gitlab.pipeline.completed"
	EventReview     = "gitlab.review.submitted"
	EventMerged     = "gitlab.mr.merged"
	EventClosed     = "gitlab.mr.closed"
	EventConflicted = "gitlab.mr.conflicted"
)

// mrRef is a merge request's reference: gitlab:{project}!{iid}.
var mrRef = regexp.MustCompile(`^gitlab:([A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+)!([0-9]+)$`)

// mrSnapshot is what the cursor keeps of a merge request.
type mrSnapshot struct {
	// SHA is the newest commit, and CI its pipeline's state: pending,
	// success, failure, or none.
	SHA string `json:"sha"`
	CI  string `json:"ci"`
	// State is opened, merged, closed or locked.
	State string `json:"state"`
	// Reviews are each reviewer's verdict, and Count how many verdicts
	// were reported, so each event has an id of its own.
	Reviews map[string]string `json:"reviews,omitempty"`
	Count   int               `json:"count,omitempty"`
	// Note is the newest note's id, so newer ones are reported.
	Note int64 `json:"note,omitempty"`
	// Mergeable is mergeable or conflicting, the last known: a status
	// GitLab hasn't worked out yet leaves it as it was. Conflict is the
	// "sha:base_sha" of the conflict last seen, empty when there is none,
	// so a conflict is reported once.
	Mergeable string `json:"mergeable,omitempty"`
	Conflict  string `json:"conflict,omitempty"`
}

// cursor is the poll's cursor: each watched merge request's snapshot, by
// reference.
type cursor struct {
	MRs map[string]mrSnapshot `json:"mrs"`
	// Branches is each watched branch's newest commit seen, Checks its
	// "sha:result", Tags each watched project's tag names, and Repos its
	// merge request marks, all by watch id.
	Branches map[string]string     `json:"branches,omitempty"`
	Checks   map[string]string     `json:"checks,omitempty"`
	Tags     map[string][]string   `json:"tags,omitempty"`
	Repos    map[string]repoCursor `json:"repos,omitempty"`
}

// mr is a merge request as the API returns it.
type mr struct {
	IID          int    `json:"iid"`
	Title        string `json:"title"`
	State        string `json:"state"`
	WebURL       string `json:"web_url"`
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	SHA          string `json:"sha"`
	Author       user   `json:"author"`
	Draft        bool   `json:"draft"`
	UpdatedAt    string `json:"updated_at"`
	Reviewers    []user `json:"reviewers"`
	// DetailedMergeStatus is "conflict" when the merge request can't
	// merge because of conflicts; HasConflicts is the older field, the
	// fallback.
	DetailedMergeStatus string `json:"detailed_merge_status"`
	HasConflicts        bool   `json:"has_conflicts"`
	DiffRefs            *struct {
		BaseSHA string `json:"base_sha"`
	} `json:"diff_refs"`
	HeadPipeline *struct {
		ID     int64  `json:"id"`
		SHA    string `json:"sha"`
		Status string `json:"status"`
		WebURL string `json:"web_url"`
	} `json:"head_pipeline"`
}

type user struct {
	Username string `json:"username"`
}

// Poll reports what changed on the watched merge requests.
func (c *Connector) Poll(ctx context.Context, watches []connectorsdk.Watch, raw json.RawMessage) (connectorsdk.PollResult, error) {
	var last cursor
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &last); err != nil {
			return connectorsdk.PollResult{}, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "gitlab: cursor: %v", err)
		}
	}
	next := cursor{MRs: map[string]mrSnapshot{}}
	events := []connectorsdk.Event{}
	for _, w := range watches {
		if w.Query != "" {
			if w.Current {
				continue
			}
			evs, err := c.pollQuery(ctx, w, last, &next)
			if err != nil {
				return connectorsdk.PollResult{}, err
			}
			events = append(events, evs...)
			continue
		}
		m := mrRef.FindStringSubmatch(w.Resource)
		if m == nil {
			continue // only merge requests and queries can be watched
		}
		repo := m[1]
		iid, _ := strconv.Atoi(m[2])
		cur, err := c.fetch(ctx, repo, iid)
		if connectorsdk.KindOf(err) == connectorsdk.ErrNotFound {
			continue // gone, or no longer visible: forget it
		}
		if err != nil {
			return connectorsdk.PollResult{}, err
		}
		prev, seen := last.MRs[w.Resource]
		snap, evs := compare(w.Resource, repo, cur, prev, seen, w.Since)
		next.MRs[w.Resource] = snap
		wanted := map[string]bool{}
		for _, e := range w.Events {
			wanted[e] = true
		}
		for _, e := range evs {
			if !wanted[e.Type] {
				continue
			}
			if err := c.fill(ctx, repo, cur, &e); err != nil {
				return connectorsdk.PollResult{}, err
			}
			events = append(events, e)
		}
	}
	b, err := json.Marshal(next)
	if err != nil {
		return connectorsdk.PollResult{}, err
	}
	return connectorsdk.PollResult{Events: events, Cursor: b}, nil
}

// pollQuery polls a query watch, and records what to keep in next.
func (c *Connector) pollQuery(ctx context.Context, w connectorsdk.Watch, last cursor, next *cursor) ([]connectorsdk.Event, error) {
	switch {
	case w.Query == QueryBranch && slices.Contains(w.Events, EventBranchUpdated):
		ev, sha, err := c.pollBranch(ctx, w, last.Branches[w.ID])
		if err != nil {
			return nil, err
		}
		if sha != "" {
			if next.Branches == nil {
				next.Branches = map[string]string{}
			}
			next.Branches[w.ID] = sha
		}
		if ev != nil {
			return []connectorsdk.Event{*ev}, nil
		}
	case w.Query == QueryBranchChecks && slices.Contains(w.Events, EventBranchChecks):
		ev, mark, err := c.pollBranchChecks(ctx, w, last.Checks[w.ID])
		if err != nil {
			return nil, err
		}
		if mark != "" {
			if next.Checks == nil {
				next.Checks = map[string]string{}
			}
			next.Checks[w.ID] = mark
		}
		if ev != nil {
			return []connectorsdk.Event{*ev}, nil
		}
	case w.Query == QueryTags && slices.Contains(w.Events, EventTagCreated):
		prev, seen := last.Tags[w.ID]
		evs, tags, err := c.pollTags(ctx, w, prev, seen)
		if err != nil {
			return nil, err
		}
		if tags != nil {
			if next.Tags == nil {
				next.Tags = map[string][]string{}
			}
			next.Tags[w.ID] = tags
		}
		return evs, nil
	case w.Query == QueryMRs:
		var prev *repoCursor
		if p, ok := last.Repos[w.ID]; ok {
			prev = &p
		}
		evs, rc, err := c.pollMRs(ctx, w, prev)
		if err != nil {
			return nil, err
		}
		if rc != nil {
			if next.Repos == nil {
				next.Repos = map[string]repoCursor{}
			}
			next.Repos[w.ID] = *rc
		}
		return evs, nil
	}
	return nil, nil
}

// current is what a poll fetched about a merge request.
type current struct {
	mr mr
	// reviews are the verdicts by username: approved, requested_changes,
	// reviewed, or unreviewed.
	reviews map[string]string
	// notes are the newest notes, newest first.
	notes []note
}

func (c *Connector) fetch(ctx context.Context, repo string, iid int) (current, error) {
	api := c.client()
	path := fmt.Sprintf("%s/merge_requests/%d", project(repo), iid)
	var cur current
	if err := api.Do(ctx, http.MethodGet, path, nil, &cur.mr); err != nil {
		return current{}, err
	}
	var reviewers []struct {
		User  user   `json:"user"`
		State string `json:"state"`
	}
	if err := api.Do(ctx, http.MethodGet, path+"/reviewers", nil, &reviewers); err != nil {
		return current{}, err
	}
	var approvals struct {
		ApprovedBy []struct {
			User user `json:"user"`
		} `json:"approved_by"`
	}
	if err := api.Do(ctx, http.MethodGet, path+"/approvals", nil, &approvals); err != nil {
		return current{}, err
	}
	npath := path + "/notes?sort=desc&order_by=created_at&per_page=50"
	if err := api.Do(ctx, http.MethodGet, npath, nil, &cur.notes); err != nil {
		return current{}, err
	}
	cur.reviews = map[string]string{}
	for _, r := range reviewers {
		cur.reviews[r.User.Username] = r.State
	}
	// Anyone may approve, reviewer or not.
	for _, a := range approvals.ApprovedBy {
		cur.reviews[a.User.Username] = "approved"
	}
	return cur, nil
}

// verdicts are the reviewer states that are a review, in code_host's
// words.
var verdicts = map[string]string{"approved": "approved", "requested_changes": "changes_requested", "reviewed": "commented"}

// compare returns a merge request's snapshot and the events since the
// last one. The first time one is seen, its reviewers' verdicts are
// reported when it was linked to a work item (since), as Minimill links
// the merge requests it opens at once; with no since they're only
// recorded, so one linked late doesn't replay old reviews. A pipeline
// that already finished and a merge request already merged or closed are
// reported: a fast pipeline can finish before the first poll.
func compare(ref, repo string, cur current, prev mrSnapshot, seen bool, since time.Time) (mrSnapshot, []connectorsdk.Event) {
	m := cur.mr
	snap := mrSnapshot{SHA: m.SHA, CI: "none", State: m.State, Reviews: cur.reviews, Count: prev.Count, Note: prev.Note,
		Mergeable: prev.Mergeable, Conflict: prev.Conflict}
	base := map[string]any{"key": ref, "repo": repo, "number": m.IID, "url": m.WebURL, "title": m.Title, "branch": m.SourceBranch, "base": m.TargetBranch}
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

	// The pipeline counts only when it ran on the newest commit.
	if p := m.HeadPipeline; p != nil && p.SHA == m.SHA {
		snap.CI = pipelineState(p.Status)
	}
	if (snap.CI == "success" || snap.CI == "failure") && (!seen || prev.SHA != snap.SHA || prev.CI != snap.CI) {
		out = append(out, event(fmt.Sprintf("pipeline:%s:%s", snap.SHA, snap.CI), EventPipeline,
			map[string]any{"sha": snap.SHA, "conclusion": snap.CI, "failed_checks": []string{}, "pipeline_url": m.HeadPipeline.WebURL}))
	}

	for _, n := range cur.notes {
		snap.Note = max(snap.Note, n.ID)
	}
	if seen || !since.IsZero() {
		// Feedback is a reviewer's new verdict, or a new note. A person
		// has one event per poll: their verdict as it is now, or else a
		// comment. A new note from someone who has a verdict is a new
		// round of it, so it's reported with the same verdict.
		people := map[string]string{} // by username: the verdict this poll, or "" for a note
		for _, name := range slices.Sorted(maps.Keys(cur.reviews)) {
			if v, ok := verdicts[cur.reviews[name]]; ok && prev.Reviews[name] != cur.reviews[name] {
				people[name] = v
			}
		}
		for _, n := range cur.notes {
			if n.System || isOwn(n.Body) || strings.TrimSpace(n.Body) == "" {
				continue
			}
			if seen && n.ID <= prev.Note || !seen && !createdAfter(n.CreatedAt, since) {
				continue
			}
			if _, ok := people[n.Author.Username]; !ok {
				people[n.Author.Username] = ""
			}
		}
		for _, name := range slices.Sorted(maps.Keys(people)) {
			state := people[name]
			if state == "" {
				state = "commented"
				if v, ok := verdicts[cur.reviews[name]]; ok {
					state = v
				}
			}
			snap.Count++
			out = append(out, event(fmt.Sprintf("review:%d", snap.Count), EventReview,
				map[string]any{"state": state, "author": name, "pr_author": m.Author.Username, "body": "", "review_url": m.WebURL}))
		}
	}

	// Only an open merge request can conflict.
	if snap.State == "opened" {
		switch mergeableOf(m) {
		case "mergeable":
			snap.Mergeable, snap.Conflict = "mergeable", ""
		case "conflicting":
			baseSHA := ""
			if m.DiffRefs != nil {
				baseSHA = m.DiffRefs.BaseSHA
			}
			snap.Mergeable = "conflicting"
			snap.Conflict = m.SHA + ":" + baseSHA
			if snap.Conflict != prev.Conflict {
				out = append(out, event("conflict:"+snap.Conflict, EventConflicted,
					map[string]any{"sha": m.SHA, "base_sha": baseSHA}))
			}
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

// fill adds what an event needs another call for, once it's reported:
// a failed pipeline's job names, a review's newest comment.
func (c *Connector) fill(ctx context.Context, repo string, cur current, e *connectorsdk.Event) error {
	var payload map[string]any
	if err := json.Unmarshal(e.Payload, &payload); err != nil {
		return err
	}
	switch {
	case e.Type == EventPipeline && payload["conclusion"] == "failure":
		jobs, err := c.failedJobs(ctx, repo, cur.mr.HeadPipeline.ID)
		if err != nil {
			return err
		}
		names := []string{}
		for _, j := range jobs {
			names = append(names, j.Name)
		}
		payload["failed_checks"] = names
	case e.Type == EventReview:
		payload["body"] = newestNote(cur.notes, payload["author"].(string))
		payload["author_can_write"] = c.canWrite(ctx, repo, payload["author"].(string))
	default:
		return nil
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	e.Payload = b
	return nil
}

// newestNote is a user's newest comment among the notes (newest first), or
// empty. GitLab's own notes and Minimill's are left out.
func newestNote(notes []note, username string) string {
	for _, n := range notes {
		if !n.System && !isOwn(n.Body) && n.Author.Username == username {
			return n.Body
		}
	}
	return ""
}

// createdAfter says a note's time is after t. A time that can't be read
// is not.
func createdAfter(s string, t time.Time) bool {
	at, err := time.Parse(time.RFC3339, s)
	return err == nil && at.After(t)
}

// mergeableOf is mergeable, conflicting or unknown. GitLab's detailed
// merge status is conflict for a conflict; checking, unchecked and the
// like mean it isn't worked out yet. Without a detailed status,
// has_conflicts decides.
func mergeableOf(m mr) string {
	switch m.DetailedMergeStatus {
	case "conflict":
		return "conflicting"
	case "":
		if m.HasConflicts {
			return "conflicting"
		}
		return "mergeable"
	case "checking", "unchecked", "preparing", "approvals_syncing":
		return "unknown"
	}
	return "mergeable"
}

// pipelineState is a pipeline's status as the snapshot keeps it. A
// canceled pipeline failed; one waiting for someone to start a manual
// job, or skipped, hasn't finished.
func pipelineState(status string) string {
	switch status {
	case "success":
		return "success"
	case "failed", "canceled":
		return "failure"
	case "skipped", "manual":
		return "none"
	}
	return "pending"
}
