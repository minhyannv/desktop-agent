# 数据与安全

> 返回 [README](../README.md) · 相关：[架构与目录职责](architecture.md) · [English](en/security.md)

数据目录固定为 `~/.desktop-agent`（不随启动工作目录漂移；仅在家目录不可用时回退系统临时目录）布局：

| 路径 | 内容 |
|------|------|
| `config.json` | 配置：模型列表（模型 Key 以钥匙串引用标记为主）/ MCP 服务器 / 工具与技能开关 / 审批策略 / SMTP / 联网搜索 / 敏感词 / 时区 / 脚本 hooks / 自定义子代理（0600，仍含 SMTP 密码等私有字段） |
| `workspaces.json` | 多工作区注册表（路径、名称、是否 Git；启动时自动纳入启动目录；0600 原子写）；每个会话的 `workDir`/`workspaceId` 记录在会话索引中 |
| `.sessions/` | 主会话增量日志 `session.jsonl` 与索引（每行一条消息/回合记录；turn 摘要含纯用户输入 `prompt`、附件原始路径 `attachments` 与显式消息下标 `msgIndex`，被压缩移出的回合记 `-1`，重启恢复的权威数据源） |
| `.cron-sessions/` | 定时任务会话库（与主会话分库，互不串会话） |
| `.memory/MEMORY.md` | 跨会话记忆文件：整份纯文本自由书写，无分节/标题/元数据，0600 原子写，可直接编辑；保存空内容（或删除最后一条旧数据）后文件移除 |
| `artifacts/` | 会话产物目录：`<会话ID>/<文件名>/<版本>.data` 与 `<版本>.meta.json`（0600，按会话删除时清理；整个数据目录启动时统一清扫 `.tmp-*` 残留） |
| `SOUL.md` | 人格设定文件（语气、观点、简洁度、幽默与边界；上限 4KB），0600 原子写，可直接编辑；保存为空时移除文件 |
| `skills/` | 用户技能目录（SKILL.md + 资源子目录） |
| `builtin-skills/` | 嵌入的内置技能落盘目录（只读来源，启动时按嵌入内容重建，不随备份导出） |
| `plugins/<name>/` | 已安装插件副本（只读技能包；安装/更新失败清理 `.tmp-*`；崩溃残留 `.tmp-rollback-<name>` 仅在注册表仍登记该插件且正式目录缺失时自动恢复，未登记的备份会被清理） |
| `plugins/marketplaces/` | 远程插件市场缓存（`<market>/`，含市场清单与插件来源目录） |
| `plugins/installed.json` | 插件与市场注册表（单一事实来源：市场来源/缓存位置/更新时间，已安装插件来源/版本/commit/安装时间） |
| `commands/` | 用户自定义斜杠命令（`<name>.md`，frontmatter + 提示词正文） |
| `secrets.json` | 系统钥匙串不可用时的密钥回退存储（0600，不含明文于 config.json） |
| `sensitive-words.txt` | 自定义敏感词词库（一行一词，# 注释，热加载） |
| `.scheduled_tasks.json` | 定时任务定义（含一次性任务已触发的保留记录） |
| `cron-runs/` | 定时任务运行历史（每任务环形 20 条，损坏行写入时自动剔除） |
| `.transcripts/` | 上下文压缩前的对话 transcript 快照 |
| `.tool-results/` | 大工具结果落盘（对话历史留占位符引用 + 预览） |
| `logs/` | 运行日志 `agent.log`（10MB 滚动，最多 7 份 / 7 天，gzip 压缩） |
| `config.json.corrupt` | 配置解析失败时的原文备份（含密钥，按 0600 落盘） |

