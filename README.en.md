<div align="center">

<img src="resources/icon.png" width="128" alt="desktop-agent" />

# desktop-agent

**Desktop AI assistant — native UI, no WebView, pure Go**

[![Go](https://img.shields.io/github/go-mod/go-version/minhyannv/desktop-agent?logo=go&logoColor=white)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-blue)](docs/en/releasing.md)
[![CI](https://github.com/minhyannv/desktop-agent/actions/workflows/ci.yml/badge.svg)](https://github.com/minhyannv/desktop-agent/actions/workflows/ci.yml)

An all-in-one agent workbench: agent loop, tool calling, permission control, hooks, todo plans, subagents, Skills, context compaction, cross-session memory, error recovery, scheduled tasks, MCP plugins and desktop integration.

English | [简体中文](README.md)

</div>

---

## Features

- **Native streaming UI** — drawn in pure Go (`mygo` + `onevra`), no WebView and no cgo. Streaming failures are retried without leaving partial text, and endpoints without streaming support fall back to plain requests.
- **Full agent loop** — 27 built-in tools across file/exec, artifacts, skills/memory, collaboration/context, network and scheduled tasks; multiple tool calls in one turn run concurrently and results are written back in order. MCP (stdio / sse / http) tools are registered dynamically as `mcp__{server}__{tool}`.
- **Persistent sessions** — multiple workspaces each keep their own task list, and multiple sessions can run concurrently in the same workspace; conversation history (including failed turns, tool steps, plan snapshots, reasoning and steering) is stored on disk and restored on restart, with Markdown export and image input (up to 8 images, 10MB each).
- **Versioned artifacts** — the model can save text or workspace files as per-session artifacts; saving the same name increments the version and keeps history under `artifacts/` in the data directory.
- **Context compaction & error recovery** — a four-stage compaction pipeline (offload large results, trim, placeholder, LLM summary) plus exponential backoff for transient errors and `max_tokens` limit escalation with bounded continuation.
- **Memory & persona** — plain Markdown files: cross-session memory (`.memory/MEMORY.md`, 8KB cap) and persona (`SOUL.md`, 4KB cap), both editable in the UI.
- **Skills & plugins** — strict agentskills.io `SKILL.md` parsing with a bundled `skill-creator`; plugins contain skills only and can be installed from official or custom marketplaces with staged replace and rollback.
- **Named subagents** — user-defined subagents with explicit tool / skill / MCP allow-lists (empty by default), optional model override, non-recursive.
- **Scheduled tasks** — cron and one-shot tasks explicitly bound to a workspace, with admission control, overlap skipping, timeouts and run history; unattended runs auto-reject tools that require approval.
- **Permissions & hooks** — hard deny rules, per-tool approval (once / session / allow) and out-of-workspace approval, plus scriptable hooks for 8 lifecycle events.
- **Multiple providers** — OpenAI Chat Completions / Responses, Anthropic Messages and Azure OpenAI; API keys live in the system keychain (fallback: 0600 `secrets.json`); session-level model switching and model health status.
- **Desktop integration** — single-instance lock, tray, global quick-ask hotkey, system notifications, theme and UI language (简体中文 / English), config/data backup and multi-workspace management (workspace paths are validated against symlinks/junctions; Git workspaces can isolate tasks in per-task git worktrees with confirmation before merging and auto-commit of uncommitted changes).

## Installation

**Prebuilt packages**

Download the package for your platform from [GitHub Releases](https://github.com/minhyannv/desktop-agent/releases): Windows installer, macOS disk image, Linux tarball, `.deb`, `.rpm` and an Arch `PKGBUILD`. See [Building, distribution & signing](docs/en/releasing.md) for build outputs, signing and notarization.

**From source**

Requires [Go 1.27.4+](https://go.dev/dl/) and the [MyGo](https://github.com/egoist/mygo) CLI v0.9.0 (matching `go.mod`). No Node/Bun, no WebView, no cgo.

```sh
go install github.com/egoist/mygo/cmd/mygo@v0.9.0

git clone https://github.com/minhyannv/desktop-agent.git
cd desktop-agent
mygo dev
```

`mygo dev` builds and launches the development app (window title suffixed with `Dev`, bundle identifier `io.github.minhyannv.desktop-agent.dev`, isolated data directory) and rebuilds on changes. On first launch no provider, model or MCP server is preconfigured; the settings page opens automatically.

Production builds (`mygo build`), multi-platform packaging and code signing are documented in [Building, distribution & signing](docs/en/releasing.md).

## Documentation

| Document | Contents |
|----------|----------|
| [docs/en/configuration.md](docs/en/configuration.md) | `config.json` reference: models, permissions, SMTP, web search, timezone, sensitive words, MCP, subagents |
| [docs/en/tools.md](docs/en/tools.md) | The 27 built-in tools and their availability per agent role |
| [docs/en/hooks.md](docs/en/hooks.md) | Script hook configuration, 8 lifecycle events and stdin/stdout protocol |
| [docs/en/plugins.md](docs/en/plugins.md) | Skill plugin package format, marketplaces and named subagents |
| [docs/en/architecture.md](docs/en/architecture.md) | Layering, key design decisions and directory responsibilities |
| [docs/en/security.md](docs/en/security.md) | Data directory layout and security boundaries |
| [docs/en/releasing.md](docs/en/releasing.md) | Build outputs, version injection, macOS signing/notarization and Windows code signing |
| [CONTRIBUTING.en.md](CONTRIBUTING.en.md) | Development setup, tests, commit conventions and pull requests |
| [SECURITY.en.md](SECURITY.en.md) | Vulnerability reporting |
| [AGENTS.md](AGENTS.md) | Engineering constraints and architecture boundaries for AI coding agents (Chinese) |

## Development

```sh
go test ./...
CGO_ENABLED=0 go test ./...
go vet ./...
mygo vet .
```

## License & Acknowledgements

Released under the [MIT License](LICENSE).

- UI and packaging rely on [MyGo](https://github.com/egoist/mygo) and [onevra](https://github.com/oneo-me/onevra).
- Sensitive-word data comes from [go-swd](https://github.com/kirklin/go-swd); the MCP client uses the [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk). Other dependencies are listed in `go.mod`.
- The bundled `skill-creator` skill is from [anthropics/skills](https://github.com/anthropics/skills), licensed under Apache-2.0 (see `resources/skills/skill-creator/LICENSE.txt`).
