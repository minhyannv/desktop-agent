# 架构与目录职责

> 返回 [README](../README.md) · 相关：[安全模型](security.md) · [English](en/architecture.md)

依赖方向单向无环，领域包各司其职、互不借道；可变状态全部封装在结构体内，包级只有常量与纯函数：

```
frontend                    原生 UI，经 Backend 端口（接口）驱动后端
   │
组装根 backend/             system.go · engine.go · facade.go · workspace_switch.go
   │                        export_logs.go · cron_adapters.go · view.go / view_convert.go
   │
领域包                      ┌ agent   Agent 核心循环、系统提示词、子代理、会话恢复
   │                        ├ cron    调度域 + 执行域（端口：JobExecutor / EventSink）
   │                        ├ tools   全部内置工具（Tool 接口 + ToolRegistry）
   │                        ├ mcp     MCP 客户端（官方 SDK）
   │                        ├ plugin  技能插件包与市场分发（仅技能，无启停与配置）
   │                        ├ memory  跨会话记忆（单文件 MEMORY.md）
   │                        ├ skill   SKILL.md 加载、校验、内置技能与 zip 导入
   │                        ├ artifact 版本化产物存储（按会话隔离）
   │                        ├ soul    人格设定（SOUL.md，4KB 上限）
   │                        ├ session 会话持久化
   │                        ├ plan    待办计划存储
   │                        ├ compact 上下文压缩纯函数
   │                        ├ recovery 错误恢复（重试、max_tokens、PromptTooLong）
   │                        ├ hooks   Hook 系统（内置安全/观察 hook + 用户脚本 hook）
   │                        ├ config  配置域（模型/MCP/SMTP/权限/时区/开关）
   │                        ├ sensitiveword 敏感词服务
   │                        ├ logger  日志滚动与全局脱敏
   │                        └ mailer  SMTP 发信（标准库 net/smtp）
   │
基础层                      fileutil（0700/0600 原子写）· textutil（文本工具，零业务依赖）
                             safeenv（子进程环境过滤）· safego（后台 goroutine 兜底）
                             netguard（受约束公网 HTTP 客户端）· workspace（工作区路径校验与切换锁）
```

关键设计：

- **端口与适配器** — 前端只依赖 `Backend` 接口；cron 执行域通过 `JobExecutor` / `EventSink` 两个端口反转依赖，agent 细节留在组装根的适配器里，cron 包零 agent 依赖，可独立测试。
- **类型归域** — 视图类型与领域类型形状一致时直接复用别名；SMTP 配置类型 `config.SMTPConfig` 定义在配置域，发信器 mailer 只消费配置；共享文本工具在 textutil，不跨领域借道。
- **触发先准入，拒绝不记账** — 到点回调先向执行器申请准入，只有被接纳才更新 LastRun/RunCount、注销一次性调度并落盘；关机或重入导致拒绝时任务保持原样，下次到点重试，不会静默丢失。
- **一次性任务不删定义** — 一次性任务触发后仅从调度注销，定义保留供查看，列表中标注已完成/已错过。
- **单 Agent 实例隔离与多会话并行** — 每个会话拥有独立 Agent 运行实例，按所属工作区绑定目录与工具表；回合开头绑定模型/客户端快照，配置保存后新回合生效，辅助 LLM 调用即时取最新快照。回合执行权（`tryBeginTurn`）按会话隔离，运行时初始化单飞且不持全局锁，支持同一工作区多会话与多工作区并行。
- **状态同步以服务端单调版本为准** — 后端 `StateVersion` 在写操作门面提交与事件发射时单调递增（纯读接口不涨版本），`AgentEvent.Version` 携带事件版本；前端快照抓取前后比对 `StateVersion`（seqlock 一致快照）并按各领域乐观水印 `version >= minVersion` 采信，替代本地请求序号猜测；cron 先释放运行态再发结束事件，保证结束事件版本之后的快照不再含已结束任务运行态。
- **Anthropic / Responses 强类型协议构造** — `model_raw.go` 用强类型结构体构造 Anthropic / Responses 请求消息与工具块；发送前校验历史工具调用 `arguments`（空参数按 `{}`，非法 JSON 或非 JSON 对象直接报错，不再伪造 `_raw`）；未适配的未知消息分片类型转为明确说明文本块而非静默丢弃；私有 thinking 回放字段不会泄漏进请求。

#### 目录职责

