package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/httpapi"
	"github.com/Yud/minimill/internal/connectors/builtin/ticketwatch"
)

// ownFooter is the closing line of a comment Minimill posts. Jira keeps no
// hidden note in a comment and keeps a comment's text as it is, so the
// line is the mark: the comment watch skips a comment that ends with it.
const ownFooter = "Posted by Minimill"

// isOwn says a comment, as Markdown, ends with the footer.
func isOwn(markdown string) bool {
	return strings.HasSuffix(strings.TrimSpace(markdown), "_"+ownFooter+"_")
}

var paragraphBreak = regexp.MustCompile(`\n[ \t]*\n`)

// commentBody is a comment as the API takes it: a document on v3, text on
// v2. Both end with the footer, in italics.
func commentBody(version int, body string) any {
	if version == 2 {
		return strings.TrimSpace(body) + "\n\n_" + ownFooter + "_"
	}
	var content []adfNode
	for _, p := range paragraphBreak.Split(strings.TrimSpace(body), -1) {
		var inline []adfNode
		for i, line := range strings.Split(p, "\n") {
			if i > 0 {
				inline = append(inline, adfNode{Type: "hardBreak"})
			}
			if line = strings.TrimRight(line, " \t\r"); line != "" {
				inline = append(inline, adfNode{Type: "text", Text: line})
			}
		}
		if len(inline) > 0 {
			content = append(content, adfNode{Type: "paragraph", Content: inline})
		}
	}
	content = append(content, adfNode{Type: "paragraph", Content: []adfNode{
		{Type: "text", Text: ownFooter, Marks: []adfMark{{Type: "em"}}},
	}})
	return map[string]any{"type": "doc", "version": 1, "content": content}
}

// commentIssue adds a comment to an issue.
func (c *Connector) commentIssue(ctx context.Context, key, body string) (map[string]string, error) {
	api, cfg := c.client()
	var out struct {
		ID string `json:"id"`
	}
	if err := api.Do(ctx, http.MethodPost, "/issue/"+url.PathEscape(key)+"/comment", map[string]any{"body": commentBody(cfg.APIVersion, body)}, &out); err != nil {
		return nil, err
	}
	page := cfg.BaseURL + "/browse/" + key
	if out.ID != "" {
		page += "?focusedCommentId=" + url.QueryEscape(out.ID)
	}
	return map[string]string{"url": page}, nil
}

// IssueUpdate is the output of issue.update.
type IssueUpdate struct {
	Key       string `json:"key"`
	URL       string `json:"url"`
	Status    string `json:"status"`
	Completed bool   `json:"completed"`
	Changed   bool   `json:"changed"`
	// Reason says why Changed is false when the move wasn't possible.
	Reason string `json:"reason,omitempty"`
}

// statusCategories maps the interface's kinds of state to Jira's status
// categories. Jira has none for canceled.
var statusCategories = map[string]string{"todo": "new", "in_progress": "indeterminate", "done": "done"}

type apiTransition struct {
	ID string `json:"id"`
	To struct {
		Name           string `json:"name"`
		StatusCategory struct {
			Key string `json:"key"`
		} `json:"statusCategory"`
	} `json:"to"`
	// Fields are those the transition's screen asks for.
	Fields map[string]struct {
		Required        bool   `json:"required"`
		HasDefaultValue bool   `json:"hasDefaultValue"`
		Name            string `json:"name"`
	} `json:"fields"`
}

// updateIssue moves an issue along the first available transition to a
// status of the category. It changes nothing, and says why, when there is
// none, when the transition asks for fields Minimill can't fill in, or
// when Jira refuses it.
func (c *Connector) updateIssue(ctx context.Context, key, status string) (IssueUpdate, error) {
	api, cfg := c.client()
	path := "/issue/" + url.PathEscape(key)
	var cur apiIssue
	if err := api.Do(ctx, http.MethodGet, path+"?fields=status", nil, &cur); err != nil {
		return IssueUpdate{}, err
	}
	out := IssueUpdate{Key: cur.Key, URL: cfg.BaseURL + "/browse/" + cur.Key}
	category := ""
	if s := cur.Fields.Status; s != nil {
		out.Status, category = s.Name, s.StatusCategory.Key
		out.Completed = category == "done"
	}
	want, ok := statusCategories[status]
	if !ok {
		out.Reason = "Jira can't tell canceled from done; use done"
		return out, nil
	}
	if category == want {
		return out, nil
	}
	var avail struct {
		Transitions []apiTransition `json:"transitions"`
	}
	if err := api.Do(ctx, http.MethodGet, path+"/transitions?expand=transitions.fields", nil, &avail); err != nil {
		return IssueUpdate{}, err
	}
	i := slices.IndexFunc(avail.Transitions, func(t apiTransition) bool { return t.To.StatusCategory.Key == want })
	if i < 0 {
		out.Reason = fmt.Sprintf("%s has no transition to a %s status from %q", cur.Key, status, out.Status)
		return out, nil
	}
	tr := avail.Transitions[i]
	var needed []string
	for id, f := range tr.Fields {
		if f.Required && !f.HasDefaultValue {
			needed = append(needed, cmpName(f.Name, id))
		}
	}
	if len(needed) > 0 {
		slices.Sort(needed)
		out.Reason = fmt.Sprintf("the transition to %s needs fields: %s", tr.To.Name, strings.Join(needed, ", "))
		return out, nil
	}
	body := map[string]any{"transition": map[string]string{"id": tr.ID}}
	if err := api.Do(ctx, http.MethodPost, path+"/transitions", body, nil); err != nil {
		// Jira refuses a move its workflow or the account's access
		// forbids. That leaves the issue as it is; other errors may be
		// retried.
		if k := connectorsdk.KindOf(err); k == connectorsdk.ErrInvalidInput || k == connectorsdk.ErrNotFound {
			out.Reason = err.Error()
			return out, nil
		}
		return IssueUpdate{}, err
	}
	out.Status, out.Completed, out.Changed = tr.To.Name, want == "done", true
	return out, nil
}

