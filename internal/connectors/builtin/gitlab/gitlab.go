// Package gitlab is the built-in GitLab connector: gitlab.com, or a
// self-managed GitLab at base_url. It implements code_host
// jobs' logs and review comments (reads.go), and watches merge requests
// for pipelines, reviews and merges (watch.go).
package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/Yud/minimill/connectorsdk"
	"github.com/Yud/minimill/internal/connectors/builtin/httpapi"
	"github.com/Yud/minimill/internal/lib/schema"
)

// Version of this connector.
const Version = "0.2.0"

const defaultBase = "https://gitlab.com"

// Config is the connector's settings in a folder config.
type Config struct {
	// BaseURL is the GitLab's address. Default: https://gitlab.com.
	BaseURL string `json:"base_url,omitempty"`
}

// Connector implements connectorsdk.Connector.
type Connector struct {
	HTTP *http.Client

	mu    sync.RWMutex
	api   *httpapi.Client
	token string
	// proxy is the core's proxy in proxy mode (UseProxy); else empty.
	proxy string
}

var (
	_ connectorsdk.Connector = (*Connector)(nil)
	_ connectorsdk.Proxied   = (*Connector)(nil)
)

// New returns a GitLab connector.
func New() *Connector { return &Connector{} }

// Operation names.
const (
	ActOpenMR  = "mr.open"
	ActComment = "mr.comment"
)

// A project's path on its GitLab: a namespace, maybe nested groups, and
// a name.
const repoProp = `"repo": {"type": "string", "pattern": "^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)+$", "description": "the project's path, such as acme/billing or acme/platform/billing"}`

const mrOpenInput = `{
  "type": "object",
  "required": ["repo", "head", "base", "title"],
  "additionalProperties": false,
  "properties": {
    ` + repoProp + `,
    "head":  {"type": "string", "minLength": 1, "description": "the branch with the changes, in the same project"},
    "base":  {"type": "string", "minLength": 1, "description": "the branch to merge into"},
    "title": {"type": "string", "minLength": 1},
    "body":  {"type": "string"},
    "draft": {"type": "boolean"}
  }
}`

const mrOpenOutput = `{
  "type": "object",
  "required": ["number", "url", "resource", "created"],
  "properties": {
    "number":   {"type": "integer", "description": "the merge request's iid, its number in the project"},
    "url":      {"type": "string"},
    "resource": {"type": "string"},
    "created":  {"type": "boolean", "description": "false when an open merge request for the branch already existed"}
  }
}`