| 目录 | 职责 |
|------|------|
| `main.go` | 入口：单实例锁 + 信号处理 + `backend.Setup()` + `frontend.Run` |
| `mygo.json` | MyGo 应用元数据：应用名、标识、版本号与输出目录 |
| `backend/` | 组装根：Setup、TurnEngine、System 门面、多工作区与 worktree 隔离、日志与会话导出、cron 端口适配、视图类型 |
| `backend/agent/` | Agent 核心循环、系统提示词、工具分发、子代理、会话与压缩恢复、事件 |
| `backend/cron/` | 定时任务领域：调度器（定义持久化 + 活跃调度）+ 执行器（到点准入 / 重叠 / 超时 / 运行历史） |
| `backend/tools/` | 全部内置工具（一个工具一个文件）：Tool 接口 + ToolRegistry + 27 个内置工具；`web_http.go` 统一受约束 HTTP 客户端 |
| `backend/config/` | 配置域：模型 / MCP / SMTP / 权限 / 联网搜索 / 时区 / 脚本 hooks / 开关与加载保护 |
| `backend/mcp/` | MCP 插件系统（stdio / sse / http，官方 SDK，工具池与重连） |
| `backend/plugin/` | 技能插件领域：manifest/技能校验、`installed.json` 注册表、市场缓存分发与安装/更新/卸载 |
| `backend/netguard/` | 受约束公网 HTTP 客户端：拨号层 IP 校验（拒绝回环/私网/云元数据/保留网段）、80/443 端口限制、逐跳重定向校验（web_fetch / web_search / 插件市场共用） |
| `backend/memory/` | 跨会话记忆：单文件 `MEMORY.md` 整份纯文本存储（与 `soul.Store` 对称：每回合注入系统提示、原样存储（不自动脱敏）、空内容删文件、8KB 上限截断 / 总开关） |
| `backend/artifact/` | 版本化产物存储：按会话目录隔离、同名文件自动分版本（首版 0）、元数据与内容分文件原子落盘、文件名白名单校验、10MB 单版本上限 |
| `backend/soul/` | 人格设定：用户级 `SOUL.md` 读写（4KB 上限、符号链接保护、空内容移除） |
| `backend/skill/` | SKILL.md frontmatter 解析校验、资源访问、zip 导入与内置技能落盘挂载 |
| `backend/session/` | 会话持久化：Store + 回合摘要类型（含降级保护） |
| `backend/plan/` | 待办计划存储 |
| `backend/compact/` | 上下文压缩纯函数库（L1–L4、反思压缩与尾部裁剪） |
| `backend/recovery/` | 错误恢复：瞬时重试、PromptTooLong 检测与回合内恢复状态 |
| `backend/hooks/` | Hook 系统：权限审批、bash 硬拒绝与越界静态检查、日志、大输出、敏感词拦截 + 用户脚本 hook 执行 |
| `backend/sensitiveword/` | 敏感词检测服务（go-swd 封装：开关 + 自定义词库原子热加载 + Check） |
| `backend/logger/` | 日志初始化、滚动与全局凭据脱敏 |
| `backend/mailer/` | SMTP 发信（465 隐式 TLS / 其余 STARTTLS） |
| `backend/fileutil/` | 应用数据统一写入：0700 目录 / 0600 文件 / 原子替换 / 残留临时文件清扫 |
| `backend/safeenv/` | 子进程环境变量过滤：凭据类键名与带凭据的代理配置不继承 |
| `backend/safego/` | 后台 goroutine 统一启动器：panic 捕获 + 任务名/调用栈日志，避免单任务崩溃拖垮进程 |
| `backend/workspace/` | 多工作区注册表与路径校验：词法 + 物理双重检查、链接/junction 拦截、数据目录重叠拒绝 |
| `backend/worktree/` | Git worktree 隔离任务：创建/差异/状态预检/自动提交合并/安全移除（仅允许登记表内路径） |
| `backend/textutil/` | 共享文本工具（slug/截断/脱敏/编码处理），零业务依赖 |
| `frontend/` | 原生 UI：多工作区侧栏、对话流、定时任务、工具/MCP、技能、子代理、插件/插件市场、人格、记忆、设置、桌面集成 |
| `docs/` | 专题文档（`hooks.md`：脚本 hook 配置与输入输出协议；`plugins.md`：技能插件/插件市场/具名子代理） |
| `resources/` | 嵌入资源：应用图标 `icon.png` 与内置技能 `skills/`（当前为 anthropics/skills 的 `skill-creator`，Apache-2.0 许可，详见 `LICENSE.txt`） |
| `.agents/skills/` | MyGo 维护与原生模块技能说明（供 AI 编码代理使用） |
