# Writing a Minimill connector

A **connector** is Minimill's integration with one external service, such as a tracker or a code host. It's a program Minimill builds and starts as a subprocess. It speaks JSON-RPC 2.0 over stdin and stdout, and it can do three things: **read** data, **act** (open a PR, post a comment), and **watch** for events by being polled.

This guide is the one place the instructions live. It comes with three files, which are the contract:

- `manifest.schema.json`: a JSON Schema (draft 2020-12) for the manifest, which describes the connector.
- `protocol.openrpc.json`: an OpenRPC 1.3 document for the methods, their parameters and results, and the error codes.
- `interfaces.json`: the interfaces a connector can implement, with the JSON Schema of each operation's input and output and each event's payload. Minimill makes it from its own code.

Read them with the `docs` tool (topic `connectors`, and the file's name) or with `minimill docs connectors <file>`. The first two are also in the `connectorsdk/schema/` folder that `minimill connector new` makes.

## The steps

1. `minimill connector new <name>` makes `<project>/.minimill/connectors/<name>/`: a `go.mod`, a `main.go`, a `manifest.json` and a copy of the Go SDK in `connectorsdk/`. It passes the conformance suite as it is.
2. Edit `manifest.json`: the service's hosts, its credential, and its reads, actions and events, each with JSON Schemas.
3. Edit `main.go`: implement each read and action against the service's API.
4. `go build ./...` in the folder, then `minimill connector test <name>` until it passes.
5. Configure it for the project (below), accept it with `minimill connector accept <project> <name>` or in the GUI, and check it with `minimill connector check <repo> <name>`.

Connectors are written in Go, for now. Minimill builds them with `go build`, with `CGO_ENABLED=0`. A `replace` in `go.mod` may only point inside the connector's folder.

## The contract

One JSON message per line on stdout, and nothing else there: logs go to stderr. Minimill calls:

| Method | What it does |
|---|---|
| `describe()` | Returns the manifest. Allowed before `initialize`. |
| `initialize(protocol, config, credential, proxy_base_url)` | Once, before anything else. `config` is the connector's settings from the folder config. Refuse a protocol version you don't speak with `unsupported`. |
| `check()` | Can it authenticate and reach the service? Returns `{ account }`, the login the credential belongs to, or an error that says what's wrong. |
| `read(query, input)` | Returns data that fits the read's `output_schema`. No side effects. |
| `act(action, input, idempotency_key)` | Returns a result that fits the action's `output_schema`. Acting twice with the same key must have the effect of acting once: check before you act ("is there already a PR for this branch?"), or store the key with what you made, such as a hidden marker in a comment. |
| `poll(watches[], cursor)` | Only with the `poll` capability. Returns events after the cursor and a new cursor. Safe to call again with the same cursor. |
| `auth.update(credential)` | A fresh credential, after you returned `unauthorized`. |
| `shutdown()` | Then exit. |

**Errors** use these codes, so Minimill can react without reading messages:

| Code | Kind | When |
|---|---|---|
| -32001 | `unauthorized` | The service rejected the credential (a 401). |
| -32002 | `not_found` | It doesn't exist, or the credential can't see it. |
| -32003 | `rate_limited` | Set `data.retry_after_seconds`. |
| -32004 | `invalid_input` | The input doesn't fit the schema, or the service refused it. Retrying won't help. |
| -32005 | `unavailable` | The service is down or answered 5xx. Minimill retries. |
| -32006 | `unsupported` | No such read, action or capability. |

Minimill checks every input against the manifest's schema before it sends it, and every output after. Check inputs yourself too, before calling the service: the conformance suite sends inputs the schema rejects and expects `invalid_input`.

**Events** have a stable `id` (the same event always gets the same id: Minimill dedups by it), a `type` from the manifest, the `resource` it's about, `occurred_at`, optional `links` (such as a ticket key found in a PR's description) and a `payload`. Keep the connector stateless: what it needs to remember between polls goes in the cursor. A watch of one resource with no `since` only records the current state and reports nothing; with `since`, it reports what happened after it. `ticket.completed` is the exception (see Interfaces). A query watch with `current: true` asks for every item that matches now, and gets the cursor back unchanged.

## Credentials and proxy mode

A connector never finds, stores or refreshes a credential: Minimill gives it one. Custom connectors run in **proxy mode** unless the manifest says `auth_mode: direct`:

- `initialize` gets a **placeholder** as `credential.token`, and `proxy_base_url`.
- Build each request the API's own way (a bearer header, Basic auth, a raw key) with the placeholder in place of the token, and send it to `ProxyURL(proxy_base_url, <the real https URL>)`.
- The proxy swaps in the real token, only for requests to the manifest's `hosts`. List every host the connector calls.
- It doesn't work for APIs that sign requests or take the token in the body.

In the Go SDK, implement `connectorsdk.Proxied` (`UseProxy(baseURL)`); the SDK refuses proxy mode without it. In strict mode the connector runs in a sandbox whose only network is the proxy.

## The manifest

`manifest.schema.json` has every field. The ones you'll write:

- `name`, `version`, `protocol` (1).
- `hosts`: the API's hosts. `auth`: the credential kinds, usually `["token"]`.
- `reads`, `actions`, `queries`: each with a `description`, an `input_schema` and an `output_schema`. Mark an action `outward: true` if it changes something other people see. `agent: true` lets agents call it as a tool. `creates: <resource>` on an action that makes one.
- `resources`: the kinds of things it refers to, with a `ref` pattern (`bitbucket:{workspace}/{repo}#{number}`) and nouns for the GUI. Give a resource `resolve: <read>` if one read finds it from a web address or a key: the read takes `{"key": ...}` and returns the fields `ref` needs (and `url`). An agent that waits with `wait_for` names a resource that way, and any event the connector reports works with no change to Minimill.
- `events` and `capabilities: ["poll"]`, if it watches.
- `implements`: which interfaces it implements, and how their names map to its own.
- `display`: its label, its settings form (`config`), and how to get a credential (`credential.help`, `token_url`, `steps`).
- `match`: the URLs that are its own. `git`: for a code host, the git hosts and the username git uses with the token.

## Interfaces

Workflows never name a connector. They call **interfaces**: `tracker` (actions `ticket.update`, `ticket.comment`; read `ticket.get`; events `ticket.assigned`, `ticket.changed`, `ticket.completed`, `ticket.created`, `ticket.commented`) and `code_host` (actions `pr.open`, `pr.comment`; reads `pr.get`, `checks.logs`, `pr.review_comments`; events `checks.completed`, `review.submitted`, `pr.merged`, `pr.closed`, `pr.conflicted`, `branch.updated`, `pr.opened`, `pr.ready`, `pr.updated`, `pr.review_requested`, `branch.checks_completed`, `tag.created`) and `knowledge`, where a team keeps its docs (reads `search`, `page.get`; actions `page.create`, `page.update`; no events). A connector that implements one works with the shipped workflows, such as `ticket-to-pr`, unchanged.

`interfaces.json` has the exact fields. Its own reads, actions and events must accept the interface's inputs and return at least its required fields. When Minimill loads the connector, it checks that the names it maps exist and that its events' examples fit. After that it checks every call: an output without a required field fails the call, and an event without one is dropped, and listed with the connector's polling status.

Some rules a schema can't check. Without them a workflow gets stuck or skips work, often with no error.

For a `tracker`:

- `ticket.get` accepts the ticket's URL or its key.
- `ticket.get` returns `blocked_by`: the tickets that block this one, each with `key`, `title`, `url` and `completed` (done or canceled). Without it, agents don't know a ticket is blocked. Return an empty list if the service has no such links.
- `ticket.get` returns, as strings, every field in the `ref` pattern of the resource `ticket.completed` is about. For `linear:{id}` that is `id`. Minimill fills in the pattern to know which ticket to watch. Without the field, an agent can't wait for the ticket.
- `ticket.completed` is about one watched resource, so its event has a `resource` and no `query`. Report it for any ticket Minimill watches, whoever it's assigned to, when it's done or canceled. If it already is on the first poll, report it at once, even with no `since`. Otherwise a run that waits for the ticket stays waiting.
- Put the ticket's URL in each event's `links`.
- A ticket has optional `team` and `project` fields, as names. Fill them where the service has teams or projects: a trigger's condition can use them, such as `event.payload.team == "core"`.
- `ticket.created` is about a query, not one resource: every ticket created in any team or project the account can see, whoever it's assigned to. Ask the service for tickets by creation time, whatever their status, and overlap the checks a little. Dedup by the event's id, so the overlap reports nothing twice. A ticket created and completed between two checks is still reported as created. Turning a trigger on reports nothing that's already there.
- `ticket.commented` is about open tickets assigned to the account. Send one event per ticket per check. The payload has the ticket's fields and `new_comments`, each with `author`, `created` and `body`. The first poll only records what's there.
- `ticket.comment` takes `key` and `body`, and returns `url`: the comment's page, or the ticket's.
- When `ticket.update` can't make a move (the service forbids it, or no state of that kind exists), it leaves the ticket as it is and returns `changed: false`, with a `reason` that says why. `reason` is optional. Don't return an error for this.
- Test the connector with the shared suite, `connectortest.Tracker`, as code host connectors do with `connectortest.CodeHost`. The connector's test gives it a fake of the service, and lists in `Unsupported` what it doesn't support yet.