// Manifest describes the connector.
func (c *Connector) Manifest() connectorsdk.Manifest {
	return connectorsdk.Manifest{
		Name:     "gitlab",
		Version:  Version,
		Protocol: connectorsdk.ProtocolVersion,
		Resources: map[string]connectorsdk.Resource{
			"mr": {Ref: "gitlab:{project...}!{iid}", RefRegex: mrRef.String(), Noun: "MR", NounPlural: "MRs", Title: "MR !{number}"},
		},
		Implements: map[string]connectorsdk.Implementation{
			connectorsdk.CodeHost: {
				Version: 1,
				Actions: map[string]string{"pr.open": ActOpenMR, "pr.comment": ActComment},
				Reads:   map[string]string{"checks.logs": ReadJobLogs, "pr.review_comments": ReadReviewComments, "pr.get": ReadMRGet},
				Events: map[string]string{
					"checks.completed": EventPipeline, "review.submitted": EventReview,
					"pr.merged": EventMerged, "pr.closed": EventClosed, "pr.conflicted": EventConflicted,
					"branch.updated": EventBranchUpdated, "pr.opened": EventMROpened, "pr.ready": EventMRReady, "pr.updated": EventMRUpdated,
					"pr.review_requested": EventMRReviewRequired, "branch.checks_completed": EventBranchChecks, "tag.created": EventTagCreated,
				},
			},
		},
		Display: connectorsdk.Display{
			Label: "GitLab",
			Config: []connectorsdk.ConfigField{
				{Key: "base_url", Label: "GitLab URL",
					Help: "Only for a self-managed GitLab, e.g. https://gitlab.acme.com. Leave empty for gitlab.com.", Advanced: true},
			},
			Credential: connectorsdk.CredentialHelp{
				Help:     "A personal access token with the api and write_repository scopes.",
				TokenURL: "https://gitlab.com/-/user_settings/personal_access_tokens",
				Steps: []string{
					"Open https://gitlab.com/-/user_settings/personal_access_tokens, signed in as an account that can push to this project's repo. On a self-managed GitLab: your avatar → Edit profile → Access tokens.",
					"Click Add new token. Token name: minimill. Expiration date: up to a year; when it runs out, make a new token and paste it here again.",
					"Select the scopes api and write_repository.",
					"Click Create personal access token and copy it: it starts with glpat-, and GitLab shows it only once. Paste it into Token above.",
				},
				EnvName: "GITLAB_TOKEN",
				RefHint: "op://vault/gitlab/token",
			},
		},
		// base_url's host is a self-managed GitLab's, for its links and
		// its remotes.
		Match: connectorsdk.Match{URLs: []string{"https://gitlab.com/"}, ConfigURL: "base_url"},
		// Over HTTPS, GitLab takes any username with a token.
		Git: &connectorsdk.Git{Hosts: []string{"gitlab.com"}, Username: "oauth2"},
		Actions: map[string]connectorsdk.Operation{
			ActOpenMR: {
				Description:  "Open a merge request, or return the open one for the same source branch.",
				InputSchema:  json.RawMessage(mrOpenInput),
				OutputSchema: json.RawMessage(mrOpenOutput),
				Outward:      true,
				Creates:      "mr",
			},
			ActComment: {
				Description:  "Add a comment to a merge request.",
				InputSchema:  json.RawMessage(mrCommentInput),
				OutputSchema: json.RawMessage(mrCommentOutput),
				Outward:      true,
			},
		},
		Reads: map[string]connectorsdk.Operation{
			ReadJobLogs: {Description: "The jobs that failed in a commit's newest pipeline, with the end of each one's log.",
				InputSchema: json.RawMessage(jobLogsInput), OutputSchema: json.RawMessage(jobLogsOutput), Agent: true},
			ReadReviewComments: {Description: "A merge request's comments: general ones, and those on lines of the diff.",
				InputSchema: json.RawMessage(reviewCommentsInput), OutputSchema: json.RawMessage(reviewCommentsOutput), Agent: true},
			ReadMRGet: {Description: "A merge request as it is now: open, merged or closed, its newest commit, whether it has conflicts, and how its pipeline went.",
				InputSchema: json.RawMessage(reviewCommentsInput), OutputSchema: json.RawMessage(mrGetOutput), Agent: true},
		},
		Events: map[string]connectorsdk.EventDef{
			EventPipeline: {Resource: "mr", Description: "The pipeline on a watched merge request's newest commit finished: it passed or failed.",
				PayloadSchema: json.RawMessage(pipelineSchema), Example: json.RawMessage(pipelineExample)},
			EventReview: {Resource: "mr", Description: "A reviewer of a watched merge request approved it, asked for changes, or reviewed it with comments.",
				PayloadSchema: json.RawMessage(reviewSchema), Example: json.RawMessage(reviewExample)},
			EventMerged: {Resource: "mr", Description: "A watched merge request was merged.",
				PayloadSchema: json.RawMessage(mrSchema), Example: json.RawMessage(mrExample)},
			EventClosed: {Resource: "mr", Description: "A watched merge request was closed without merging.",
				PayloadSchema: json.RawMessage(mrSchema), Example: json.RawMessage(mrExample)},
			EventConflicted: {Resource: "mr", Description: "A watched merge request can't merge because of conflicts with its target branch.",
				PayloadSchema: json.RawMessage(conflictedSchema), Example: json.RawMessage(conflictedExample)},
			EventBranchUpdated: {Query: QueryBranch, Description: "A branch of the project got new commits, from a merge or a push.",
				PayloadSchema: json.RawMessage(branchUpdatedSchema), Example: json.RawMessage(branchUpdatedExample)},
			EventMROpened: {Query: QueryMRs, Description: "A merge request was opened in the project, in any state.",
				PayloadSchema: json.RawMessage(repoMRSchema), Example: json.RawMessage(repoMRExample)},
			EventMRReady: {Query: QueryMRs, Description: "A draft merge request was marked ready for review.",
				PayloadSchema: json.RawMessage(repoMRSchema), Example: json.RawMessage(repoMRExample)},
			EventMRUpdated: {Query: QueryMRs, Description: "A merge request got new commits.",
				PayloadSchema: json.RawMessage(mrUpdatedSchema), Example: json.RawMessage(mrUpdatedExample)},
			EventMRReviewRequired: {Query: QueryMRs, Description: "Someone asked the account whose token is used to review a merge request.",
				PayloadSchema: json.RawMessage(repoMRSchema), Example: json.RawMessage(repoMRExample)},
			EventBranchChecks: {Query: QueryBranchChecks, Description: "The pipeline on a branch's newest commit finished: it passed or failed.",
				PayloadSchema: json.RawMessage(branchChecksSchema), Example: json.RawMessage(branchChecksExample)},
			EventTagCreated: {Query: QueryTags, Description: "A tag was created in the project.",
				PayloadSchema: json.RawMessage(tagCreatedSchema), Example: json.RawMessage(tagCreatedExample)},
		},
		Queries: map[string]connectorsdk.Operation{
			QueryBranch: {
				Description: "The newest commit of a branch, in a project.",
				InputSchema: json.RawMessage(branchInput),
			},
			QueryBranchChecks: {
				Description: "How the pipeline went on the newest commit of a branch, in a project.",
				InputSchema: json.RawMessage(branchInput),
			},
			QueryMRs: {
				Description: "The merge requests of a project, in any state.",
				InputSchema: json.RawMessage(repoOnlyInput),
			},
			QueryTags: {
				Description: "The tags of a project.",
				InputSchema: json.RawMessage(repoOnlyInput),
			},
		},
		Auth:         []connectorsdk.CredentialKind{connectorsdk.CredentialToken},
		AuthMode:     "direct",
		Hosts:        []string{"gitlab.com"},
		Capabilities: []string{"poll"},
	}
}

