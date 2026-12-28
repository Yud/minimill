# Minimill

> A tiny, local software factory: define workflows of AI agents, start them from triggers, and step in when they need you. Everything runs on your laptop.

**Early version.** Minimill is going public, but this is not the 0.1 release. Expect rough edges, missing pieces and changes between versions. Try it on a repo you can afford to experiment with, and tell us what breaks.

## What it does

A "software factory" is a workflow of agents that takes work from a ticket to a pull request, with a person stepping in when needed. Most are cloud platforms. Minimill runs on your own machine instead, with the agents, credentials and dev environment you already have.

- **Workflows as config.** A workflow is a list of steps, for example: read the ticket, implement, test and fix, review security, ask you to approve, push, open a PR, then follow the PR. Minimill ships a `ticket-to-pr` workflow with these steps. You can write your own.
- **Triggers.** A workflow can start from an event, such as a ticket assigned to you, a review request, a CI failure or a manual start. Minimill polls the service, so it needs no public URL or webhook.
- **Your agents.** Minimill drives coding agents through the [Agent Client Protocol](https://agentclientprotocol.com) (ACP): Claude Code, Codex and Grok Build. It uses your own login for each.
- **You stay in the loop.** An agent can ask you a question or ask for approval. The request lands in an inbox in the GUI, and the run continues when you answer.
- **A GUI.** See what's running, follow transcripts live, review diffs and answer the inbox.
- **Connectors.** Built in: GitHub, GitLab, Asana, Jira, Linear and Notion. You can write your own in Go (`minimill docs connectors` prints the guide).
- **Settings follow your folders.** A `.minimill.yaml` in `~/work/company_a/` sets credentials, git identity and agent choices for every repo beneath it. None of it reaches `~/work/company_b/`.

How it keeps your work safe:

- Each run works in its own git clone. Minimill never changes your checkout.
- Agents only change their clone. Minimill itself pushes, opens PRs and updates trackers, in separate steps that can ask for your approval first.
- Ticket text is treated as untrusted input.

## Requirements

- macOS or Linux.
- `git`.
- At least one coding agent, installed and signed in. Claude Code and Codex also need an [ACP](https://github.com/agentclientprotocol) adapter (the program Minimill talks to), which you install with npm. Minimill looks for the adapter, or `grok`, on your `PATH`.
  - Claude Code: [claude-agent-acp](https://github.com/agentclientprotocol/claude-agent-acp), `npm install -g @agentclientprotocol/claude-agent-acp` (needs Node 22 or newer)
  - Codex: [codex-acp](https://github.com/agentclientprotocol/codex-acp), `npm install -g @agentclientprotocol/codex-acp` (needs Node)
  - Grok Build: no adapter. Minimill runs `grok` itself.
- A git repo to work on.
- To build from source: [mise](https://mise.jdx.dev), which installs the pinned Go and Node versions. The build uses Node only for the GUI.
- To read tickets and open PRs: an access token for your tracker and code host.

## Install

There are no prebuilt releases yet. Build from source:

```sh
git clone <this repository>
cd minimill
mise install        # the pinned Go and Node
make build          # builds the GUI and bin/minimill with it embedded
```

Put `bin/minimill` on your `PATH`, or run it from there. Without Node, `go build -o bin/minimill ./cmd/minimill` also works, but the GUI is then a placeholder page.

## First run

```sh
bin/minimill start
```

Minimill runs until you press Ctrl-C, and opens the GUI at `http://127.0.0.1:7745`. The setup there asks you to:

1. Pick a git checkout to work on (a **project**). You can also add one with `minimill project add <path>`.
2. Pick the agent runtime for it, and test it. The test opens a session without a prompt, so it costs nothing.
3. Set the git name and email for Minimill's commits, and the command that runs the repo's tests (for example `make test`).

Then connect your tracker and code host, and start a workflow such as `ticket-to-pr`.

Useful commands:

```sh
bin/minimill stop                                  # stop it from another terminal
bin/minimill ui                                    # open the GUI again, logged in
bin/minimill config validate                       # check your settings, triggers and folder configs
bin/minimill config show ~/work/acme/backend       # the layered settings for a repo
bin/minimill connector check ~/work/acme/backend jira
bin/minimill logs -f                               # print the log; -f follows it live
bin/minimill help                                  # every command
```

## Reporting a bug

Minimill also writes its log to `~/.minimill/logs/minimill.log`, readable only by you. It keeps three older files of up to 5 MB each. `minimill logs` prints it, also after Minimill has stopped or crashed. A crash (a Go panic) is in it too. Tokens are never written to it.

Attach the log to a bug report, but read it first: it can hold project names, file paths and ticket links.

## Screenshots

Screenshots are coming.

## Current limits

- It's an early version: commands, settings and file formats may change.
- No prebuilt binaries or package-manager install. You build it yourself.
- macOS and Linux only.
- Agent steps use your own agent login, so they cost what that costs.
- Codex and Grok Build still load the MCP servers (tool servers) from their own config files. Claude Code loads only Minimill's.
- Custom connectors must be written in Go.
- It runs on one machine, for one person. There is no team or cloud mode.

## Development

```sh
make test           # Go tests and the GUI's tests
make dev            # the GUI with hot reload on http://localhost:5173, against the running daemon
make ci             # the full check, before you push
```

Code layout:

| Folder | Purpose |
|---|---|
| [`cmd/minimill/`](cmd/minimill/) | The binary and composition root: the only package that wires modules together. |
| [`internal/`](internal/) | One folder per module. Modules import only `internal/contracts`, never each other. |
| [`shipped/`](shipped/) | The built-in workflows, shared steps and agents, embedded in the binary. |
| [`web/`](web/) | The GUI: a Vue app, embedded in the binary. It talks to the daemon only through the API. |

## License

MIT. See [`LICENSE`](LICENSE).
