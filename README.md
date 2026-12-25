# Minimill

> A lightweight, local "software factory": define workflows of AI agents, start them from triggers, and step in when they need you. Everything runs on your laptop.

**Status:** v0.1 is built and being polished: workflows with agents over ACP, triggers, a GUI, and built-in connectors for GitHub, GitLab, Asana, Jira and Linear.

## The problem

"Software factories" are workflows of agents that take work from ticket to production, with human help when needed. Most are built as cloud platforms. That makes sense for organizations, but it has costs for an individual developer working across several clients:

- The cloud has to rebuild your environment: credentials, VPN access, toolchains, local services, test databases.
- You can't easily use the agent subscriptions you already have (Claude Code, Codex, Cursor…).
- Every client or project has a different stack, agents, tracker and rules.

Minimill runs **locally**, using the agents, credentials and dev environment already on your machine.

## What it does

1. **Workflows and agents as config.** Define multi-step workflows declaratively, for example: read ticket → implement → test and fix → security review and fix → approve → push → open PR. A workflow can live in its project's folder, committed with the code, or be shared across projects. Agents can write workflows too, through a bundled skill.
2. **Triggers.** Start workflows from events, such as a Jira ticket assigned to you, a PR review requested, a CI failure, a schedule, or a manual start. Polling is used, so no public URL or webhooks are needed.
3. **Any agent.** Adapters drive agent CLIs (Claude Code, Codex, Grok Build, …). Workflows refer to named agents (`implementer`, `reviewer`), and a folder's config can choose which runtime and model each agent uses for the repos beneath it.
4. **Human in the loop.** Agents can ask you questions or request approval through an MCP server that Minimill provides. Requests land in an inbox and send a notification, and the run continues when you answer.
5. **A GUI.** See what's running, follow transcripts live, review diffs, and answer inbox items.
6. **Settings follow your folders.** A `.minimill.yaml` in `~/work/company_a/` sets up credentials, git identity and agent choices for every repo beneath it, and none of it reaches `~/work/company_b/`. Each repo is a project in Minimill, workflows are bound to projects, and one ticket can start work in several of them.

## Principles

- **Local first, lean.** A single binary with no required external services.
- **Agents propose, Minimill acts.** Agents only change their own isolated workspace. Minimill performs outward actions (push, PR, tracker updates) in explicit steps that can be gated.
- **Safe by default.** Gates before outward actions, least privilege for each step, and ticket content treated as untrusted input.
- **Areas never mix.** One folder's credentials, code and logs never reach runs on repos elsewhere.
- **Agnostic.** No lock-in to a single agent vendor, tracker, language or toolchain.

## Development

Go and Node are pinned with [mise](https://mise.jdx.dev) (`mise.toml`). Node is only for building the GUI.

```sh
mise install        # installs the pinned Go and Node
make build          # builds the GUI (web/) and bin/minimill with it embedded
make test           # Go tests (includes internal/archtest, which enforces the module import rules) and the GUI's
go build ./cmd/minimill   # without Node: works, but the GUI is a placeholder page

bin/minimill start  # runs Minimill until Ctrl-C and opens the GUI; offers to replace one already running
bin/minimill stop   # stops it from another terminal
bin/minimill ui     # opens the GUI again, logged in
make dev            # the GUI with hot reload on http://localhost:5173, against the running daemon

bin/minimill config validate                       # your settings, triggers and folder configs
bin/minimill config show ~/work/acme/backend       # the layered settings for a repo
bin/minimill connector check ~/work/acme/backend jira
```

## Repository layout

| Folder | Purpose |
|---|---|
| [`cmd/minimill/`](cmd/minimill/) | The binary and composition root: the only package that wires modules together. |
| [`internal/contracts/`](internal/contracts/) | Interfaces and plain data types between modules, no logic. |
| [`internal/<module>/`](internal/) | One folder per module (`connectors`, `proc`, …). Modules import only contracts, never each other. |
| [`shipped/`](shipped/) | The built-in workflows, shared steps and agents (`ticket-to-pr` and its children), embedded in the binary. |
| [`web/`](web/) | The GUI: a Vue app, built by `make build` and embedded in the binary. It talks to the daemon only through the API. |
| [`guides/`](guides/) | Rules for working on the code (backend, GUI, testing), linked from [`AGENTS.md`](AGENTS.md). |

## Tentative decisions

Decided early; still open to revision:

- **Name:** Minimill (renamed from Pipeliner, 2026-11-28). A minimill is a small, efficient steel plant, the local alternative to a giant integrated mill. The CLI binary is `minimill`, not `mill`, which is already the Scala build tool's command. Since it's easy to misread as "minimal", always pair the name with the tagline ("a tiny, local software factory").
- **Language:** Go (single binary, good subprocess and concurrency support, low overhead).
- **Orchestration:** [DBOS Transact Go](https://github.com/dbos-inc/dbos-transact-golang) on SQLite, an embedded library that checkpoints each step (decided 2026-11-29 after a spike).
- **Triggers:** polling, not webhooks.
- **Human-in-the-loop:** an MCP server that Minimill provides to every agent.
- **Agent integration:** the [Agent Client Protocol (ACP)](https://agentclientprotocol.com) as the primary adapter, confirmed by a spike. Native CLI adapters are a fallback, not built.
- **Configuration:** projects with their own settings, folder configs instead of named client profiles, and triggers (event → workflow → project) kept outside the workflows.
- **Workspace isolation:** a plain git clone for each work item and repo (a ticket and its PR share one), so runs on the same workspace are serialized: one writer per branch. Minimill commits after every step and pushes from its own mirror, never from a repo an agent can write to.
- **Connectors:** integrations with external services (GitHub, Jira, …) behind one contract (watch, act, read), run as subprocesses so custom ones can be loaded from a folder.
