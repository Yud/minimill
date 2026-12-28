// Package github is the built-in GitHub connector.
//
// It checks its login, opens PRs (pr.open), and watches PRs for CI
// results, reviews and merges (watch.go).
package github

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

const defaultAPI = "https://api.github.com"

// Config is the connector's settings in a folder config.
type Config struct {
	// APIURL is the REST API root. Default: https://api.github.com. For
	// GitHub Enterprise Server: https://<host>/api/v3.
	APIURL string `json:"api_url,omitempty"`
}

// Connector implements connectorsdk.Connector.
type Connector struct {
	HTTP *http.Client

	mu    sync.RWMutex
	api   *httpapi.Client
	gql   *httpapi.Client
	token string
	// proxy is the core's proxy in proxy mode (UseProxy); else empty.
	proxy string
}

var (
	_ connectorsdk.Connector = (*Connector)(nil)
	_ connectorsdk.Proxied   = (*Connector)(nil)
)

// New returns a GitHub connector.
func New() *Connector { return &Connector{} }

const prOpenInput = `{
  "type": "object",
  "required": ["repo", "head", "base", "title"],
  "additionalProperties": false,
  "properties": {
    "repo":  {"type": "string", "pattern": "^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$", "description": "owner/name"},
    "head":  {"type": "string", "minLength": 1, "description": "the branch with the changes, in the same repo"},
    "base":  {"type": "string", "minLength": 1},
    "title": {"type": "string", "minLength": 1},
    "body":  {"type": "string"},
    "draft": {"type": "boolean"}
  }
}`

const prOpenOutput = `{
  "type": "object",
  "required": ["number", "url", "resource", "created"],
  "properties": {
    "number":   {"type": "integer"},
    "url":      {"type": "string"},
    "resource": {"type": "string"},
    "created":  {"type": "boolean", "description": "false when an open PR for the branch already existed"}
  }
}`

