# Testing

## What to run

- `go test ./internal/<module>/...` for the area you changed.
- `cd web && npx vitest run src/<file>.test.ts` and `cd web && npx vue-tsc --noEmit` for the GUI.
- `make ci` is the full check (a secret scan of the commits, gofmt, go vet, `go test -race ./...`, web typecheck, vitest, build). In a Minimill run, the workflow runs it after you.
- `e2e/` holds the Playwright end-to-end tests. They install a fresh Minimill in Docker and drive it through the GUI, from setup to a ticket's PR. Don't run them in a Minimill run: they need Docker and real tokens.
  - `make e2e-smoke` (needs Docker) builds the image and runs the tests with the fake agent (`internal/agents/testdata/fakeagent`, an ACP agent that follows a script), so it's free and gives the same result every run. It takes about a minute once the image is built.
  - Tokens come from `e2e/.env`, the environment, or on macOS the Keychain (service `minimill-e2e`, accounts `github`, `gitlab`, `asana`). See `e2e/run.sh`.
  - The test container only holds placeholders. A mitmproxy container (`e2e/proxy/addon.py`) swaps in the real tokens for GitHub, GitLab and Asana. After the run, `e2e/lib/leakcheck.ts` fails the run if `e2e/out` holds a real token, plain or base64, also inside zip files.
  - `E2E_GITHUB_OWNER` and `E2E_GITLAB_OWNER` name the accounts that own the test apps. `E2E_CF_SUBDOMAIN` is the `workers.dev` subdomain of the Cloudflare previews; without it, previews aren't checked. Set them in `e2e/.env` or the environment. `E2E_LOCAL_APPS=1` makes the test apps from `e2e/apps/` with local repos as origin.
  - `e2e/run.sh --binary PATH` tests a prebuilt Linux `minimill` instead of building one (the fake agent is still built). `--require-tokens` fails when a token or app owner is missing, instead of skipping stages 6–10.
  - `.github/workflows/e2e.yml` runs every stage on a prebuilt binary, with `--require-tokens`. It starts by hand or from another workflow, only on `main`, in the `e2e` GitHub environment (tokens as secrets, `E2E_GITHUB_OWNER`, `E2E_GITLAB_OWNER` and optional `E2E_CF_SUBDOMAIN` as variables). A failed run is tried once more; `e2e/out` is uploaded if the output holds no token.
  - Output goes to `e2e/out/` (git-ignored): the report, traces, screenshots of a failed stage, Minimill's log and a copy of its home.
  - `make ci` only typechecks `e2e/` and runs its unit tests.

## Reviewing the GUI

`make preview` starts a separate Minimill with data on every screen, and prints its address.

- Runs keep starting: steps change every few seconds, one run asks a question, one fails and one is queued. A question you leave open is answered after a minute. After 100 runs it waits for Enter in the terminal.
- `make preview STILL=1` leaves those runs out, so nothing moves by itself. `make screenshots` works this way too.
- It shows changes in `web/src` at once. After a Go change, start it again.
- The data is in `e2e/seed/seed.yaml`; the moving runs are under `live`.

## Taking screenshots

Run `make screenshots LIST=path/to/list.json` with Playwright's Chromium installed
(`cd e2e && npx playwright install chromium` after `make e2e-deps`).
The command checks the list, builds a seeded preview and removes it when finished.
Each entry starts in a fresh browser context. Changes to the seeded app can carry
over between entries in the same list.

```json
[
  {
    "title": "Import ticket-to-pr",
    "path": "/workflows?project=sandbox-1",
    "steps": [
      { "action": "click", "target": { "role": "button", "name": "Import workflow" } },
      { "action": "click", "target": { "role": "button", "name": "Import ticket-to-pr" } },
      { "action": "wait", "target": { "role": "dialog", "name": "Import ticket-to-pr" } }
    ]
  }
]
```

Use a local page path with a `project` query parameter. A target takes an exact
accessible `role` and `name`, or an exact `label` such as `{"label":"Save as"}`.
`wait` waits for the target to be visible. `fill` takes a string `value`, and
`select` takes the option's accessible name as `value`. A step has up to five
seconds to finish.

Full-page PNGs at a 1440 × 900 viewport and a `results.json` report go in
`e2e/out/screenshots/`. Filenames get a numeric suffix when already taken.
A failed step gets a screenshot and a list of the buttons and fields present.
The command tries the remaining entries and exits with an error if any failed.

## Trying a release

- `make try-release VERSION=0.1.0` starts that release, draft or published, in a fresh Linux container (needs Docker and a `gh` login) and prints the address to open. Run it before you approve a release. Don't run it in a Minimill run.
- `MAC=1` starts the Mac binary on your Mac instead, with a new empty home folder and a free port. The Mac version isn't a sandbox: it runs as you and can read your files. It starts without your environment variables, so it finds no coding agents, as on a new machine.
- `MAC=1 AGENTS=1` also lets it use your coding agents. It gets your `PATH`, and agents run with your real home folder, logins and settings. Minimill's own data stays in the temporary home folder.
- It stops if a checksum or an attestation is wrong. Ctrl-C stops it and removes the container or the temporary folder.
- The GUI is only reachable from `127.0.0.1`. The container gets this checkout at `/projects/minimill`, to add as a project. It is the real folder, with its untracked files, except `.minimill`: that starts empty, as in a new project, and what Minimill writes there is gone when the container stops. It gets none of your environment variables or logins; your `gh` login is used only outside it, to download. The link holds a login token, so it's only printed, never saved.

## Writing tests

- New logic gets a test next to it (`_test.go`, or `.test.ts` for GUI logic).
- Tests use temp dirs, never `~/.minimill`.
- Fakes and fixtures come from real responses where possible: bugs live at the seams.
- No real personal data: no real emails, names or accounts. Use placeholders like `you@example.com`.
- `make secrets` scans the commits for secrets with [gitleaks](https://github.com/gitleaks/gitleaks). If it stops on a made-up value, add that value to `.gitleaks.toml`.
