# Contributing

> [简体中文](CONTRIBUTING.md) | **English** · Back to [README](README.en.md)

Thanks for wanting to improve desktop-agent! This guide covers local development, testing, code conventions and how to submit changes.

## Development setup

- [Go 1.27.4+](https://go.dev/dl/) (the version in `go.mod` is authoritative)
- [MyGo](https://github.com/egoist/mygo) CLI v0.9.0: `go install github.com/egoist/mygo/cmd/mygo@v0.9.0`
- No Node/Bun, no WebView — and do not introduce any third-party library that needs cgo (cross-platform builds rely on `CGO_ENABLED=0`)

```sh
git clone https://github.com/minhyannv/desktop-agent.git
cd desktop-agent
mygo dev      # development mode: rebuild and restart on changes
```

Production builds, multi-platform packaging and code signing are documented in [docs/en/releasing.md](docs/en/releasing.md).

## Tests and checks

```sh
gofmt -w .
go build ./...
go test ./...
CGO_ENABLED=0 go test ./...
go vet ./...
mygo vet .
```

- Run a single test: `go test ./backend/agent -run TestName`
- `mygo vet` checks build-time lifecycle, goroutine capture and similar issues in the native UI.
- **Do not run `go test -race`**: it has repeatedly caused service failures in the past. Use ordinary tests or manual review for race concerns.
- The project has no Makefile or lint config; the commands above are the full verification entry points.

## Conventions to read before changing code

Full engineering constraints live in [AGENTS.md](AGENTS.md). The most common pitfalls:

- **Dependency direction**: `frontend` → `backend.Backend` interface → `backend` composition root → domain packages. Domain packages must not depend on `backend` / `frontend`; cross-domain adapters belong in `backend/`. Extending the `Backend` interface requires updating `fakeBackend` in `frontend/frontend_test.go` and `frontend/test_helpers_test.go`.
- **Read `.agents/skills/mygo-maintenance/SKILL.md` before touching the native UI** (element/part lifecycle, stable keys, focus and input timing, `ui.NewTester` tests).
- **One file per built-in tool** (`backend/tools/`); adding or changing a tool requires updating the golden map in `definition_golden_test.go`, `definitionTools()` and `tools_safety_net_test.go`. Tool descriptions must not name other tools.
- **Adding an `AgentEventKind`** requires updating `backend/agent/events.go`, `backend/view.go`, `frontend/events.go` and `frontend/events_dispatch_test.go`.
- **Concurrency and safety**: start background goroutines through `backend/safego.Go`; write app data through `backend/fileutil` atomically; filter subprocess environments with `backend/safeenv`; route all public HTTP egress through `backend/netguard`; validate paths with `backend/workspace` / `safePath`. Do not bypass these boundaries.
- **Comments, UI copy and commit messages are primarily in Chinese**; tool descriptions sent to the model are in English.
- When changing docs, update the corresponding `docs/` page (Chinese is canonical, `docs/en/` is the English translation) and any affected golden/test baselines.

## Commit conventions

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/):

```
<type>(<scope>): <short summary>

<optional body: why this change, what it affects>
```

Common `type`s: `feat`, `fix`, `refactor`, `docs`, `test`, `chore`, `perf`. Use the affected area for `scope`, e.g. `agent`, `tools`, `plugin`, `frontend`, `cron`.

## Pull requests

1. Branch from `main`; one PR does one thing.
2. Pass all commands in "Tests and checks" locally (at least `gofmt -w .`, `go build ./...`, `go test ./...`, `go vet ./...`).
3. Describe the motivation, behavior changes and how you verified them; attach screenshots or a recording for UI changes.
4. For config field or user-visible behavior changes, update [README.md](README.md) / [README.en.md](README.en.md), [docs/](docs/) and test baselines together.
5. CI runs `go vet ./...`, `go build ./...` and `CGO_ENABLED=0 go test ./...`; it does not run `-race`.

By contributing you agree that your contributions are released under the project's [MIT License](LICENSE).