// Manifest describes the connector.
func (c *Connector) Manifest() connectorsdk.Manifest {
	return connectorsdk.Manifest{
		Name:     "github",
		Version:  Version,
		Protocol: connectorsdk.ProtocolVersion,
		Resources: map[string]connectorsdk.Resource{
			"pr": {Ref: "github:{owner}/{repo}#{number}", RefRegex: prRef.String(), Noun: "PR", NounPlural: "PRs", Title: "PR #{number}"},
		},
		Implements: map[string]connectorsdk.Implementation{
			connectorsdk.CodeHost: {
				Version: 1,
				Actions: map[string]string{"pr.open": "pr.open", "pr.comment": "pr.comment"},
				Reads:   map[string]string{"checks.logs": ReadChecksLogs, "pr.review_comments": ReadReviewComments, "pr.get": ReadPRGet},
				Events: map[string]string{
					"checks.completed": EventChecks, "review.submitted": EventReview,
					"pr.merged": EventMerged, "pr.closed": EventClosed, "pr.conflicted": EventConflicted,
					"branch.updated": EventBranchUpdated, "pr.opened": EventPROpened, "pr.ready": EventPRReady, "pr.updated": EventPRUpdated,
					"pr.review_requested": EventPRReviewRequested, "branch.checks_completed": EventBranchChecks, "tag.created": EventTagCreated,
				},
			},
		},
		Display: connectorsdk.Display{
			Label: "GitHub",
			Config: []connectorsdk.ConfigField{
				{Key: "api_url", Label: "API URL",
					Help: "Only for GitHub Enterprise Server, e.g. https://github.acme.com/api/v3. Leave empty for github.com.", Advanced: true},
			},
			Credential: connectorsdk.CredentialHelp{
				Help:     "A fine-grained personal access token for this project's repo.",
				TokenURL: "https://github.com/settings/personal-access-tokens/new",
				Steps: []string{
					"Open https://github.com/settings/personal-access-tokens/new, signed in as an account that can push to this project's repo.",
					"Token name: minimill. Expiration: pick one; when it runs out, make a new token and paste it here again.",
					"Resource owner: the user or organization that owns the repo. Repository access: Only select repositories, then choose this project's repo.",
					"Under Repository permissions, set Contents to Read and write, Pull requests to Read and write, Actions to Read-only and Commit statuses to Read-only. Metadata is added by itself.",
					"Click Generate token and copy it: it starts with github_pat_, and GitHub shows it only once. Paste it into Token above.",
					"If the organization approves tokens, the token works once an owner approves it.",
				},
				EnvName: "GITHUB_TOKEN",
				Login: &connectorsdk.CredentialLogin{
					Label:   "Use my GitHub CLI login",
					Help:    "If you use the gh command: run gh auth status in a terminal to see your accounts.",
					Prefix:  "gh://",
					Account: connectorsdk.ConfigField{Key: "account", Label: "GitHub account"},
				},
				RefHint: "gh://your-login",
			},
		},
		// api_url's host is an Enterprise server's, for its PR links and
		// its remotes.
		Match: connectorsdk.Match{URLs: []string{"https://github.com/"}, ConfigURL: "api_url"},
		Git:   &connectorsdk.Git{Hosts: []string{"github.com"}, Username: "x-access-token"},
		Actions: map[string]connectorsdk.Operation{
			"pr.open": {
				Description:  "Open a pull request, or return the open one for the same head branch.",
				InputSchema:  json.RawMessage(prOpenInput),
				OutputSchema: json.RawMessage(prOpenOutput),
				Outward:      true,
				Creates:      "pr",
			},
			"pr.comment": {
				Description:  "Add a comment to a pull request.",
				InputSchema:  json.RawMessage(prCommentInput),
				OutputSchema: json.RawMessage(prCommentOutput),
				Outward:      true,
			},
		},
		Reads: map[string]connectorsdk.Operation{
			ReadChecksLogs: {Description: "The checks that failed on a commit, with the end of each GitHub Actions job's log.",
				InputSchema: json.RawMessage(checksLogsInput), OutputSchema: json.RawMessage(checksLogsOutput), Agent: true},
			ReadReviewComments: {Description: "A PR's review messages and its comments on lines of the diff.",
				InputSchema: json.RawMessage(reviewCommentsInput), OutputSchema: json.RawMessage(reviewCommentsOutput), Agent: true},
			ReadPRGet: {Description: "A pull request as it is now: open, merged or closed, its newest commit, how CI went on it, and whether it can merge.",
				InputSchema: json.RawMessage(prGetInput), OutputSchema: json.RawMessage(prGetOutput), Agent: true},
		},
		Events: map[string]connectorsdk.EventDef{
			EventChecks: {Resource: "pr", Description: "CI finished on a watched PR's newest commit: it passed or failed.",
				PayloadSchema: json.RawMessage(checksSchema), Example: json.RawMessage(checksExample)},
			EventReview: {Resource: "pr", Description: "Someone reviewed a watched PR: approved it, asked for changes, or commented.",
				PayloadSchema: json.RawMessage(reviewSchema), Example: json.RawMessage(reviewExample)},
			EventMerged: {Resource: "pr", Description: "A watched PR was merged.",
				PayloadSchema: json.RawMessage(prSchema), Example: json.RawMessage(prExample)},
			EventClosed: {Resource: "pr", Description: "A watched PR was closed without merging.",
				PayloadSchema: json.RawMessage(prSchema), Example: json.RawMessage(prExample)},
			EventConflicted: {Resource: "pr", Description: "A watched PR can't merge because of conflicts with its base branch.",
				PayloadSchema: json.RawMessage(conflictedSchema), Example: json.RawMessage(conflictedExample)},
			EventBranchUpdated: {Query: QueryBranch, Description: "A branch of the project's repo got new commits, from a merge or a push.",
				PayloadSchema: json.RawMessage(branchUpdatedSchema), Example: json.RawMessage(branchUpdatedExample)},
			EventPROpened: {Query: QueryPRs, Description: "A PR was opened in the repo, in any state.",
				PayloadSchema: json.RawMessage(repoPRSchema), Example: json.RawMessage(repoPRExample)},
			EventPRReady: {Query: QueryPRs, Description: "A draft PR was marked ready for review.",
				PayloadSchema: json.RawMessage(repoPRSchema), Example: json.RawMessage(repoPRExample)},
			EventPRUpdated: {Query: QueryPRs, Description: "A PR got new commits.",
				PayloadSchema: json.RawMessage(prUpdatedSchema), Example: json.RawMessage(prUpdatedExample)},
			EventPRReviewRequested: {Query: QueryPRs, Description: "Someone asked the account whose token is used to review a PR.",
				PayloadSchema: json.RawMessage(repoPRSchema), Example: json.RawMessage(repoPRExample)},
			EventBranchChecks: {Query: QueryBranchChecks, Description: "CI finished on a branch's newest commit: it passed or failed.",
				PayloadSchema: json.RawMessage(branchChecksSchema), Example: json.RawMessage(branchChecksExample)},
			EventTagCreated: {Query: QueryTags, Description: "A tag was created in the repo.",
				PayloadSchema: json.RawMessage(tagCreatedSchema), Example: json.RawMessage(tagCreatedExample)},
		},
		Queries: map[string]connectorsdk.Operation{
			QueryBranch: {
				Description: "The newest commit of a branch, in a repo.",
				InputSchema: json.RawMessage(branchInput),
			},
			QueryBranchChecks: {
				Description: "How CI went on the newest commit of a branch, in a repo.",
				InputSchema: json.RawMessage(branchInput),
			},
			QueryPRs: {
				Description: "The PRs of a repo, in any state.",
				InputSchema: json.RawMessage(repoOnlyInput),
			},
			QueryTags: {
				Description: "The tags of a repo.",
				InputSchema: json.RawMessage(repoOnlyInput),
			},
		},
		Auth:         []connectorsdk.CredentialKind{connectorsdk.CredentialToken},
		AuthMode:     "direct",
		Hosts:        []string{"api.github.com"},
		Capabilities: []string{"poll"},
	}
}

