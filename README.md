# desktop-agent

桌面端 AI 编程代理，原生 UI 应用（mygo native UI，无 WebView）。

## 功能概述
一体化代理工作台：agent loop、工具使用、权限控制、hooks、todo、subagent、skill 加载、上下文压缩、memory、system prompt、错误恢复、cron 调度和 MCP 插件等全部能力。工具一律在回合内同步执行，一切围绕单回合完成任务目标。

## 客户视角核心能力
- **流式回复**：模型输出逐块实时显示，工具调用之间的多段文本都会保留；每次 LLM 输出尝试带独立 StreamID，失败重试不会留下半截文本。端点不支持流式时后端自动降级为普通请求。
- **随时中断**：对话回合进行中可点 Stop 中断，工具调用后安全收尾，不留悬挂 tool_use；界面显示为中性「已停止」，不误报为错误。
- **多模型随时切换**：设置页维护模型列表（可增删改，每个模型的 API 地址与 Key 均为必填、互不继承）；输入框左下角的模型选择器点选即切换并落盘，主代理与记忆链路同步热切换。
- **配置即改即用**：保存校验真实写盘结果并给出成功/失败回执，所有字段「所见即所得」（清空即真的清空），Key 掩码输入；回合进行中改动下一回合完全生效并有提示。旧版「主模型 + 备用模型」与 529 熔断自动降级已下线——429/5xx/529/超时仍按指数退避重试，但绝不自动换模型；当前回合始终使用回合开头绑定的模型与客户端。
- **工具调用闭环**：每次 `tool_start` 必有配对 `tool_end`（含 completed/denied/error/cancelled 结果状态），参数解析失败、权限拒绝、中途停止都不会让工具卡永久转圈；回合收尾还有兜底收敛。
- **计划（todo）回合内完成、按回合清空**：动手前规划、执行中更新、回复前清空；模型给出最终文本但仍有未完成项时自动提醒继续（最多 3 次防死循环），连续 3 轮未更新待办也会提醒。每次用户主动输入的新回合从空清单开始（上一回合完成的计划不再显示）；计划随回合摘要落盘，切会话/重启按快照还原。
- **定时任务完整可选行为 + 邮件通知**：面板可设置周期性/一次性、单次超时、重叠策略（跳过/排队）、完成后邮件通知及收件人；`cron_fire`/`cron_end` 即时更新运行态与运行历史，无需等 2 秒轮询。设置页配置 SMTP（服务器/端口/账号/授权码/发件人，支持发测试邮件），任务开启通知后将运行结果发到指定邮箱；通知不再注入对话流。
- **MCP 行内管理**：能力页可逐个连接/重试/断开 MCP 服务器，连接错误就地展示，工具可逐个开关；新增表单与连接失败均有明确反馈。
- **危险操作二次确认**：删除会话、定时任务、MCP 服务器等不可逆动作均需确认后执行。
- **活动即对话流**：会话内事件就地渲染为工具卡与系统提示行，不设独立的全局活动镜像；定时任务运行态就地显示在任务卡片上。
- **对话历史持久化**：重启自动恢复最近对话（`.sessions/<id>/session.json` 为权威整体快照），失败/取消的回合状态、工具步骤、系统提示行与计划快照一并还原；后端切换会话时前端自动跟随。
- **回合内闭环**：工具在回合内同步执行，结果即调即用，无后台任务与唤醒回合。
- **定时任务的取消与保护分离**：点「取消运行」只结束当次执行，不会停用任务；仅连续 3 次真实失败/超时才自动停用（面板标注原因），点「启用」即恢复并清零失败计数。
- **运行日志**：常驻 slog 日志写入 `~/.desktop-agent/logs/agent-<日期>.log`，保留 7 天，关键路径（启动、回合、配置修改、MCP）均有埋点。
- **日志导出**：设置页一键导出 `workDir/logs-<时间戳>.zip`（slog 落盘日志）。
- **版本信息**：关于区显示版本号（构建时注入）与 Go 版本。

