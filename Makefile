# `make build` builds the GUI and embeds it in the binary; plain
# `go build ./cmd/minimill` works too, without the GUI.
.PHONY: build web web-deps test web-test dev dev-web ci secrets secrets-in e2e-smoke e2e-deps preview preview-build preview-stop screenshots try-release

build: web
	go build -o bin/minimill ./cmd/minimill

web-deps:
	cd web && npm ci

web: web-deps
	cd web && npm run build

test: web-test
	go test -race ./...

web-test: web-deps
	cd web && npm run typecheck && npm test

# Looks for secrets in every commit of this branch, with gitleaks. Values
# are hidden in the output. .gitleaks.toml lists the made-up ones in tests.
GITLEAKS := github.com/zricethezav/gitleaks/v8@v8.30.0

secrets:
	go run $(GITLEAKS) git --redact --no-banner --verbose --log-opts=HEAD .

# The same scan for the files in a folder: make secrets-in DIR=<folder>. The
# release runs it on the text in its binaries.
secrets-in:
	go run $(GITLEAKS) dir --config .gitleaks.toml --redact --no-banner --verbose "$(DIR)"

# The full check. GitHub Actions runs the same checks on PRs and main. Run it
# before pushing. Each check stops the run if it fails.
ci: web-deps
	@echo "== secrets"
	@$(MAKE) --no-print-directory secrets
	@echo "== gofmt"
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	@echo "== file format changes since the last release"
	go run ./cmd/schemadiff
	@echo "== go vet"
	go vet ./...
	@echo "== go test -race (includes internal/archtest, the module import rules)"
	go test -race ./...
	@echo "== web: typecheck, test, build"
	cd web && npm run typecheck && npm test && npm run build
	@echo "== e2e: typecheck (the tests themselves run with make e2e-smoke)"
	cd e2e && npm ci && npm run typecheck && npm run unit
	@echo "== ci passed"

# The end-to-end test: builds a Linux container with
# Minimill and the fake agent, and drives a fresh install through the GUI.
# Needs Docker. Tokens come from the Keychain (service minimill-e2e), the
# environment or e2e/.env. Output, traces and logs go to e2e/out/.
e2e-smoke:
	e2e/run.sh

e2e-deps:
	cd e2e && npm ci --no-audit --no-fund

# A separate Minimill to open in a browser, with data on every screen
# (e2e/seed/seed.yaml). It's built from this checkout, with the GUI and the
# fake agent as claude-agent-acp, and runs with its own HOME (a fresh temp
# folder, or DIR=<empty folder>) on a free port. It never touches your
# ~/.minimill or the daemon on port 7745, and refuses your real home.
# Runs keep starting, so Home always has steps that change, a question, a
# failure and a queued run; STILL=1 leaves that out. GUI changes show at
# once. Prints the URL and the folder; runs until Ctrl-C or
# `make preview-stop DIR=<folder>`, which also removes the folder.
preview:
	@node e2e/preview.ts check $(DIR)
	@$(MAKE) --no-print-directory preview-build
	@node e2e/preview.ts start $(DIR)

preview-build: build e2e-deps
	go build -o bin/fakeagent ./internal/agents/testdata/fakeagent

screenshots: export SCREENSHOT_LIST = $(LIST)
screenshots:
	@node e2e/screenshots.ts "$$SCREENSHOT_LIST"

preview-stop:
	@node e2e/preview.ts stop $(DIR)

# Starts release VERSION (draft or published) in a fresh Linux container, or
# with MAC=1 the Mac binary on your Mac, and prints the address. Add
# AGENTS=1 to MAC=1 to use your own coding agents in it. Checks the
# checksums and attestations. Ctrl-C stops it. See guides/testing.md.
try-release:
	@e2e/try-release.sh $(VERSION)

# The GUI and the daemon, both with live reload; opens the GUI on
# http://localhost:5173 once the daemon answers. Vite serves the GUI with hot reload; air
# (.air.toml) builds and starts the daemon, and rebuilds and restarts it
# when Go code changes. The daemon is your real one (~/.minimill): it replaces a running
# Minimill, and a restart stops agent steps that are running, as
# `minimill stop` does. Ctrl-C stops both. GUI only: `make dev-web`.
AIR := github.com/air-verse/air@v1.67.5

dev: web-deps
	@echo "== GUI: http://localhost:5173 · daemon: built and started by air, restarted when Go code changes"
	@(cd web && exec ./node_modules/.bin/vite) & vite=$$!; \
	(until curl -sf -o /dev/null http://localhost:5173/api/projects; do sleep 1; done; open http://localhost:5173) & opener=$$!; \
	trap 'kill $$vite $$opener 2>/dev/null' EXIT; \
	go run $(AIR) -c .air.toml

# The GUI with hot reload, talking to the daemon you started yourself.
dev-web: web-deps
	cd web && npm run dev