For a `code_host`:

- `pr.open` returns `resource`, the PR's reference. Use the same reference as the `resource` of every event about that PR: Minimill matches them to find the run.
- Every PR event has `base`, the branch the PR merges into. A run that waits for a blocking ticket wakes when that ticket's PR is merged into the run's own base branch.
- `pr.get` returns `author`, and `review.submitted` has `pr_author`: the login of who opened the PR. Some hosts don't let that person ask for changes on their own PR, so workflows treat their comments as a request for changes. Use the same form of login as the reviewer's `author`.
- `pr.conflicted` is reported when a watched PR can't merge because of conflicts with its base branch, with `sha` and `base_sha`, the two commits compared. `pr.get` returns `mergeable`: `mergeable`, `conflicting`, or `unknown` while the host works it out.
- `branch.updated` is about a branch, not a PR. Its event has a `query` that takes `repo` and `branch`. Minimill fills in `repo` from the trigger's project. `branch` may be missing: then watch the repo's default branch. The first poll only records the newest commit and reports nothing. Its payload has `repo`, `branch`, `sha` (the newest commit), `previous_sha` (the newest commit at the check before) and `url`. Several updates between two polls are one event, for the newest commit.
- `pr.comment` takes `repo`, `number` and `body`, adds a comment to the PR, and returns its `url`. Mark it `outward: true`.
- `review.submitted` is feedback on a watched PR: approved, changes requested, or new comments with no verdict (`state` is `approved`, `changes_requested` or `commented`). Report one event per person per poll. If a person gave several, report their verdict, or else their newest comment.
- The events below are about the project's whole repo, like `branch.updated`. Each has a `query` that takes `repo`, which Minimill fills in from the trigger's project; a trigger never gives it. The events that take a `branch` are `branch.updated` and `branch.checks_completed`. Minimill fills in `branch` with the project's base branch when the trigger gives none, and only for those two. For every one of them, the first poll only records what is there and reports nothing, and several changes between two polls are one event.
  - `pr.opened`: a PR was opened, in any state. List the repo's PRs in any state, newest first, down to the last number you saw, so a PR opened and merged between two polls is still reported, with its current `state` (`open`, `merged` or `closed`). Don't compare lists of open PRs.
  - `pr.ready`: a draft PR was marked ready for review.
  - `pr.updated`: a PR got new commits. It adds `sha` (the newest) and `previous_sha`.
  - `pr.review_requested`: someone asked the account whose token the connector uses to review a PR.
  - Their payloads have the usual PR fields (`key`, `repo`, `number`, `url`, `title`, `branch`, `base`), plus `draft`, `author` and `state`.
  - `branch.checks_completed`: CI finished on the branch's newest commit. Its payload has `repo`, `branch`, `sha`, `conclusion` (`success` or `failure`), `failed_checks` and `url`.
  - `tag.created`: a tag was created. Its payload has `repo`, `tag`, `sha` and `url`.

For a `knowledge` vault, which a project doesn't need to have:

- It may map only the reads. `page.create` and `page.update` are optional, and there is no delete.
- Set `agent: true` on each read and action you map, so agents can call them as tools, and a step's `tools:` can list `knowledge.search`.
- `page.get` cuts a long page at a limit you choose. It sets `truncated` and `next_offset`, and `offset` asks for the next part.
- `page.get` returns `edited`. `page.update` takes it back and fails with `invalid_input` if the page was edited since.

## The Go SDK

`connectorsdk` serves a connector. It imports nothing of Minimill's, and `connector new` copies it into the connector's folder.

- Implement `connectorsdk.Connector`: `Manifest`, `Initialize`, `UpdateCredential`, `Check`, `Read`, `Act`. Add `Proxied` for proxy mode and `Poller` for `poll`.
- Return errors with `connectorsdk.Errorf(connectorsdk.ErrInvalidInput, "…")` and the other kinds.
- `main` calls `connectorsdk.Serve(ctx, os.Stdin, os.Stdout, c)`.

