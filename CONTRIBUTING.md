# Contributing to Minimill

Thanks for helping. This page covers how to build, test and open a pull request (PR).

## Set up

Install [mise](https://mise.jdx.dev), then:

```sh
git clone <this repository>
cd minimill
mise install        # the pinned Go and Node versions
make build          # builds the GUI and bin/minimill with it embedded
```

Without Node, `go build -o bin/minimill ./cmd/minimill` also works. The GUI is then a placeholder page.

## Read the guides first

- Go code (`cmd/`, `internal/`, `shipped/workflows/`): [`guides/backend.md`](guides/backend.md).
- GUI (`web/`): [`guides/gui.md`](guides/gui.md).
- Tests: [`guides/testing.md`](guides/testing.md).

## Test

```sh
go test ./internal/<module>/...    # the area you changed
make test                          # Go tests and the GUI's tests
make ci                            # the full check: run it before you push
```

`make ci` scans the commits for secrets, checks `gofmt`, runs `go vet`, runs the Go tests with `-race`, and typechecks, tests and builds the GUI. New logic needs a test next to it.

## Code style

- Run `gofmt -w` on the Go files you change.
- Don't run `npx prettier`: it reformats whole files.
- Don't put real personal data (emails, names, accounts) in code, tests or docs. Use placeholders like `you@example.com`.
- Write docs, comments and commit messages in plain, short sentences. Define a term the first time you use it.

## Open a PR

1. Branch from `main`.
2. Keep the change small and focused on one thing.
3. Run `make ci` and fix what it reports.
4. Open the PR. Say what changed and why, and link the issue if there is one.

## Report a security problem

Don't open a public issue. See [`SECURITY.md`](SECURITY.md).

## License

By contributing, you agree that your work is released under the [MIT license](LICENSE).