// The events' payloads: what every event about a PR has, plus its own.
const prProperties = `
    "key":    {"type": "string", "description": "the PR's reference, github:owner/repo#number"},
    "repo":   {"type": "string", "description": "owner/name"},
    "number": {"type": "integer", "description": "the PR's number"},
    "url":    {"type": "string", "description": "the PR's page"},
    "title":  {"type": "string", "description": "the PR's title; untrusted"},
    "branch": {"type": "string", "description": "the PR's head branch"},
    "base":   {"type": "string", "description": "the branch the PR merges into"}`

const prSchema = `{"type": "object", "properties": {` + prProperties + `}}`

const checksSchema = `{"type": "object", "properties": {` + prProperties + `,
    "sha":           {"type": "string", "description": "the commit CI ran on"},
    "conclusion":    {"type": "string", "enum": ["success", "failure"], "description": "success or failure"},
    "failed_checks": {"type": "array", "items": {"type": "string"}, "description": "the names of the checks that failed"}}}`

const conflictedSchema = `{"type": "object", "properties": {` + prProperties + `,
    "sha":      {"type": "string", "description": "the PR's newest commit"},
    "base_sha": {"type": "string", "description": "the base branch's commit the PR was compared with"}}}`

const reviewSchema = `{"type": "object", "properties": {` + prProperties + `,
    "state":      {"type": "string", "enum": ["approved", "changes_requested", "commented", "dismissed"], "description": "approved, changes_requested or commented"},
    "author":     {"type": "string", "description": "the reviewer's login"},
    "pr_author":  {"type": "string", "description": "the login of who opened the PR. GitHub doesn't let them ask for changes on it, only comment"},
    "body":       {"type": "string", "description": "the review's text; untrusted"},
    "review_url": {"type": "string", "description": "the review's page"}}}`

const branchInput = `{
  "type": "object",
  "required": ["repo"],
  "additionalProperties": false,
  "properties": {
    ` + repoProp + `,
    "branch": {"type": "string", "description": "the branch to watch; empty for the base branch"}
  }
}`

const branchUpdatedSchema = `{"type": "object", "required": ["repo", "branch", "sha", "previous_sha", "url"], "properties": {
    "repo":         {"type": "string", "description": "owner/name"},
    "branch":       {"type": "string"},
    "sha":          {"type": "string", "description": "the branch's newest commit"},
    "previous_sha": {"type": "string", "description": "its newest commit at the check before"},
    "url":          {"type": "string", "description": "the newest commit's page"}}}`

const branchUpdatedExample = `{"repo": "acme/billing", "branch": "main", "sha": "9f2c1e7", "previous_sha": "4b8a0d3",
  "url": "https://github.com/acme/billing/commit/9f2c1e7"}`

const prExample = `{"key": "github:acme/billing#481", "repo": "acme/billing", "number": 481, "url": "https://github.com/acme/billing/pull/481",
  "title": "Add rate limiting to /login", "branch": "minimill/01JD8Q", "base": "main"}`

const checksExample = `{"key": "github:acme/billing#481", "repo": "acme/billing", "number": 481, "url": "https://github.com/acme/billing/pull/481",
  "title": "Add rate limiting to /login", "branch": "minimill/01JD8Q", "base": "main", "sha": "9f2c1e7", "conclusion": "failure", "failed_checks": ["test (ubuntu)"]}`

const conflictedExample = `{"key": "github:acme/billing#481", "repo": "acme/billing", "number": 481, "url": "https://github.com/acme/billing/pull/481",
  "title": "Add rate limiting to /login", "branch": "minimill/01JD8Q", "base": "main", "sha": "9f2c1e7", "base_sha": "3b7a0d4"}`

const reviewExample = `{"key": "github:acme/billing#481", "repo": "acme/billing", "number": 481, "url": "https://github.com/acme/billing/pull/481",
  "title": "Add rate limiting to /login", "branch": "minimill/01JD8Q", "base": "main", "state": "changes_requested", "author": "dana", "pr_author": "lee",
  "body": "Please add a test for the 429 case.", "review_url": "https://github.com/acme/billing/pull/481#pullrequestreview-9912"}`