func cmpName(name, id string) string {
	if name != "" {
		return name
	}
	return id
}

// isoTime writes a Jira time as RFC 3339 in UTC, as the events show it.
func isoTime(s string) string {
	t, err := time.Parse(jiraTime, s)
	if err != nil {
		return s
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// pollCommented lists the issues assigned to you that aren't done, with
// their comments, and reports the new ones (package ticketwatch).
func (c *Connector) pollCommented(ctx context.Context, api *httpapi.Client, cfg Config, site string, cursor json.RawMessage) ([]connectorsdk.Event, json.RawMessage, error) {
	issues, complete, err := c.search(ctx, api, cfg, searchFields+",comment", pageSize, assignedJQL)
	if err != nil {
		return nil, nil, err
	}
	var items []ticketwatch.Commented
	for _, raw := range issues {
		t := ticketOf(raw, cfg)
		updated, _ := time.Parse(jiraTime, raw.Fields.Updated)
		it := ticketwatch.Commented{Key: t.Key, Updated: updated, Resource: "jira:" + t.Key, Links: []string{t.URL}, Payload: t}
		for _, cm := range raw.Fields.Comment.Comments {
			author := ""
			if cm.Author != nil {
				author = cm.Author.DisplayName
			}
			body := richTextToMarkdown(cm.Body)
			if isOwn(body) {
				body = ticketwatch.WithMarker(body)
			}
			it.Comments = append(it.Comments, ticketwatch.Comment{ID: cm.ID, Author: author, Created: isoTime(cm.Created), Body: body})
		}
		items = append(items, it)
	}
	events, next, err := ticketwatch.Comments("jira:"+site, EventCommented, "", complete, items, cursor)
	if err != nil {
		return nil, nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "jira: %v", err)
	}
	if events == nil {
		events = []connectorsdk.Event{}
	}
	return events, next, nil
}

// createdCursor is where the creation watch stopped: the newest creation
// time it saw, and the ids of the issues created at that time.
type createdCursor struct {
	Started bool      `json:"started"`
	Since   time.Time `json:"since"`
	IDs     []string  `json:"ids,omitempty"`
}

// pollCreated reports the issues created since the last poll, whatever
// their status or assignee. The first poll only records the newest.
func (c *Connector) pollCreated(ctx context.Context, api *httpapi.Client, cfg Config, site string, raw json.RawMessage) ([]connectorsdk.Event, json.RawMessage, error) {
	var last createdCursor
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &last); err != nil {
			return nil, nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "jira: reading the cursor: %v", err)
		}
	}
	// JQL dates have a precision of minutes and are in the account's time
	// zone, so ask for a day more than needed and sort it out here.
	jql, size := "created is not EMPTY ORDER BY created DESC", pageSize
	switch {
	case !last.Started:
		size = 1 // the newest is all the first poll needs
	case !last.Since.IsZero():
		jql = `created >= "` + last.Since.Add(-24*time.Hour).UTC().Format("2006-01-02 15:04") + `" ORDER BY created DESC`
	}
	issues, _, err := c.search(ctx, api, cfg, searchFields, size, jql)
	if err != nil {
		return nil, nil, err
	}
	type made struct {
		is apiIssue
		id string
		at time.Time
	}
	var fresh []made
	for _, is := range issues {
		at, err := time.Parse(jiraTime, is.Fields.Created)
		if err != nil {
			continue
		}
		at = at.UTC()
		id := is.ID
		if id == "" {
			id = is.Key
		}
		if last.Started && (at.Before(last.Since) || at.Equal(last.Since) && slices.Contains(last.IDs, id)) {
			continue
		}
		fresh = append(fresh, made{is, id, at})
	}
	slices.SortFunc(fresh, func(a, b made) int {
		if d := a.at.Compare(b.at); d != 0 {
			return d
		}
		return strings.Compare(a.id, b.id)
	})
	events := []connectorsdk.Event{}
	next := createdCursor{Started: true, Since: last.Since, IDs: last.IDs}
	for _, m := range fresh {
		switch {
		case m.at.After(next.Since):
			next.Since, next.IDs = m.at, []string{m.id}
		case m.at.Equal(next.Since):
			next.IDs = append(next.IDs, m.id)
		}
		if !last.Started {
			continue
		}
		t := ticketOf(m.is, cfg)
		payload, err := json.Marshal(t)
		if err != nil {
			return nil, nil, err
		}
		events = append(events, connectorsdk.Event{
			ID: "jira:" + site + ":" + m.id + ":created", Type: EventCreated, Resource: "jira:" + t.Key,
			OccurredAt: m.at, Links: []string{t.URL}, Payload: payload,
		})
	}
	out, err := json.Marshal(next)
	return events, out, err
}