// The events' payloads: what every event about a merge request has, plus
// its own. The names are code_host's: number is the iid.
const mrProperties = `
    "key":    {"type": "string", "description": "the merge request's reference, gitlab:group/project!iid"},
    "repo":   {"type": "string", "description": "the project's path"},
    "number": {"type": "integer", "description": "the merge request's iid"},
    "url":    {"type": "string", "description": "the merge request's page"},
    "title":  {"type": "string", "description": "the merge request's title; untrusted"},
    "branch": {"type": "string", "description": "the merge request's source branch"},
    "base":   {"type": "string", "description": "the branch the merge request merges into"}`

const mrSchema = `{"type": "object", "properties": {` + mrProperties + `}}`

const pipelineSchema = `{"type": "object", "properties": {` + mrProperties + `,
    "sha":           {"type": "string", "description": "the commit the pipeline ran on"},
    "conclusion":    {"type": "string", "enum": ["success", "failure"], "description": "success or failure"},
    "failed_checks": {"type": "array", "items": {"type": "string"}, "description": "the names of the jobs that failed"},
    "pipeline_url":  {"type": "string", "description": "the pipeline's page"}}}`

const conflictedSchema = `{"type": "object", "properties": {` + mrProperties + `,
    "sha":      {"type": "string", "description": "the merge request's newest commit"},
    "base_sha": {"type": "string", "description": "the commit the merge request branched from (diff_refs.base_sha)"}}}`

const reviewSchema = `{"type": "object", "properties": {` + mrProperties + `,
    "state":      {"type": "string", "enum": ["approved", "changes_requested", "commented"], "description": "approved, changes_requested or commented"},
    "author":     {"type": "string", "description": "the reviewer's username"},
    "pr_author":  {"type": "string", "description": "the username of who opened the merge request"},
    "body":       {"type": "string", "description": "the reviewer's newest comment; untrusted"},
    "review_url": {"type": "string", "description": "the merge request's page"}}}`

