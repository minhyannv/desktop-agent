# AGENTS.md

## 项目速览

- `desktop-agent` 是纯 Go 桌面 AI 编程代理（单 Go module，要求 Go 1.27.4+）。内置工具、技能、记忆、定时任务、MCP、插件包/插件市场、斜杠命令与具名子代理；原生 UI 基于 `github.com/egoist/mygo` + `onevra`，无 WebView、无 cgo；不要引入需要 cgo 的依赖，跨平台交叉编译依赖此约束。
- 入口 `main.go`：`backend.Setup(rootCtx)` 装配后端，`frontend.Run(sys)` 启动 UI；窗口关闭与 SIGINT/SIGTERM 统一走 `System.Shutdown()`。
- 目录职责与领域规则见 `README.md`。注释、UI 文案、提交信息以中文为主；内置工具发给模型的描述为英文。
- 修改 `frontend/` 原生 UI 前遵循 `.agents/skills/mygo-maintenance/SKILL.md`（元素/part 生命周期、稳定 key、焦点与输入时序、`ui.NewTester` 测试）。

## 常用命令

```sh
gofmt -w .
go build ./...
go test ./...
go test ./frontend -run TestName
CGO_ENABLED=0 go test ./...
go vet ./...
```

> 本环境禁止执行 `go test -race`：多次导致服务宕机。需要竞态验证时改用普通测试或人工审查，不要运行 `-race`。

项目没有 Makefile / CI / lint 配置；以上即为验证入口。

## 架构与边界

- 依赖方向：`frontend` → `backend.Backend` 端口（定义在 `frontend/frontend.go`，消费方所有，不要拆成更细接口）→ `backend` 门面/组装根 → 领域包。领域包不得反向依赖 `backend`/`frontend`；跨领域适配只放 `backend/`（如 `engine.go`、`cron_adapters.go`、`plugin_adapters.go`）。扩展 `Backend` 时同步 `frontend/frontend_test.go` 与 `frontend/test_helpers_test.go` 的 `fakeBackend`。
- `backend/` 是依赖注入的组装根；包级只放常量与纯函数，可变状态封装在结构体内。领域包保持独立，不要为了复用而跨领域借道。
- `backend/view.go` 与领域类型形状一致时使用类型别名，镜像常量从领域常量派生；只有形状确实不同（`CronJob`、`JobSpec`、`AgentEvent`）才在 `backend/view_convert.go` 保留转换。不要重新引入重复的镜像 DTO。
- 共享工具集（`setupTools`）同时供主 Agent、cron、子代理使用；`spawn_subagent`、`memory_write`、`memory_read`、`memory_search`、`ask_user` 由 `registerMainOnlyTools` 在共享表克隆给 cron 之前只注册到主 Agent（其中 cron 执行器在构造专属 Agent 时自行补挂只读的 `memory_read` / `memory_search`，不挂 `memory_write`），不要放进共享表。
- 内置工具一个工具一个文件，位于 `backend/tools/`；新增或修改工具需同步 `definition_golden_test.go` 的 golden map 与 `definitionTools()`（以及 `tools_safety_net_test.go` 的工具列表）。工具描述不得点名其他工具（有测试守护）。
- 插件/子代理：插件包、市场、userConfig、hooks、斜杠命令与具名子代理规则见 `docs/plugins.md`；插件 hooks 必须经 `hooks.NormalizeScriptHookConfig` 统一校验；插件/子代理变更需同步 `backend/plugin`、`backend/plugin_adapters.go`、`frontend/view_plugins.go` / `view_subagents.go` 与文档；`SubagentCatalog` 接口改动需同步测试 fake。

## 状态、并发与安全

- `chatApp` 的 UI 状态只在主线程（视图构建 / `win.Update` 回调）读写。阻塞操作放后台并用 `win.Update` 写回；优先复用 `runAsync`，所有后台 goroutine 经 `backend/safego.Go` 启动（禁止裸 `go`），以便 panic 被记录且不拖垮进程。`win == nil` 时 `runAsync` 同步执行、轮询跳过的行为是测试路径依赖，不要改成强制异步。
- 后台快照统一走 `pollSnapshotsAsync` 的序号与单飞机制，避免旧快照覆盖新状态；配置保存后按需把 `settings.cfg` 置 `nil` 使设置页缓存失效。
- 应用数据只经 `backend/fileutil` 原子写入（目录 0700 / 文件 0600）；子进程环境变量经 `backend/safeenv` 过滤（bash、MCP、hooks、插件市场 git/npm）；公网 HTTP 外发（web_fetch/web_search/插件市场下载）统一走 `backend/netguard`，不要自行构造默认 `http.Client` 访问不可信 URL；文件路径校验走 `backend/workspace` / `safePath` 并拦截链接逃逸；来自 LLM 的文件名必须白名单规整。不要用裸 `os.WriteFile` 或直接拼 `exec.Cmd.Env` 绕过这些边界。
- 新增 `AgentEventKind` 必须同步：`backend/agent/events.go`、`backend/view.go` 派生常量、`frontend/events.go` 的 `handleEvent` 分派、`frontend/events_dispatch_test.go` 的 `allKnownEventKinds`。
- 完整性测试的位置：`backend/system_setup_test.go` 锁定共享工具集数量与边界，`definition_golden_test.go` 锁定全部工具 schema，`frontend/events_dispatch_test.go` 锁定事件分派全覆盖；改动对应区域时同步更新这些基线。
