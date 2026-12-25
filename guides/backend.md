# Backend rules

For changes in `cmd/`, `internal/` and `shipped/workflows/`.

## Modules

Modules never import each other. When a module needs another's capability, it gets it as an interface from `internal/contracts`, injected at startup by `cmd/minimill`.

Import rules (checked by `internal/archtest`, which runs in `go test ./...`):

- `internal/contracts/base` imports nothing from `internal/`. Other `internal/contracts/*` packages import only `base`, never each other.
- A module imports, from `internal/`, only `internal/contracts/...`, `internal/lib/...` and its own packages.
- `internal/lib/*` are pure, stateless libraries that several modules need. From `internal/` they import only `contracts/base`.
- Only `cmd/minimill` imports the modules.
- `connectorsdk` imports nothing of Minimill's but its own packages. Anything may import it.

## No hard-coded adapters

Core, the GUI and shipped workflows never branch on a connector's name, host, URL pattern or event type (`"github"`, `app.asana.com`, `github.pr.merged`). Every kind of service will have several adapters. That knowledge lives in the connector's manifest, and the code reads it from there. Workflows call interfaces (`tracker.ticket.get`, `code_host.pr.open`). Tests may use concrete names.

## Ids, not names

Anything stored per project, workflow, trigger or connector is keyed and named by its id (`prj_…`, `wf_…`, `trg_…`): files, DB columns, state. Names can be renamed at any time. They're for display and for references people write by hand (`uses:` refers to workflows by name; a rename rewrites them).

## Workflows decide, not core

Core has no rules like "PR merged means done". Workflows end with outcomes; route steps list theirs in `done_when`. Child workflows read the current state first and end `not_needed` when there is nothing to do. When one definition references another's names (outcomes, inputs), validate both directions at save time.

## General, not exhaustive

Prefer a general mechanism plus a workflow the user can tailor over a shipped special case. Don't add cases nobody asked for.

## Defaults and security

- Limits and timeouts err low; the user can raise them.
- Keep security simple and permissive for now; strict mode comes later as an opt-in. Don't add sandboxing or policy machinery a ticket didn't ask for.

## API

Any GUI action has an API endpoint, so the chief (Minimill's own helper agent) can do it too.
