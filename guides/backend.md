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

## Project workflow files

Runs load workflows, agents, steps and prompts from the project's `.minimill`
folder. Use Import to copy templates from the binary or another project.
Move files you still use from `~/.minimill` into the project by hand, then
accept them. Waiting runs resolve route children when events arrive, so
accept those children before upgrading.

The binary supplies `chief-of-staff` and `build-connector`, including
`check-go`, `connector-test-and-fix` and `connector-builder`. These names
are reserved for their respective workflows or agents. Custom connectors
can still be installed in the global connectors folder.

## General, not exhaustive

Prefer a general mechanism plus a workflow the user can tailor over a shipped special case. Don't add cases nobody asked for.

## Defaults and security

- Limits and timeouts err low; the user can raise them.
- Keep security simple and permissive for now; strict mode comes later as an opt-in. Don't add sandboxing or policy machinery a ticket didn't ask for.

## API

Any GUI action has an API endpoint, so the chief (Minimill's own helper agent) can do it too.

## Breaking changes to a file format

The files people write (workflows, agents, shared steps, settings, `projects.yaml`, `triggers.yaml`) have a schema in `internal/config/schemas/` and a `version`. A change that can stop an old file from loading needs a new version and a changelog entry. That means a removed field, a new required field, or a narrower type, enum, pattern or limit.

CI runs `go run ./cmd/schemadiff`. It compares the schemas with the newest git tag (the last release). It fails unless, for each break, the kind's version went up and `shipped/docs/changelog.yaml` has an entry for that kind and field. The failure names the field and lists the steps. Until there is a tag, it passes and says so. `make ci` runs it too.

To make a breaking change:

1. Change the schema and the Go code.
2. Raise `formatVersion` in `internal/config/yamlfile.go`. It is one number for all kinds for now.
3. Add an entry to `shipped/docs/changelog.yaml`: the kind, the new version, the field, what changed and how to fix an old file. Set `new_meaning: true` if the field still loads but means something else. `shipped/docs/formats.md` has the fields.
4. Add sample files for the new version in `internal/config/testdata/formats/<kind>/v<N>/`, with `version: <N>`. Keep the older samples: `TestFormatSamples` loads each one, and one that no longer loads must fail with its changelog entry.

The samples must use every field of the schema, which also covers rules that are in Go code and not in a schema. When you add a field, add it to a sample. The tool can't tell if a pattern change only widens the pattern: it flags any change, so add an entry or undo the change.

## Releases

`.github/workflows/release.yml` is started by hand on `main` with a version such as `0.1.0`. It checks the version and that CI passed, builds the GUI once, then four binaries (macOS and Linux, arm64 and amd64) with `CGO_ENABLED=0`. `minimill version` prints the version and the commit. It stops if a binary wasn't built from exactly that commit, or if the secret scan finds something in one. It runs `e2e.yml` on the Linux amd64 binary, attests the build, and makes a draft release. It also starts the arm64 Mac binary, but nothing waits for that, because Mac runners are often not available: look at the result before you approve. Then it waits for approval in the `release` environment, and publishes the draft without a rebuild. Publishing creates the tag `v<version>`, which `cmd/schemadiff` compares with later.