- 配置文件与数据按 `0600` 落盘、目录 `0700`（模型 Key 由 `Config` 领域统一经注入的 SecretStore 托管，注入后 `config.json` 不落模型 Key 明文；SMTP 密码等仍在 `0600` 配置内明文保存）；全部应用数据中的配置、会话、记忆、定时任务、产物与插件注册表等经 `backend/fileutil` 原子替换（临时文件 + `fsync` + `rename`），备份导出 zip 与更新包下载属于流式大文件，使用同目录 `0600` 临时文件 + `fsync` + 原子 rename（失败清理临时文件，不把整份内容装入内存）；会话日志按 JSONL 逐条追加并 `fsync`（失败回滚，编辑/压缩改写历史时整文件原子重写），崩溃不留半份数据；崩溃/退出残留的 `.<name>.tmp-*` 文件在启动时自动清扫。用户工作区源码文件不走此链路，仍按常规权限写入。运行历史读入旧记录时逐行校验 JSON，存量半行不计入 20 条环形名额，下次写入时随整体重写清除。
- 配置加载分层容错：文件读取失败、整份非合法 JSON / 非对象、或含凭据的段（`model`/`smtp`/`mcpServers`/`webSearch`）JSON 类型损坏时，先备份原文为 `config.json.corrupt` 再以安全默认值运行并置 `loadDegraded` 禁止本进程一切写盘（防覆盖密钥）；非敏感段类型损坏只重置该段为安全默认（`permissions` 回最严格 `ask`），原文仍备份 `config.json.corrupt` 但不阻塞其余设置保存；各设置 setter 为事务式落盘（写盘失败自动回滚内存修改，保证「磁盘未变 = 内存未变」）；加载、保存、备份恢复共用 `NormalizeModelConfig` / `NormalizeMCPServerConfig` 同一套校验归一，非法条目跳过并告警。
- 数据目录隔离：数据根固定为 `~/.desktop-agent`，不随启动目录变化，也不自动迁移既有数据；若启动工作区或显式选择的工作区包含数据根（含符号链接/junction 重叠），工作区改用系统临时目录下的隔离目录，工作区切换也拒绝位于数据目录内或包含数据目录的路径，防止文件工具读到配置中的 API Key、会话与记忆。
- 文件与搜索工具路径经 `safePath` / `ResolvePath` 双重校验：词法越界检查 + 对已存在最长祖先 `EvalSymlinks` + 逐段 `Readlink`（junction 同样拦截），确认真实路径仍在工作区内，阻止链接逃逸；`read_file` 只 Open 一次，Stat 与读取走同一 fd，读取上限 +1 字节兜底防止内容暴涨撑爆内存；glob 与技能资源读取另有上限。
- 子进程环境（bash、MCP stdio、脚本 hook、市场拉取使用的 git）经 `safeenv` 过滤：凭据类变量（secret/token/password/api_key 等）与带凭据的代理配置不继承到子进程，用户显式为 MCP 服务器配置的环境变量除外。
- 多工作区与会话隔离不走 `os.Chdir`：每个会话运行时绑定创建时的 `workDir` 快照，同一工作区多个会话可并行且互不影响；Git 工作区可选为任务创建独立 worktree（分支 `task/<sessionId>`，目录位于独立 worktree 根目录），worktree 路径删除前校验必须属于该仓库 git worktree 登记表；切换/移除工作区要求无运行中任务，移除前拒绝仍绑定定时任务的工作区。工作区路径经 `filepath.Abs` + `filepath.EvalSymlinks` 规范化并要求真实存在且为目录，持久化失败时内存状态保持不变。
- 权限模型三层：bash 硬拒绝与 `rm -rf` 根/家目录检查不可配置；工具审批与越界审批按配置逐闸门判定，越界检测覆盖文件工具与 `grep` 的路径参数以及 bash 的 `cp`/`mv`/重定向目标。bash 越界为静态检查而非沙箱，`cd` 后相对写入与解释器内联代码属已知边界。
- 脚本 hook 隔离：内置安全 hook 始终先执行；脚本改写工具参数后强制重跑内置权限/硬拒绝检查；`cmd.exe` 调用禁用 AutoRun 与延迟展开并对参数做双层转义，`%`/换行等无法安全承载的输入在配置校验期即拒绝；用户脚本 hooks 统一经 `hooks.NormalizeScriptHookConfig` 校验/规范化（含 Windows shell 参数检查）。输出与捕获有界，超时/取消默认 fail-closed。
- 网络外发统一受约束：`web_fetch` / `web_search` 与插件市场 Git 代理共用 `backend/netguard` 客户端，仅允许公网 http/https 与 80/443，禁止代理与连接复用，拨号层按解析 IP 拒绝回环、私网、链路本地（含云元数据）与保留网段，重定向逐跳校验；插件市场 Git 来源只接受 http/https（拒绝 ssh/git/scp、`file://`/`ext::`、内嵌凭据），clone 前解析主机并拒绝非公网地址，Git 子进程经本地受约束代理拨号（复用 netguard 固定公网 IP 并关闭 HTTP 重定向）；MCP 的 HTTP/SSE 连接与 OAuth 元数据/令牌请求使用独立受约束客户端，允许用户显式配置的 loopback/私网地址以兼容本地 MCP，但拨号层按解析 IP 拒绝链路本地（含云元数据）、CGNAT、组播、未指定与保留网段，禁用环境代理，重定向最多 10 跳且仅允许 http/https、禁止 https→http 降级；MCP 外部返回内容有文本/描述/schema 与工具数量上限。
- 插件边界：插件只包含技能，不执行外部命令、不启动 MCP、不读取 hooks/命令/子代理/userConfig 字段；安装/更新/移除校验插件名、来源路径与技能校验，复制时拒绝链接并限制文件数/单文件/总量；安装与更新采用临时目录+回滚替换，卸载先备份再删，崩溃残留启动时按注册表判定：已登记插件的备份仅在正式目录缺失时恢复，未登记插件的备份直接清理；去除本地文件夹/zip 直接安装与 npm 等额外来源。
- 来自 LLM 输出的文件名（工具结果落盘、transcript 等）一律白名单规整（仅字母/数字/下划线/连字符），杜绝 `..\..\evil` 任意路径写。
- 工具参数与日志做敏感信息脱敏（API Key、Bearer、token 等形态遮蔽），日志 handler 在唯一写入口对 Message 与属性兜底脱敏。
- 全部后台 goroutine（回合、cron、MCP 连接与重连、UI 异步回调、关闭收尾）经 `backend/safego` 启动：单个任务的 panic 被记录为含任务名与调用栈的 error 日志后结束该任务，不会拖垮整个进程；任务内部的清理 defer 照常执行。
- `System.Shutdown()` 由窗口关闭或 SIGINT/SIGTERM 触发：先关门拒绝新任务并取消运行中工作，并行等待主回合、cron 调度器与在飞 cron 任务（各带超时兜底），再关闭 MCP 子进程、记忆库与日志句柄。
