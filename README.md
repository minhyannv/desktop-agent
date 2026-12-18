<div align="center">

<img src="resources/icon.png" width="128" alt="desktop-agent" />

# desktop-agent

**桌面端 AI 编程代理 — 原生 UI，无 WebView**

[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-blue)](#构建)

一站式代理工作台：agent loop、工具调用、权限控制、hooks、计划（todo）、子代理、skill、上下文压缩、跨会话记忆、错误恢复、定时任务与 MCP 插件。

</div>

---

## 特性

- **原生 UI 流式对话** — 纯 Go 绘制（mygo + onevra，无 WebView、无 cgo）。模型输出逐块实时渲染，工具调用之间的多段文本全部保留；流式失败自动重试且不留半截文本，端点不支持流式时自动降级为普通请求。
- **完整工具集** — 21 个内置工具，一个工具一个文件：bash、read_file / write_file / edit_file、glob、todo_write（计划）、spawn_subagent（子代理）、compact（上下文压缩）、load_skill / list_skills / load_skill_resource、memory_write / memory_read、web_fetch、web_search、send_email（邮件发送）、get_current_time（当前时间）、ask_user、create_schedule_task / list_schedule_tasks / delete_schedule_task。工具一律在回合内同步执行，结果即调即用；MCP 工具动态注册。
- **可切换工作目录** — 侧栏显示当前工作区目录，可打开弹窗选择文件夹或点最近目录一键切换。切换仅改变文件工具根目录、bash 当前目录、系统提示工作目录与越界审批边界；会话、历史、记忆、技能与定时任务始终全局共享。目标必须是已存在目录且不能位于数据目录内或包含数据目录（含符号链接解析），回合或定时任务运行中拒绝切换；当前目录与最近目录（合计上限 8 项）持久化到 `workspace.json`，重启自动恢复有效目录。
- **联网抓页** — `web_fetch` 把公开网页转成可读文本，零配置、不需要搜索服务或 API Key。仅允许 http/https 的 80/443；DNS 解析后拒绝回环、私网与云元数据地址，重定向最多 5 跳且每跳重新校验，响应上限 512KB、正文上限 2 万字符。
- **联网搜索** — `web_search` 支持 Brave / Tavily / DuckDuckGo 三种后端：默认 DuckDuckGo，零配置直接可用；Brave / Tavily 在设置页填入 API Key 启用。默认返回 5 条结果。
- **当前时间** — `get_current_time` 无参数，返回本地时间、ISO 8601、星期、时区名、UTC 与 Unix 时间戳；主 Agent、定时任务与子代理均可使用。时区在设置页「助手」分组选择（默认跟随系统，保存后下一次查询立即生效）。日期不写入系统提示，避免破坏跨回合前缀缓存；模型遇到日期、时间、星期或相对时间请求时先调用该工具。
- **两级自定义指令** — 全局指令保存在 `~/.desktop-agent/instructions.md`（设置页「助手」分组编辑），项目指令自动只读读取当前工作区根目录的 `AGENTS.md`，切换工作区后刷新，外部修改在下一回合按 mtime + size 检查生效。单级上限 8KB，超限明确报错而不静默截断；项目指令经工作区安全路径解析并拒绝符号链接逃逸。注入固定顺序为全局指令 → 项目指令 → 工具/技能规则 → 工作目录/记忆；优先级为应用安全规则与权限审批 > 项目指令 > 全局指令 > 记忆中的历史偏好，指令不能覆盖安全与审批限制。子代理与定时任务同样携带两级指令。
- **模型征询** — 需要用户在几个明确方案间拍板时，主 Agent 可调用 `ask_user` 弹出 2~4 个选项（无自由文本）。关闭弹窗、按 Stop 或无人值守执行都按「未作答」返回，模型会基于已有信息继续；定时任务与子代理拿不到这个工具。
- **多模型随时切换** — 设置页维护模型列表，每个模型有独立的 API 地址与 Key（必填、互不继承）；每个模型可单独填写可选生成参数：温度、Top P、最大 tokens、频率/存在惩罚、随机种子与思考强度（留空使用端点默认值；思考强度可选 none/minimal/low/medium/high/xhigh/max，选择后同时发送 `reasoning_effort` 与 `chat_template_kwargs.enable_thinking` 兼容 Ollama/vLLM/llama.cpp）。输入框旁点选即切换并落盘，主代理与记忆链路同步热切换。
- **思考过程展示** — 流式与非流式响应都会解析 `reasoning_content` / `reasoning` / `thinking` 等常见思考字段，在回合内以可折叠「思考过程」块实时展示（运行中提示「正在思考…」），定稿后随回合摘要持久化，重启与切换会话后可继续查看。
- **定时任务** — 周期任务（5 字段 cron 表达式）与一次性任务（指定绝对时刻）两类，状态机 active / paused / completed / missed。到点先申请执行准入，被拒绝（关机 / 重入）时定义原样保留、下次到点重试；一次性任务触发后转 completed，错过时刻转 missed、不补跑，定义均保留供查看。默认单次超时 600s，重叠触发自动跳过，运行历史环形保留（每任务 20 条），结果在任务卡历史记录中查看，不自动发系统通知或邮件。无人值守执行中，需审批的工具自动拒绝（可在设置页改为「无需审批」放行）。
- **MCP 插件** — 支持 stdio / sse / http 服务器新增与编辑；启用即连接、启动自动重连，单次调用 120s 超时；服务器与工具均可逐个开关，连接错误就地展示。
- **Skill 系统** — SKILL.md 严格规范（agentskills.io spec），支持 references/、assets/、scripts/ 资源目录与 zip 导入。
- **跨会话记忆** — 纯 Go SQLite（modernc.org/sqlite）+ 自建倒排索引 BM25 检索；`memory_write` 是唯一写入口，由模型决定何时写入，没有后台自动提取流水线。每回合用当前用户输入检索并自动注入最多 5 条相关记忆（低于相关性下限的不注入，长正文截断到 2KB），索引里的标题没被注入或被截断时，模型用 `memory_read` 按标题读取全文；记忆库不可用时优雅降级（写入报错、检索为空），不影响对话主流程。
- **上下文自动压缩** — 逼近窗口上限时按四层流水线压缩历史，工具结果优先、对话摘要兜底。
- **权限控制** — 所有工具调用统一审批：按工具配置「每次审批 / 本会话审批一次 / 无需审批」，越过工作区单独审批；`sudo`、`rm -rf /` 等硬拒绝不受配置影响。
- **敏感词检测** — 内置约 1.6 万条分类敏感词（go-swd，AC 自动机），可开关：开启后用户输入命中即拦截（不发给模型、不落盘），拦截原因直接展示；支持自定义词库热加载。
- **会话持久化** — 对话历史（含失败/取消回合、工具步骤、计划快照）整体落盘，重启自动恢复最近对话，支持多会话管理。
- **随时中断** — 回合进行中可随时 Stop，工具调用安全收尾，不留悬挂状态。
- **运行中引导（Steering）** — 回合运行中仍可继续输入：补充消息插入当前回合（按钮显示「插入」），在工具结果落史之后、下一次模型请求之前或模型准备收尾时作为新的用户消息生效，不另起新回合；历史消息保持合法的角色交替，引导内容随回合摘要持久化，重启后仍可在对话中查看。
- **桌面集成** — 单实例锁防止重复启动，二次启动唤起已有主窗口（隐藏到托盘时同样生效）；系统托盘常驻（打开主窗口、快速提问、设置、开机自启、退出）；全局快捷键 `CmdOrCtrl+Shift+Space`（不可用时回退 `CmdOrCtrl+Alt+Space`）唤起快速提问面板，空闲时新开回合并切到对话页，运行中则插入当前回合。关闭主窗口隐藏到托盘/后台，退出走托盘菜单。系统通知覆盖后台回合完成/失败、权限确认与模型选择题（点击通知打开对应页面）；通知能力不可用时静默降级。定时任务结果只在定时任务页查看。

## 快速开始

要求：[Go 1.27+](https://go.dev/dl/)

```powershell
git clone <repo-url>
cd desktop-agent
go run .
```

首次启动不预置任何模型，自动打开设置页；补齐模型连接信息（OpenAI API 兼容格式的 API 地址与 Key）保存后即可对话。

## 构建

```powershell
go build -buildvcs=false -ldflags "-s -w -X desktop-agent/backend.Version=1.0.0" -o desktop-agent.exe .
go test ./...
go test -race ./...
```

版本号构建时注入（`backend.Version`），未注入时显示 `dev`。

### 多平台交叉编译

UI 为纯 Go 原生栈，无 WebView、无 cgo，可直接交叉编译全平台产物：

```powershell
$version = "1.0.0"
$ldflags = "-s -w -X desktop-agent/backend.Version=$version"

# Windows
go build -buildvcs=false -trimpath -ldflags $ldflags -o "dist/desktop-agent-windows-amd64.exe" .

# Linux
$env:GOOS="linux"; $env:GOARCH="amd64"; go build -buildvcs=false -trimpath -ldflags $ldflags -o "dist/desktop-agent-linux-amd64" .; $env:GOOS=$null; $env:GOARCH=$null

# macOS
$env:GOOS="darwin"; $env:GOARCH="arm64"; go build -buildvcs=false -trimpath -ldflags $ldflags -o "dist/desktop-agent-darwin-arm64" .; $env:GOARCH="amd64"; go build -buildvcs=false -trimpath -ldflags $ldflags -o "dist/desktop-agent-darwin-amd64" .; $env:GOOS=$null; $env:GOARCH=$null
```

说明：
- `-s -w` 去符号表可减小约 30% 体积；`-trimpath` 使产物路径无关、可复现。
- macOS 产物为裸二进制，双击运行需先 `chmod +x` 并通过 Gatekeeper（`xattr -d com.apple.quarantine <binary>`）。
- 数据目录默认 `~/.desktop-agent`（Windows 下为 `%USERPROFILE%\.desktop-agent`）。若从 home 目录（或其祖先目录）启动，该目录会落在工作区内、可被文件工具默认读取，程序会自动改用系统临时目录下的 `desktop-agent/` 并在启动日志告警。

## 配置

全部通过设置页配置，保存即写盘 `~/.desktop-agent/config.json` 并热切换生效（不支持环境变量配置模型）。

**模型列表** — `models[].baseUrl` 可选（不填默认 OpenAI 官方地址），`apiKey` 每模型必填；`active` 必须是列表中的名称：

```json
{
  "model": {
    "active": "gpt-4o",
    "models": [
      { "name": "gpt-4o", "baseUrl": "https://api.openai.com/v1", "apiKey": "sk-..." }
    ]
  }
}
```

**SMTP 邮件发送** — 为 `send_email` 工具提供发信账号：主 Agent、定时任务与子代理均可按任务要求显式发送邮件（收件人由调用参数指定，不会自动发送通知）。端口 465 走隐式 TLS，其余走 STARTTLS；QQ/163 等邮箱通常使用授权码而非登录密码。设置页可发测试邮件验证连通性。

**联网搜索** — `web_search` 三种后端（config.json 的 `webSearch` 段）：`duckduckgo`（默认，零配置）、`brave`、`tavily`；Brave / Tavily 需在设置页填入 API Key，默认返回 5 条结果。设置保存后下一次搜索立即生效，无需重启。

```json
{
  "webSearch": {
    "provider": "duckduckgo",
    "braveApiKey": "",
    "tavilyApiKey": "",
    "maxResults": 5
  }
}
```

`provider` 非法值回退 `duckduckgo`；`maxResults` 收敛到 1–10（缺省或 ≤0 为 5）。Key 首尾空白自动去除。

**时区与自定义指令** — 时区保存在 config.json 的 `timezone` 字段（空字符串或字段缺省 = 跟随系统本地时区，其余须为 IANA 时区名，非法值回退为跟随系统）；`get_current_time` 每次执行时实时读取，保存后下一次查询生效。全局指令位于 `~/.desktop-agent/instructions.md`（0600 原子写），项目指令位于当前工作区根目录 `AGENTS.md`（只读、拒绝符号链接逃逸），单级上限 8KB。

**敏感词检测** — 设置页开关（`config.json` 的 `sensitiveWord.enabled`），即时生效；内置词库在首次启用并检测时懒加载，关闭状态不构建自动机：
- 用户输入命中 → 直接拦截返回：不发给模型、不写入历史与落盘，拦截原因（含命中词列表）直接展示给用户；
- 内置词库来自 [go-swd](https://github.com/kirklin/go-swd)（约 1.6 万条，含色情低俗/涉政/暴恐/违禁/广告法等分类）；
- 自定义词库：`~/.desktop-agent/sensitive-words.txt`，一行一词（`#` 开头为注释），修改保存后自动热加载；热加载构造完整新词库后一次性原子替换，检测不会读到半更新状态。

## 架构

依赖方向单向无环，领域包各司其职、互不借道；可变状态全部封装在结构体内，包级只有常量与纯函数：

```
frontend                    原生 UI，经 Backend 端口（接口）驱动后端
   │
组装根 backend/             system.go · engine.go · facade.go · cron_adapters.go
   │                        依赖注入的粘合层：把实现装配进各领域包的端口
   │
领域包                      ┌ agent   Agent 核心循环、系统提示词、子代理
   │                        ├ cron    调度域 + 执行域（端口：JobExecutor / EventSink）
   │                        ├ tools   全部内置工具（Tool 接口 + ToolRegistry）
   │                        ├ mcp     MCP 客户端（官方 SDK）
   │                        ├ memory  跨会话记忆
   │                        ├ skill   SKILL.md 加载
   │                        ├ session 会话持久化
   │                        ├ compact 上下文压缩纯函数
   │                        ├ recovery 错误恢复
   │                        ├ hooks   Hook 系统
   │                        ├ config  配置域（类型归这里，如 SMTPConfig；mailer → config）
   │                        ├ instructions 两级自定义指令（全局文件读写 + 项目 AGENTS.md 安全读取与缓存）
   │                        └ mailer  SMTP 发信（标准库 net/smtp）
   │
基础层                      fileutil（0700/0600 原子写）· textutil（文本工具，零业务依赖）
                            safeenv（子进程环境过滤）· workspace（工作区路径校验）
```

关键设计：

- **端口与适配器** — cron 执行域通过 `JobExecutor` / `EventSink` 两个端口接口反转依赖，agent 细节全部留在组装根的适配器里；cron 包零 agent 依赖，可独立测试。
- **类型归域** — SMTP 配置类型 `config.SMTPConfig` 定义在配置域，发信器 mailer 只消费配置；技能/记忆共享的文本工具在 textutil，不跨领域借道。
- **触发先准入，拒绝不记账** — 到点回调先向执行器申请准入，只有被接纳才更新 LastRun/RunCount、注销一次性调度并落盘；关机或重入导致拒绝时任务保持原样，下次到点重试，不会静默丢失。
- **一次性任务不删定义** — 一次性任务触发后仅从调度注销，定义保留供查看，列表中标注 `[已触发，仅保留记录]`。

| 目录 | 职责 |
|------|------|
| `main.go` | 入口：信号处理 + `backend.Setup()` + `frontend.Run` |
| `backend/` | 组装根：system.go（Setup）、engine.go（TurnEngine）、facade.go / workspace_switch.go（System 门面）、cron_adapters.go（cron 端口适配器） |
| `backend/agent/` | Agent 核心循环、系统提示词、子代理 |
| `backend/cron/` | 定时任务领域：调度器（定义持久化 + gocron 活跃调度）+ 执行器 Runner（到点准入回执 / 重叠 / 超时 / 运行历史） |
| `backend/tools/` | 全部内置工具（一个工具一个文件）：Tool 接口 + ToolRegistry + 21 个内置工具；web_fetch / web_search 共用 web_http.go 的统一 HTTP 外发边界 |
| `backend/config/` | 配置域：模型/MCP/SMTP/时区/开关等类型与加载 |
| `backend/instructions/` | 两级自定义指令：全局 `instructions.md` 原子读写 + 项目 `AGENTS.md` 安全路径解析与 mtime/size 缓存 |
| `backend/mcp/` | MCP 插件系统（官方 SDK） |
| `backend/memory/` | 跨会话记忆：纯 Go SQLite 存储 + 自建倒排索引 BM25 检索 |
| `backend/skill/` | SKILL.md 加载、frontmatter 解析与校验 |
| `backend/session/` | 会话持久化：Store + 回合摘要类型 |
| `backend/compact/` | 上下文压缩纯函数库 |
| `backend/recovery/` | 错误恢复：重试与 PromptTooLong 长文降级状态机 |
| `backend/safego/` | 后台 goroutine 统一启动器：panic 捕获 + 任务名/调用栈日志，避免单任务崩溃拖垮进程 |
| `backend/hooks/` | Hook 系统（权限、日志、敏感词拦截与打码） |
| `backend/sensitiveword/` | 敏感词检测服务（go-swd 封装：开关 + 自定义词库原子热加载 + Check） |
| `backend/mailer/` | SMTP 发信（465 隐式 TLS / 其余 STARTTLS） |
| `backend/fileutil/` | 应用数据统一写入：0700 目录 / 0600 文件 / 原子替换 |
| `backend/safeenv/` | 子进程环境变量过滤：凭据类键名与带凭据的代理配置不继承 |
| `backend/workspace/` | 工作区路径校验：词法 + 物理双重检查、链接逃逸拦截；可切换工作区根（当前/最近目录、运行期切换锁与持久化） |
| `backend/textutil/` | 共享文本工具（slug/截断/脱敏），零业务依赖 |
| `frontend/` | 原生 UI：对话流、定时任务、工具/技能/记忆、设置、会话管理 |

## 数据与安全

数据目录 `~/.desktop-agent` 布局：

| 路径 | 内容 |
|------|------|
| `config.json` | 配置：模型列表 / MCP 服务器 / SMTP / 联网搜索（`webSearch`）/ 敏感词开关（`sensitiveWord`）/ 时区 / 工具与技能开关 / 审批策略（0600，含明文 Key） |
| `instructions.md` | 全局自定义指令（设置页编辑，上限 8KB；0600 原子写） |
| `workspace.json` | 当前工作区目录与最近使用目录（最近在前、上限 8 项；0600 原子写） |
| `.sessions/` | 主会话整体快照与索引（重启恢复的权威数据源） |
| `.cron-sessions/` | 定时任务会话库（与主会话分库，互不串会话） |
| `.memory/` | 跨会话记忆库 `memory.db`（纯 Go SQLite，WAL 模式） |
| `skills/` | 技能目录（SKILL.md + references/ 等资源） |
| `sensitive-words.txt` | 自定义敏感词词库（一行一词，# 注释，热加载） |
| `.scheduled_tasks.json` | 定时任务定义（含一次性任务已触发的保留记录） |
| `cron-runs/` | 定时任务运行历史（每任务环形 20 条，损坏行写入时自动剔除） |
| `.transcripts/` | 上下文压缩前的对话 transcript 快照 |
| `.tool-results/` | 大工具结果落盘（对话历史留占位符引用 + 预览） |
| `logs/` | 运行日志 `agent.log`（10MB 滚动，保留 7 份 / 7 天，gzip 压缩） |

- 配置文件含明文 API Key 与 SMTP 密码，按 `0600` 落盘、目录 `0700`；全部应用数据（会话快照、cron 定义与运行记录、记忆、日志）走 `backend/fileutil` 原子替换（临时文件 + `fsync` + `rename`），崩溃不留半份数据，崩溃/退出残留的临时文件在启动时自动清扫。用户工作区源码文件不走此链路，仍按常规权限写入。运行历史读入旧记录时逐行校验 JSON，存量半行不计入 20 条环形名额，下次写入时随整体重写清除。
- 文件工具经 `safePath` 双重校验：词法越界检查 + 对已存在最长祖先 `EvalSymlinks`，确认真实路径仍在工作区内，阻止链接逃逸；`read_file` 只 Open 一次，Stat 与读取走同一 fd（路径在两次调用间被替换也读回原文件），读取上限 +1 字节兜底防止内容暴涨撑爆内存；glob 与技能资源读取额外做逐段链接检查（不依赖 `EvalSymlinks`，junction 同样拦截），技能资源另设 50MB 大小上限。
- 子进程环境（bash、MCP stdio）经 `safeenv` 过滤：凭据类变量（secret/token/password/api_key 等）与带凭据的代理配置不继承到子进程，用户显式为 MCP 服务器配置的环境变量除外。
- 工作区切换不走 `os.Chdir`：共享工作区容器为并发回合与定时任务提供一致的目录快照，运行期间持有共享锁、切换取独占锁，因此回合或 cron 执行中不能切换；目标目录经 `filepath.Abs` + `filepath.EvalSymlinks` 规范化并要求真实存在且为目录，同时拒绝位于数据目录内或包含数据目录的路径（含符号链接/junction 重叠），防止文件工具读到 `~/.desktop-agent/config.json` 中的 API Key、会话与记忆。持久化失败时内存状态保持不变。
- 来自 LLM 输出的文件名（记忆、工具结果落盘）一律白名单规整（仅字母/数字/下划线/连字符），杜绝 `..\..\evil` 任意路径写。
- 工具参数与日志做敏感信息脱敏（API Key、Bearer、token 等形态遮蔽）。
- 全部后台 goroutine（回合、cron、MCP 连接与重连、UI 异步回调、关闭收尾）经 `backend/safego` 启动：单个任务的 panic 被记录为含任务名与调用栈的 error 日志后结束该任务，不会拖垮整个进程；任务内部的清理 defer 照常执行。
- `System.Shutdown()` 由窗口关闭或 SIGINT/SIGTERM 触发：停回合与调度器、关闭 MCP 子进程、释放日志句柄。

## License

[MIT](LICENSE)