const mrExample = `{"key": "gitlab:acme/billing!481", "repo": "acme/billing", "number": 481, "url": "https://gitlab.com/acme/billing/-/merge_requests/481",
  "title": "Add rate limiting to /login", "branch": "minimill/01JD8Q", "base": "main"}`

const pipelineExample = `{"key": "gitlab:acme/billing!481", "repo": "acme/billing", "number": 481, "url": "https://gitlab.com/acme/billing/-/merge_requests/481",
  "title": "Add rate limiting to /login", "branch": "minimill/01JD8Q", "base": "main", "sha": "9f2c1e7", "conclusion": "failure", "failed_checks": ["test"],
  "pipeline_url": "https://gitlab.com/acme/billing/-/pipelines/1209"}`

const conflictedExample = `{"key": "gitlab:acme/billing!481", "repo": "acme/billing", "number": 481, "url": "https://gitlab.com/acme/billing/-/merge_requests/481",
  "title": "Add rate limiting to /login", "branch": "minimill/01JD8Q", "base": "main", "sha": "9f2c1e7", "base_sha": "3b7a0d4"}`

const reviewExample = `{"key": "gitlab:acme/billing!481", "repo": "acme/billing", "number": 481, "url": "https://gitlab.com/acme/billing/-/merge_requests/481",
  "title": "Add rate limiting to /login", "branch": "minimill/01JD8Q", "base": "main", "state": "changes_requested", "author": "dana", "pr_author": "lee",
  "body": "Please add a test for the 429 case.", "review_url": "https://gitlab.com/acme/billing/-/merge_requests/481"}`

// Initialize configures the API client.
func (c *Connector) Initialize(_ context.Context, raw json.RawMessage, cred *connectorsdk.Credential) error {
	var cfg Config
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "gitlab config: %v", err)
		}
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultBase
	}
	if cred == nil || cred.Token == "" {
		return connectorsdk.Errorf(connectorsdk.ErrUnauthorized, "gitlab needs a token")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// In proxy mode base_url stays the upstream; calls go to it through
	// the proxy.
	base := cfg.BaseURL
	if c.proxy != "" {
		var err error
		if base, err = connectorsdk.ProxyURL(c.proxy, cfg.BaseURL); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "gitlab base_url: %v", err)
		}
	}
	c.token = cred.Token
	c.api = &httpapi.Client{
		BaseURL: strings.TrimRight(base, "/") + "/api/v4",
		HTTP:    c.HTTP,
		Service: "GitLab",
		Headers: map[string]string{"User-Agent": "minimill"},
		Authorize: func(r *http.Request) {
			c.mu.RLock()
			defer c.mu.RUnlock()
			r.Header.Set("Authorization", "Bearer "+c.token)
		},
	}
	return nil
}

// UseProxy sends the API calls through the core's proxy.
func (c *Connector) UseProxy(baseURL string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.proxy = baseURL
	return nil
}

// UpdateCredential replaces the token.
func (c *Connector) UpdateCredential(cred connectorsdk.Credential) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = cred.Token
	return nil
}

func (c *Connector) client() *httpapi.Client {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.api
}

// Check verifies the token by fetching the user it belongs to.
func (c *Connector) Check(ctx context.Context) (connectorsdk.CheckResult, error) {
	var u struct {
		Username string `json:"username"`
	}
	err := c.client().Do(ctx, http.MethodGet, "/user", nil, &u)
	return connectorsdk.CheckResult{Account: u.Username}, err
}

// Read serves reads (reads.go).
func (c *Connector) Read(ctx context.Context, name string, input json.RawMessage) (any, error) {
	if err := checkInput("read", name, c.Manifest().Reads, input); err != nil {
		return nil, err
	}
	return c.read(ctx, name, input)
}

// inputs are the operations' input schemas, compiled once.
var inputs schema.Cache

// checkInput fails an input that doesn't fit the operation's schema with
// invalid_input, before anything is sent to GitLab.
func checkInput(kind, name string, ops map[string]connectorsdk.Operation, input json.RawMessage) error {
	op, ok := ops[name]
	if !ok {
		return nil
	}
	if err := inputs.Validate(kind+":"+name, op.InputSchema, input); err != nil {
		return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%s: %v", name, err)
	}
	return nil
}

