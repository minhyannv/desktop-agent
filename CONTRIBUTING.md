# 贡献指南

> 简体中文 | [English](CONTRIBUTING.en.md)

感谢愿意改进 desktop-agent！本文说明本地开发、测试、代码约定与提交方式。

## 开发环境

- [Go 1.27.4+](https://go.dev/dl/)（版本以 `go.mod` 为准）
- [MyGo](https://github.com/egoist/mygo) CLI v0.9.0：`go install github.com/egoist/mygo/cmd/mygo@v0.9.0`
- 不需要 Node/Bun、WebView，也不要引入任何依赖 cgo 的第三方库（跨平台交叉编译依赖 `CGO_ENABLED=0`）

```sh
git clone https://github.com/minhyannv/desktop-agent.git
cd desktop-agent
mygo dev      # 开发模式：改动后自动重新编译并重启
```

正式版构建、多平台打包与签名公证见 [docs/releasing.md](docs/releasing.md)。

## 测试与检查

```sh
gofmt -w .
go build ./...
go test ./...
CGO_ENABLED=0 go test ./...
go vet ./...
mygo vet .
```

- 只跑单个测试：`go test ./backend/agent -run TestName`
- `mygo vet` 检查原生 UI 的构建期生命周期、goroutine 捕获等问题。
- **不要运行 `go test -race`**：历史上多次导致服务异常，需要竞态验证时改用普通测试或人工审查。
- 项目没有 Makefile / lint 配置，以上命令即为验证入口。

## 修改前的必读约定

完整工程约束见 [AGENTS.md](AGENTS.md)，以下是最容易踩到的几条：

- **依赖方向**：`frontend` → `backend.Backend` 接口 → `backend` 组装根 → 领域包。领域包不得反向依赖 `backend` / `frontend`，跨领域适配只放在 `backend/`。扩展 `Backend` 接口时需同步 `frontend/frontend_test.go` 与 `frontend/test_helpers_test.go` 的 `fakeBackend`。
- **改原生 UI 前**先读 `.agents/skills/mygo-maintenance/SKILL.md`（元素/part 生命周期、稳定 key、焦点与输入时序、`ui.NewTester` 测试）。
- **内置工具一个工具一个文件**（`backend/tools/`），新增或修改需同步 `definition_golden_test.go` 的 golden map、`definitionTools()` 与 `tools_safety_net_test.go`；工具描述不得点名其他工具。
- **新增 `AgentEventKind`** 需同步 `backend/agent/events.go`、`backend/view.go`、`frontend/events.go` 与 `frontend/events_dispatch_test.go`。
- **并发与安全**：后台 goroutine 一律经 `backend/safego.Go` 启动；应用数据经 `backend/fileutil` 原子写入；子进程环境经 `backend/safeenv` 过滤；公网 HTTP 外发统一走 `backend/netguard`；路径校验走 `backend/workspace` / `safePath`。不要绕过这些边界。
- **注释、UI 文案、提交信息以中文为主**；内置工具发给模型的描述为英文。
- 修改文档时同步更新对应的 `docs/` 文档与受影响的结构化测试基线。

## 提交规范

提交信息遵循 [Conventional Commits](https://www.conventionalcommits.org/)：

```
<type>(<scope>): <简要说明>

<可选正文：为什么这么改、影响范围>
```

常用 `type`：`feat`、`fix`、`refactor`、`docs`、`test`、`chore`、`perf`。`scope` 用受影响的区域，如 `agent`、`tools`、`plugin`、`frontend`、`cron`。

## 提交 Pull Request

1. 从 `main` 拉分支，一个 PR 只做一件事。
2. 本地通过「测试与检查」中的全部命令（至少 `gofmt -w .`、`go build ./...`、`go test ./...`、`go vet ./...`）。
3. 描述里写清楚改动动机、行为变化与验证方式；涉及 UI 的改动请附截图或录屏。
4. 涉及配置字段或用户可见行为的改动，同步更新 [README.md](README.md)、[docs/](docs/) 与测试基线。
5. CI 会运行 `go vet ./...`、`go build ./...` 与 `CGO_ENABLED=0 go test ./...`；不运行 `-race`。

提交即表示你的贡献可按项目的 [MIT 许可](LICENSE) 发布。