## 构建
```powershell
go build -buildvcs=false -ldflags "-X desktop-agent/backend.Version=1.0.0" -o desktop-agent.exe .
go test ./...
```
未注入时版本号显示 `dev`。

### 多平台产物构建
UI 为纯 Go 原生栈（mygo + onevra，无 WebView、无 cgo），可直接交叉编译出全平台产物：

```powershell
$version = "1.0.0"
$ldflags = "-s -w -X desktop-agent/backend.Version=$version"

# 当前平台（Windows）
go build -buildvcs=false -trimpath -ldflags $ldflags -o "dist/desktop-agent-windows-amd64.exe" .

# Linux
$env:GOOS="linux";   $env:GOARCH="amd64"; go build -buildvcs=false -trimpath -ldflags $ldflags -o "dist/desktop-agent-linux-amd64" .; $env:GOOS=$null; $env:GOARCH=$null

# macOS（Apple Silicon / Intel）
$env:GOOS="darwin";  $env:GOARCH="arm64"; go build -buildvcs=false -trimpath -ldflags $ldflags -o "dist/desktop-agent-darwin-arm64" .; $env:GOARCH="amd64"; go build -buildvcs=false -trimpath -ldflags $ldflags -o "dist/desktop-agent-darwin-amd64" .; $env:GOOS=$null; $env:GOARCH=$null
```

说明：
- `-s -w` 去符号表可减小约 30% 体积；`-trimpath` 使产物路径无关、可复现。
- macOS 产物为裸二进制，双击运行需先 `chmod +x` 并通过 Gatekeeper（`xattr -d com.apple.quarantine <binary>` 或对 dmg 签名公证）。
- Windows 产物建议随附一个软代码签名，避免 SmartScreen 拦截。
- 平台数据目录统一为 `~/.desktop-agent`（`%USERPROFILE%\.desktop-agent`）。

## 配置
全部通过设置页（界面）配置：模型列表（名称 + **必填**的独立 API 地址与 Key）、当前模型、SMTP 邮件通知（启用/服务器/端口/账号/密码或授权码/发件人，可发测试邮件验证）。保存后写入 `~/.desktop-agent/config.json` 并热切换生效；不支持环境变量配置模型。SMTP 端口 465 走隐式 TLS，其余端口走 STARTTLS；QQ/163 等邮箱通常用授权码而非登录密码。

`config.json` 的 `model` 段结构：

```json
{
  "model": {
    "active": "gpt-4o",
    "models": [
      { "name": "gpt-4o", "baseUrl": "https://api.openai.com/v1", "apiKey": "sk-..." },
      { "name": "claude-x", "baseUrl": "https://another/v1", "apiKey": "sk-..." }
    ]
  }
}
```

`models[].baseUrl` / `apiKey` 对每个模型都必填，不存在全局默认或继承；`active` 必须是列表中的名称。旧版「主模型 + 备用模型」配置已下线，不再自动迁移；首次运行只写入一个空的 `gpt-4o` 占位模型，需要在设置页补齐连接信息后才能发起请求。

## 应用数据安全
配置文件含明文 API Key 与 SMTP 密码/授权码，按 `0600` 落盘、目录 `0700`。全部应用数据（会话整体快照、cron 定义与运行记录、compact 的工具结果与 transcript、记忆文件与索引、运行日志）统一走 `backend/fileutil`：同目录临时文件 + `fsync` + `rename` 原子替换，进程崩溃不会留下半份数据；旧版本遗留的宽松权限在启动时收紧。用户工作区里的源码文件**不**走这条链路，仍由文件工具按常规权限写入，避免把项目文件改成 `0600`。

