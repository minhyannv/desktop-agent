# Architecture & Directory Responsibilities

> [简体中文](../architecture.md) | **English** · Back to [README](../../README.en.md) · See also: [Data & Security](security.md)

Dependencies flow one way without cycles; each domain package owns its responsibility and does not borrow across domains; mutable state is always encapsulated in structs, with only constants and pure functions at package level:

```
frontend                    Native UI, drives the backend through the Backend port (interface)
   │
Composition root backend/   system.go · engine.go · facade.go · workspace_switch.go
   │                        export_logs.go · cron_adapters.go · view.go / view_convert.go
   │
Domain packages             ┌ agent   Agent core loop, system prompt, subagents, session restore
   │                        ├ cron    Scheduling domain + execution domain (ports: JobExecutor / EventSink)
   │                        ├ tools   All built-in tools (Tool interface + ToolRegistry)
   │                        ├ mcp     MCP client (official SDK)
   │                        ├ plugin  Skill plugin packages and marketplace distribution (skills only, no toggle/config)
   │                        ├ memory  Cross-session memory (single MEMORY.md file)
   │                        ├ skill   SKILL.md loading/validation, built-in skills and zip import
   │                        ├ artifact Versioned artifact storage (isolated per session)
   │                        ├ soul    Persona (SOUL.md, 4KB cap)
   │                        ├ session Session persistence
   │                        ├ plan    Todo plan storage
   │                        ├ compact Context compaction pure functions
   │                        ├ recovery Error recovery (retry, max_tokens, PromptTooLong)
   │                        ├ hooks   Hook system (built-in security/observation hooks + user script hooks)
   │                        ├ config  Config domain (models/MCP/SMTP/permissions/timezone/switches)
   │                        ├ sensitiveword Sensitive-word service
   │                        ├ logger  Log rotation and global secret scrubbing
   │                        └ mailer  SMTP sending (stdlib net/smtp)
   │
Foundation                  fileutil (0700/0600 atomic write) · textutil (text helpers, zero domain deps)
                            safeenv (subprocess env filtering) · safego (background goroutine guard)
                            netguard (constrained public HTTP client) · workspace (workspace path checks and switch lock)
```

Key design decisions:

- **Ports and adapters** — the frontend depends only on the `Backend` interface; the cron execution domain inverts dependencies through the `JobExecutor` / `EventSink` ports, leaving agent details in adapters in the composition root, so the cron package has zero agent dependency and can be tested independently.
- **Types live in their domain** — view types are reused as aliases when their shape matches the domain type; the SMTP config type `config.SMTPConfig` lives in the config domain and the mailer only consumes it; shared text helpers live in textutil instead of crossing domains.
- **Admission before trigger, no bookkeeping on rejection** — the timer callback first requests admission from the executor; only when admitted are LastRun/RunCount updated, a one-shot schedule unregistered and persisted. When shutdown or re-entrancy causes rejection, the task stays as-is and retries at the next due time, so nothing is silently lost.
- **One-shot task definitions are kept** — after firing, a one-shot task is only unregistered from the scheduler; its definition stays visible and is marked completed/missed in the list.
- **Per-Agent instance isolation and concurrent sessions** — every session has its own Agent runtime, bound to its workspace directory and tool table; the start of a turn binds a model/client snapshot, saved config applies from the next turn, while helper LLM calls immediately take the latest snapshot. Turn execution ownership (`tryBeginTurn`) is per session, runtime initialization is single-flight without holding the global lock, and multiple sessions in the same workspace as well as multiple workspaces run in parallel.
- **State sync follows server monotonic versions** — the backend `StateVersion` increases monotonically when write facades commit and events are emitted (pure reads do not bump it), and `AgentEvent.Version` carries the event version; the frontend compares `StateVersion` before and after fetching snapshots (seqlock-consistent snapshot) and accepts each domain by an optimistic watermark `version >= minVersion`, replacing local request-sequence guessing; cron clears running state before emitting the finish event, guaranteeing that snapshots after the finish event's version no longer contain running state for ended tasks.
- **Strongly typed Anthropic / Responses protocol construction** — `model_raw.go` builds Anthropic / Responses request messages and tool blocks with strongly typed structs; before sending, history tool-call `arguments` are validated (empty args become `{}`, invalid JSON or non-object JSON is an error instead of faking `_raw`); unknown message part types that aren't adapted become explicit explanatory text blocks instead of being silently dropped; private thinking replay fields never leak into requests.