// Act serves actions.
func (c *Connector) Act(ctx context.Context, name string, input json.RawMessage, _ string) (any, error) {
	if err := checkInput("act", name, c.Manifest().Actions, input); err != nil {
		return nil, err
	}
	switch name {
	case ActOpenMR:
		var in MROpenInput
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%s: %v", name, err)
		}
		return c.openMR(ctx, in)
	case ActComment:
		var in struct {
			Repo   string `json:"repo"`
			Number int    `json:"number"`
			Body   string `json:"body"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "%s: %v", name, err)
		}
		return c.comment(ctx, in.Repo, in.Number, in.Body)
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "gitlab has no action %q", name)
}

// comment adds a note to a merge request, with the hidden marker that
// makes the connector skip it when it reads feedback. It returns the
// note's link.
func (c *Connector) comment(ctx context.Context, repo string, iid int, body string) (map[string]any, error) {
	api := c.client()
	path := fmt.Sprintf("%s/merge_requests/%d", project(repo), iid)
	var m mergeRequest
	if err := api.Do(ctx, http.MethodGet, path, nil, &m); err != nil {
		return nil, err
	}
	var n struct {
		ID int64 `json:"id"`
	}
	if err := api.Do(ctx, http.MethodPost, path+"/notes", map[string]any{"body": body + "\n\n" + CommentMarker}, &n); err != nil {
		return nil, err
	}
	return map[string]any{"url": fmt.Sprintf("%s#note_%d", m.WebURL, n.ID)}, nil
}

// MROpenInput is the input of mr.open.
type MROpenInput struct {
	Repo  string `json:"repo"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	Draft bool   `json:"draft,omitempty"`
}

// MROpenOutput is the output of mr.open.
type MROpenOutput struct {
	Number   int    `json:"number"`
	URL      string `json:"url"`
	Resource string `json:"resource"`
	Created  bool   `json:"created"`
}

type mergeRequest struct {
	IID    int    `json:"iid"`
	WebURL string `json:"web_url"`
}

// project is a project's path as the API takes it in a URL: the whole
// path, its slashes encoded.
func project(path string) string {
	return "/projects/" + strings.ReplaceAll(url.PathEscape(path), "/", "%2F")
}

// openMR opens a merge request. It checks before it acts: if an open one
// already exists for the source branch (GitLab created it but Minimill
// crashed before recording it), that one is returned instead.
func (c *Connector) openMR(ctx context.Context, in MROpenInput) (MROpenOutput, error) {
	api := c.client()
	base := project(in.Repo) + "/merge_requests"

	q := url.Values{"source_branch": {in.Head}, "target_branch": {in.Base}, "state": {"opened"}, "per_page": {"1"}}
	var existing []mergeRequest
	if err := api.Do(ctx, http.MethodGet, base+"?"+q.Encode(), nil, &existing); err != nil {
		return MROpenOutput{}, err
	}
	if len(existing) > 0 {
		return output(in.Repo, existing[0], false), nil
	}

	// GitLab marks a merge request a draft by its title.
	title := in.Title
	if in.Draft && !isDraftTitle(title) {
		title = "Draft: " + title
	}
	var created mergeRequest
	body := map[string]any{"source_branch": in.Head, "target_branch": in.Base, "title": title, "description": in.Body}
	if err := api.Do(ctx, http.MethodPost, base, body, &created); err != nil {
		return MROpenOutput{}, err
	}
	return output(in.Repo, created, true), nil
}

func isDraftTitle(t string) bool {
	l := strings.ToLower(t)
	for _, p := range []string{"draft:", "[draft]", "(draft)"} {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

func output(repo string, mr mergeRequest, created bool) MROpenOutput {
	return MROpenOutput{Number: mr.IID, URL: mr.WebURL, Resource: ref(repo, mr.IID), Created: created}
}

// ref is a merge request's reference: gitlab:{project}!{iid}.
func ref(repo string, iid int) string { return fmt.Sprintf("gitlab:%s!%d", repo, iid) }
