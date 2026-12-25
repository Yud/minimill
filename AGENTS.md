# Working on Minimill

Minimill runs agent workflows (ticket → implement → test → PR → follow the PR) on triggers, with a GUI and a person in the loop. A Go daemon (`cmd/minimill`, `internal/`) serves an API and a Vue GUI (`web/`). Built-in workflows are in `shipped/workflows/`.

## Read before you change

- `cmd/`, `internal/` or `shipped/workflows/`: read `guides/backend.md`.
- `web/`: read `guides/gui.md`.
- Any test, or before you finish: read `guides/testing.md`.
- For design background, search the project's knowledge vault, if it has one.

## Always

- Don't start, stop or rebuild a `minimill` daemon, and don't read or write `~/.minimill`: that is the user's live install, and it may be running this very workflow.
  - Exception: `make preview` is allowed. It runs a separate Minimill with its own home and port. Never touch `~/.minimill` or the daemon on port 7745.
- No real personal data (emails, names, accounts) in code, tests or docs.
- Go and Node are pinned in `mise.toml`. Run `gofmt -w` on Go files you change. Don't run `npx prettier`: it reformats whole files.
- Write docs, comments and commit messages in plain, short sentences. Define a term the first time you use it.
