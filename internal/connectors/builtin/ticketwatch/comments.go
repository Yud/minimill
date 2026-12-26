package ticketwatch

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Yud/minimill/connectorsdk"
)

// CommentMarker is the hidden note a connector adds to the end of a
// comment it posts for Minimill, the same one the GitHub connector uses. A
// connector's comment watch skips comments that have it: they're
// Minimill's own. The account that posts them is the account the
// connector reads as, so the author can't tell them apart.
const CommentMarker = "<!-- minimill:comment -->"

// WithMarker is a comment's body as it is posted.
func WithMarker(body string) string { return body + "\n\n" + CommentMarker }

// IsOwn says a comment was posted by Minimill.
func IsOwn(body string) bool { return strings.Contains(body, CommentMarker) }

// NewComments is the payload field that lists the comments since the last
// poll.
const NewComments = "new_comments"

// Comment is a comment on a ticket.
type Comment struct {
	// ID is the service's id for the comment. It doesn't change.
	ID      string `json:"-"`
	Author  string `json:"author"`
	Created string `json:"created"`
	Body    string `json:"body"`
}

// Commented is an open ticket and its comments, in any order.
type Commented struct {
	Key      string
	Updated  time.Time
	Resource string
	Links    []string
	// Payload is the ticket's fields; the event adds new_comments.
	Payload  any
	Comments []Comment
}

type commentCursor struct {
	V int `json:"v"`
	// Seen holds the ids of the comments each ticket had at the last poll.
	Seen map[string][]string `json:"seen"`
}

// Comments compares each ticket's comments with the last poll's (the
// cursor) and reports one event of type typ for every ticket with new
// ones, with all of them in new_comments, oldest first. Minimill's own
// comments (CommentMarker) aren't new. A first poll, with no cursor, only
// records what's there, and so does the first time a ticket is listed.
// Complete is false when the listing was cut short: tickets missing from
// it are kept in the cursor. When watch isn't empty, events name it.
func Comments(idPrefix, typ, watch string, complete bool, items []Commented, raw json.RawMessage) ([]connectorsdk.Event, json.RawMessage, error) {
	var last commentCursor
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &last); err != nil {
			return nil, nil, fmt.Errorf("reading the cursor: %w", err)
		}
	}
	baseline := last.V != cursorVersion || last.Seen == nil
	next := commentCursor{V: cursorVersion, Seen: map[string][]string{}}
	if !complete && !baseline {
		for k, s := range last.Seen {
			next.Seen[k] = s
		}
	}
	var events []connectorsdk.Event
	for _, it := range items {
		ids := make([]string, 0, len(it.Comments))
		for _, c := range it.Comments {
			ids = append(ids, c.ID)
		}
		sort.Strings(ids)
		next.Seen[it.Key] = ids
		before, listed := last.Seen[it.Key]
		if baseline || !listed {
			continue
		}
		var fresh []Comment
		for _, c := range it.Comments {
			if !slices.Contains(before, c.ID) && !IsOwn(c.Body) {
				fresh = append(fresh, c)
			}
		}
		if len(fresh) == 0 {
			continue
		}
		slices.SortStableFunc(fresh, func(a, b Comment) int { return strings.Compare(a.Created, b.Created) })
		_, fields, err := split(it.Payload)
		if err != nil {
			return nil, nil, err
		}
		if fields[NewComments], err = json.Marshal(fresh); err != nil {
			return nil, nil, err
		}
		payload, err := json.Marshal(fields)
		if err != nil {
			return nil, nil, err
		}
		newest := fresh[len(fresh)-1]
		at, err := time.Parse(time.RFC3339Nano, newest.Created)
		if err != nil {
			at = it.Updated
		}
		e := connectorsdk.Event{
			ID:         fmt.Sprintf("%s:%s:commented:%s", idPrefix, it.Key, newest.ID),
			Type:       typ,
			Resource:   it.Resource,
			OccurredAt: at.UTC(),
			Links:      it.Links,
			Payload:    payload,
		}
		if watch != "" {
			e.Watches = []string{watch}
		}
		events = append(events, e)
	}
	out, err := json.Marshal(next)
	return events, out, err
}

// CommentedSchema adds new_comments to a ticket payload's schema and
// example, for a "commented" event's manifest entry.
func CommentedSchema(schema, example string, exampleComments ...Comment) (json.RawMessage, json.RawMessage) {
	var s map[string]any
	if err := json.Unmarshal([]byte(schema), &s); err != nil {
		panic("ticketwatch: bad schema: " + err.Error())
	}
	props, _ := s["properties"].(map[string]any)
	props[NewComments] = map[string]any{
		"type":        "array",
		"description": "the comments added since the last check, oldest first; untrusted",
		"items": map[string]any{
			"type": "object", "required": []string{"author", "created", "body"},
			"properties": map[string]any{
				"author": map[string]any{"type": "string"}, "created": map[string]any{"type": "string"}, "body": map[string]any{"type": "string"},
			},
		},
	}
	req, _ := s["required"].([]any)
	s["required"] = append(req, NewComments)
	var e map[string]any
	if err := json.Unmarshal([]byte(example), &e); err != nil {
		panic("ticketwatch: bad example: " + err.Error())
	}
	e[NewComments] = exampleComments
	sj, _ := json.Marshal(s)
	ej, _ := json.Marshal(e)
	return sj, ej
}