// Initialize configures the API client.
func (c *Connector) Initialize(_ context.Context, raw json.RawMessage, cred *connectorsdk.Credential) error {
	var cfg Config
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "github config: %v", err)
		}
	}
	if cfg.APIURL == "" {
		cfg.APIURL = defaultAPI
	}
	if cred == nil || cred.Token == "" {
		return connectorsdk.Errorf(connectorsdk.ErrUnauthorized, "github needs a token")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// In proxy mode api_url stays the upstream; calls go to it through
	// the proxy.
	base := cfg.APIURL
	if c.proxy != "" {
		var err error
		if base, err = connectorsdk.ProxyURL(c.proxy, cfg.APIURL); err != nil {
			return connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "github api_url: %v", err)
		}
	}
	c.token = cred.Token
	authorize := func(r *http.Request) {
		c.mu.RLock()
		defer c.mu.RUnlock()
		r.Header.Set("Authorization", "Bearer "+c.token)
	}
	c.api = &httpapi.Client{
		BaseURL: base,
		HTTP:    c.HTTP,
		Service: "GitHub",
		Headers: map[string]string{
			"Accept":               "application/vnd.github+json",
			"X-GitHub-Api-Version": "2022-11-28",
			"User-Agent":           "minimill",
		},
		Authorize: authorize,
	}
	c.gql = &httpapi.Client{
		BaseURL:   graphqlURL(base),
		HTTP:      c.HTTP,
		Service:   "GitHub",
		Headers:   map[string]string{"User-Agent": "minimill"},
		Authorize: authorize,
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

func (c *Connector) gqlClient() *httpapi.Client {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.gql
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

// Check verifies the token by fetching the authenticated user.
func (c *Connector) Check(ctx context.Context) (connectorsdk.CheckResult, error) {
	var u struct {
		Login string `json:"login"`
	}
	err := c.client().Do(ctx, http.MethodGet, "/user", nil, &u)
	return connectorsdk.CheckResult{Account: u.Login}, err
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
// invalid_input, before anything is sent to GitHub.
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
	case "pr.open":
		var in PROpenInput
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "pr.open: %v", err)
		}
		return c.openPR(ctx, in)
	case "pr.comment":
		var in struct {
			Repo   string `json:"repo"`
			Number int    `json:"number"`
			Body   string `json:"body"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "pr.comment: %v", err)
		}
		var out struct {
			HTMLURL string `json:"html_url"`
		}
		path := fmt.Sprintf("/repos/%s/issues/%d/comments", in.Repo, in.Number)
		if err := c.client().Do(ctx, http.MethodPost, path, map[string]any{"body": in.Body + "\n\n" + CommentMarker}, &out); err != nil {
			return nil, err
		}
		return map[string]any{"url": out.HTMLURL}, nil
	}
	return nil, connectorsdk.Errorf(connectorsdk.ErrUnsupported, "github has no action %q", name)
}

// PROpenInput is the input of pr.open.
type PROpenInput struct {
	Repo  string `json:"repo"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	Draft bool   `json:"draft,omitempty"`
}

// PROpenOutput is the output of pr.open.
type PROpenOutput struct {
	Number   int    `json:"number"`
	URL      string `json:"url"`
	Resource string `json:"resource"`
	Created  bool   `json:"created"`
}

type pull struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
}

// openPR opens a PR. It checks before it acts: if an open PR already exists
// for the head branch (for example, GitHub created it but Minimill crashed
// before recording it), that PR is returned instead.
func (c *Connector) openPR(ctx context.Context, in PROpenInput) (PROpenOutput, error) {
	owner, _, _ := strings.Cut(in.Repo, "/")
	api := c.client()
	base := "/repos/" + in.Repo + "/pulls"

	q := url.Values{"head": {owner + ":" + in.Head}, "state": {"open"}, "per_page": {"1"}}
	var existing []pull
	if err := api.Do(ctx, http.MethodGet, base+"?"+q.Encode(), nil, &existing); err != nil {
		return PROpenOutput{}, err
	}
	if len(existing) > 0 {
		return c.output(in.Repo, existing[0], false), nil
	}

	var created pull
	body := map[string]any{"title": in.Title, "head": in.Head, "base": in.Base, "body": in.Body, "draft": in.Draft}
	if err := api.Do(ctx, http.MethodPost, base, body, &created); err != nil {
		return PROpenOutput{}, err
	}
	return c.output(in.Repo, created, true), nil
}

func (c *Connector) output(repo string, p pull, created bool) PROpenOutput {
	return PROpenOutput{
		Number:   p.Number,
		URL:      p.HTMLURL,
		Resource: fmt.Sprintf("github:%s#%d", repo, p.Number),
		Created:  created,
	}
}