## Directory responsibilities

| Directory | Responsibility |
|-----------|----------------|
| `main.go` | Entry point: single-instance lock + signal handling + `backend.Setup()` + `frontend.Run` |
| `mygo.json` | MyGo app metadata: app name, identifier, version and output directory |
| `backend/` | Composition root: Setup, TurnEngine, System facade, multi-workspace and worktree isolation, log and session export, cron port adapters, view types |
| `backend/agent/` | Agent core loop, system prompt, tool dispatch, subagents, sessions and compaction recovery, events |
| `backend/cron/` | Scheduled-task domain: scheduler (persisted definitions + active schedules) + executor (admission at due time / overlap / timeout / run history) |
| `backend/tools/` | All built-in tools (one file per tool): Tool interface + ToolRegistry + 27 built-in tools; `web_http.go` is the shared constrained HTTP client |
| `backend/config/` | Config domain: models / MCP / SMTP / permissions / web search / timezone / script hooks / switches and load protection |
| `backend/mcp/` | MCP plugin system (stdio / sse / http, official SDK, tool pool and reconnects) |
| `backend/plugin/` | Skill plugin domain: manifest/skill validation, `installed.json` registry, marketplace cache distribution and install/update/uninstall |
| `backend/netguard/` | Constrained public HTTP client: dial-time IP checks (reject loopback/private/cloud metadata/reserved ranges), 80/443 port restriction, per-hop redirect validation (shared by web_fetch / web_search / plugin marketplace) |
| `backend/memory/` | Cross-session memory: single-file `MEMORY.md` free-form storage (symmetric with `soul.Store`: injected into system prompt every turn, stored verbatim (no automatic scrubbing), empty content deletes the file, 8KB cap with truncation / master switch) |
| `backend/artifact/` | Versioned artifact storage: per-session directory isolation, automatic versioning for same-name files (first version 0), metadata and content atomically written to separate files, filename whitelist validation, 10MB per-version cap |
| `backend/soul/` | Persona: user-level `SOUL.md` read/write (4KB cap, symlink protection, empty content removes the file) |
| `backend/skill/` | SKILL.md frontmatter parsing/validation, resource access, zip import and materialization of embedded built-in skills |
| `backend/session/` | Session persistence: Store + turn summary types (with degraded-load protection) |
| `backend/plan/` | Todo plan storage |
| `backend/compact/` | Context compaction pure-function library (L1–L4, reflection summary and tail trimming) |
| `backend/recovery/` | Error recovery: transient retry, PromptTooLong detection and in-turn recovery state |
| `backend/hooks/` | Hook system: permission approval, bash hard deny and out-of-workspace static checks, logging, large output, sensitive-word blocking + user script hook execution |
| `backend/sensitiveword/` | Sensitive-word service (go-swd wrapper: switch + atomic hot reload of custom word lists + Check) |
| `backend/logger/` | Log initialization, rotation and global credential scrubbing |
| `backend/mailer/` | SMTP sending (implicit TLS on 465 / STARTTLS otherwise) |
| `backend/fileutil/` | Unified application data writes: 0700 directory / 0600 file / atomic replace / stale temp-file sweep |
| `backend/safeenv/` | Subprocess env filtering: credential-like keys and proxy configs carrying credentials are not inherited |
| `backend/safego/` | Unified background goroutine launcher: panic capture + task name/stack logging so a single task crash never takes down the process |
| `backend/workspace/` | Multi-workspace registry and path validation: lexical + physical double checks, symlink/junction rejection, data-directory overlap rejection |
| `backend/worktree/` | Git worktree task isolation: create/diff/status precheck/auto-commit merge/safe removal (registered repository paths only) |
| `backend/textutil/` | Shared text helpers (slug/truncate/scrub/encoding), zero domain dependencies |
| `frontend/` | Native UI: multi-workspace sidebar, conversation stream, scheduled tasks, tools/MCP, skills, subagents, plugins/marketplace, persona, memory, settings, desktop integration |
| `docs/` | Topic docs (`hooks.md`: script hook config and I/O protocol; `plugins.md`: skill plugins/marketplace/named subagents); Chinese is canonical, `docs/en/` holds the English translations |
| `resources/` | Embedded resources: app icon `icon.png` and built-in skills `skills/` (currently `skill-creator` from anthropics/skills, Apache-2.0, see `LICENSE.txt`) |
| `.agents/skills/` | MyGo maintenance and native module skill docs (for AI coding agents) |