## The code host test suite

A connector that implements `code_host` can run a shared suite in its own Go tests: `connectortest.CodeHost` (`internal/connectors/connectortest/codehost.go`). It runs scenarios for each new event and for `pr.comment` against the connector and a fake of the service, and checks every payload against the interface's schema. You give it:

- `Setup`: starts your fake service and returns the connector's `Poll` and `Act`, plus the fake as a `CodeHostFake` (add PRs, reviews, tags and CI results, and change them).
- `Unsupported`: the events and actions you haven't built yet. The suite skips them and logs the list. It fails if one you list is implemented, or one you leave out isn't.

`github/codehost_test.go` is an example.

## The conformance suite

`minimill connector test <name> [project folder] [--config <json>]` builds the project's connector from its folder (it doesn't need accepting) and runs it against a fake service that answers every call with a 401. It needs no real service or credential. It checks that:

- `describe` returns a manifest that fits the schema, and its schemas compile.
- A method before `initialize` is `invalid_request`, and an unknown method `method_not_found`.
- `initialize` succeeds, and refuses an unknown protocol version with `unsupported`. `--config` is what it sends as `config`.
- `check` reports `unauthorized`.
- Each read and action, given an input its schema rejects, is `invalid_input`, and any output fits its output schema. An unknown one is `unsupported`.
- `poll` with no watches returns a result that fits (or `unsupported`, without the capability).
- `shutdown` succeeds and the process exits.
- Every line on stdout is a response to a request it sent.

It runs the connector in the sandbox, as strict mode does. Where there's no sandbox (Linux, for now), `--no-sandbox` runs it outside, with your rights.

The suite can't check the interface rules above, or that the connector talks to the real service correctly. Test that with `minimill connector check` and a sample read, with a real credential.

## Using it

A folder config or the project's settings turn it on and give it its credential, as a reference, never the secret itself:

```yaml
connectors:
  bitbucket:
    credential: { kind: token, ref: "keychain://minimill/bitbucket" }
    config: { base_url: "https://api.bitbucket.org" }
```

Minimill runs only an accepted version of the folder. After each change, accept it again. To use it in every project, click **Share this connector with other projects** on its page in the GUI, which copies it to `~/.minimill/connectors/`. You can also delete it there.

## Examples: the built-in connectors

The built-in connectors use the same SDK and contract. Their source is in Minimill's repository, in `internal/connectors/builtin/`:

- `linear/`: a tracker over GraphQL. Its `issue.get`, `issue.update` and `issue.comment` implement `tracker`'s `ticket.get`, `ticket.update` and `ticket.comment`. It watches the tickets assigned to you (and their new comments), every ticket created, and single tickets until they're completed. `issue.comment` ends the comment with a hidden note, `<!-- minimill:comment -->`, and the comment watch skips comments that have it.
- `asana/`: a tracker over REST. Its `task.get`, `task.update` and `task.comment` implement `ticket.get`, `ticket.update` and `ticket.comment`, and it reports `ticket.commented`. `done` completes a task and `todo` reopens it; `in_progress` and `canceled` change nothing and return a `reason`, as Asana has no such states. A comment is a story of type comment. Asana can't hide a note in one, so the comment watch skips comments made by the connector's own account. It has no `ticket.created` yet.
- `jira/`: a tracker over REST. Its `issue.get`, `issue.update` and `issue.comment` implement `ticket.get`, `ticket.update` and `ticket.comment`. It watches the issues assigned to you (and their new comments) and every issue created, with the same watching of single issues. It converts rich text to Markdown (`adf.go`). `issue.comment` ends the comment with the line "Posted by Minimill", and the comment watch skips comments that end with it. `issue.update` takes the first available transition to a status of the category; Jira can't tell canceled from done.
- `github/`: a code host. `pr.open` checks for an open PR first. `watch.go` polls PRs in one GraphQL query and keeps the last snapshot as the cursor.
- `gitlab/`: a code host over REST, with `mr.open` mapped to `pr.open` and the whole `code_host` interface.
- `ticketwatch/`: shared code for watching a query of tickets by comparing listings, and for reporting a watched ticket once it's completed.

Each has a `proxy_test.go` that runs it against a fake upstream in proxy mode. `minimill connector test github` runs the conformance suite on one.