- **路径校验**：文件工具（read / write / edit）经 `safePath` 双重校验 —— 先按 `filepath.Rel` 做词法越界检查，再对路径里已存在的最长祖先 `EvalSymlinks`，确认解析后的真实路径仍在工作区内，阻止「工作区内软链接指向外部」的逃逸；返回真实路径供后续 IO，避免检查与打开之间链接被替换。`..config` 这类合法文件名不会被误判。
- **不可信文件名**：记忆文件名来自 LLM 输出，`slugify` 只保留字母/数字/下划线/连字符，`.` `/` `\` 与控制字符一律折叠，杜绝 `..\..\evil` 的任意路径写；工具结果落盘的 `toolUseID` 同样先规整。
- **生命周期**：MCP 单次调用 60s 超时（连接 30s）；`System.Shutdown()` 由窗口关闭或 SIGINT/SIGTERM 触发，统一停回合/调度器、关闭 MCP 子进程并收日志。

## 活动归位
活动不再有独立的全局弹层：`handleEvent` 单一入口把事件分发到各自的归属 —— 会话内活动就地渲染为对话流（工具卡 + 系统提示行），`cron_fire`/`cron_end` 即时更新定时任务面板的运行态与运行历史（不进对话流）。不维护 `activity` 旁路镜像、也不随会话落盘。

## 前后端协议
- 请求方法：`Submit` / `LastAssistantText` / `ListCronJobs` / `CreateCronJob` / `UpdateCronJob` / `SessionID` / `Config` / `SetActiveModel` / `SaveModels` 等
- 事件通道：`SetOnEvent` → `AgentEvent`（`Kind` / `Tool` / `Text` / `Detail` / `Status` / `StreamID`）
  - 生命周期：`turn_start` / `turn_end` / `turn_cancel` / `error`
  - 工具：`tool_start` / `tool_end`（`Status` = completed / denied / error / cancelled，与回合摘要的 `Steps` 同口径）
  - 流式输出：`text_delta`（增量，带 `StreamID`）/ `text_commit`（本轮全文定稿）。每次 LLM 输出尝试换新 ID，前端据此丢弃失败重试的半截文本；端点不支持 `stream` 时后端自动降级为非流式 `New`。
  - 协作与压缩：`cron_fire` / `cron_end` / `compact_*`（已无 `cron_notice`：完成通知改走邮件，不进对话流）
  - 配置项修改：`SetActiveModel` / `SaveModels` / `SetSMTP` / `AddMCPServer` 返回写盘错误；其余 setter 的失败经返回值在 UI 顶部提示条反馈。模型列表与选中项随 2 秒状态快照同步，切换/保存后立即补拉一次避免旧快照闪回。

## 目录结构
| 目录 | 职责 |
|------|------|
| `main.go` | 入口：`backend.Setup()` + `frontend.Run` |
| `backend/` | 组装根：`system.go`（Setup）、`engine.go`（TurnEngine）、`facade.go`（System 门面） |
| `backend/agent/` | Agent 核心循环、系统提示词、压缩、错误恢复、子代理、定时任务独立执行器 |
| `backend/tools/` | Tool 接口 + ToolRegistry + 文件/bash/glob/todo 等基础工具 |
| `backend/config/` | 配置加载 |
| `backend/fileutil/` | 应用数据统一写入：0700 目录 / 0600 文件 / 原子替换 |
| `backend/hooks/` | Hook 系统（权限、日志、上下文注入等） |
| `backend/memory/` | 跨会话记忆持久化 |
| `backend/skill/` | Skill 加载 |
| `backend/cron/` | Cron 调度器 |
| `backend/mailer/` | SMTP 邮件通知发信（标准库 net/smtp，465 隐式 TLS / 其余 STARTTLS） |
| `backend/mcp/` | MCP 插件系统（官方 SDK） |
| `backend/textutil/` | 文本工具函数 |
| `frontend/` | 原生 UI：对话流（流式输出）、定时任务、工具/技能/记忆、设置、会话管理 |

## 依赖
- `github.com/openai/openai-go/v3`
- `gopkg.in/yaml.v3`
- `github.com/modelcontextprotocol/go-sdk` v1.6.1
