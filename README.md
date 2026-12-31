<div align="center">

<img src="resources/icon.png" width="128" alt="desktop-agent" />

# desktop-agent

**桌面端 AI 编程代理 — 原生 UI，无 WebView**

[![Go](https://img.shields.io/badge/Go-1.27.4+-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![MyGo](https://img.shields.io/badge/MyGo-v0.9.0-blueviolet)](https://github.com/egoist/mygo)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-blue)](#构建与分发)

一站式代理工作台：agent loop、工具调用、权限控制、hooks、计划（todo）、子代理、Skill、上下文压缩、跨会话记忆、错误恢复、定时任务、MCP 插件与桌面集成。

</div>

---

## 特性

### 对话与界面

- **原生 UI 流式对话** — 纯 Go 绘制（`mygo` + `onevra`，无 WebView、无 cgo）。模型输出逐块实时渲染，工具调用之间的多段文本全部保留；流式失败自动重试且不留半截文本，端点不支持流式时自动降级为普通请求。
- **会话与导航** — 侧栏「协作」分组包含对话与定时任务，「能力」分组包含工具、技能、子代理、插件、人格、记忆与指令，设置固定为底部独立入口。支持新建会话、历史对话抽屉（按标题搜索、重命名、切换与删除会话）、导出当前会话为 Markdown 以及复制单条助手回复；对话页展示工具步骤、子代理进度、思考过程、运行中引导、todo 计划，支持随时 Stop。对话历史（含失败/取消回合、工具步骤、系统提示行、计划快照、思考与引导）整体落盘，重启自动恢复最近会话。
- **可切换工作目录** — 侧栏显示当前工作区，可打开弹窗选择文件夹或点最近目录一键切换。切换仅改变文件工具根目录、bash 当前目录、系统提示工作目录与越界审批边界；会话、历史、记忆、人格、技能与定时任务始终全局共享。目标必须是已存在目录，且不能位于数据目录内或包含数据目录（含符号链接/junction 解析）；回合或定时任务运行中拒绝切换。当前目录与最近目录（合计上限 8 项）持久化到 `workspace.json`，重启自动恢复有效目录。
- **桌面集成** — 单实例锁防止重复启动，二次启动唤起已有主窗口（隐藏到托盘时同样生效）；系统托盘常驻（打开主窗口、快速提问、设置、开机自启、退出）；全局快捷键 `CmdOrCtrl+Shift+Space`（不可用时回退 `CmdOrCtrl+Alt+Space`）唤起快速提问面板（Esc/失焦隐藏），空闲时新开回合并切到对话页，运行中则插入当前回合。应用快捷键：`Ctrl/Cmd+N` 新建会话、`Ctrl/Cmd+,` 打开设置。关闭主窗口默认隐藏到托盘/后台，退出走托盘菜单或系统退出。系统通知覆盖后台回合完成/失败、权限确认与模型提问（点击通知打开对应页面）；通知能力不可用时静默降级。

### 代理能力

- **完整工具集** — 27 个内置工具，按文件执行、网络、定时任务、技能与记忆、协作与上下文分组；同一轮多个工具调用并发执行（`compact`、`ask_user` 除外），结果按原顺序回填。MCP 工具动态注册并带 `mcp__{server}__{tool}` 前缀。
- **产物版本管理** — 内置 `save_artifact` / `load_artifact` / `list_artifacts` / `list_artifact_versions` / `delete_artifact` 五个工具：模型可把报告、文档或代码等文本内容（`content`）或工作区里的任意文件（`path`，支持二进制）按文件名保存到当前会话，同名文件重复保存自动递增版本号（首版 0，历史版本保留不覆盖），并可读取最新版或指定版本、列出全部产物与版本、删除产物全部版本（不可恢复）。产物文件只存放在配置目录（`config.json` 所在目录 `~/.desktop-agent`）下的 `artifacts/<会话ID>/<文件名>/`（`<版本>.data` + `<版本>.meta.json`），不写入工作区；元数据记录展示名、MIME 类型与创建时间，缺省按扩展名或内容推断 MIME；单版本上限 10MB，文件名白名单校验（拒绝路径分隔符、`..`、隐藏名与跨平台保留名）防路径穿越；主代理、定时任务与子代理共用当前会话作用域，随会话删除一并清理。只读查询类默认免审批，`save_artifact` 默认按会话审批一次，`delete_artifact` 每次确认。
- **图片与多模态** — 输入框左下角提供图片入口（最多 8 张，单张 ≤10MB，同轮原始总大小 ≤20MB），仅允许选择图片用于多模态，图片转为 data URL 发给支持视觉的模型；支持仅带图片不填文字直接发送；当前模型未启用视觉输入时会安全降级并提示。
- **会话全文搜索与附件恢复** — 历史抽屉支持搜索会话标题与全部回合内容（含工具输出），展示命中片段并跳转；重试失败回合按结构化 `attachments` 路径在原图片仍存在时自动携带附件（跨重启可用），用户正文中即使出现 `[附件: ...]` 字样也不会被截断。
- **自定义斜杠指令** — 用户可在「指令」页新建/编辑/删除自定义斜杠指令（frontmatter + `$ARGUMENTS` / `$1..$N` 占位符），与插件指令一起出现在输入提示中。
- **用量统计** — 记录每次成功 LLM 调用的输入/输出/缓存 token，展示本会话、今日、累计、按模型（今日/本会话/累计）与最近 30 天历史趋势；支持用量 JSON 导出。
- **系统钥匙串与更新检查** — 模型 API Key 由配置域统一写入系统钥匙串（macOS `security` / Linux `secret-tool`，不可用时回退 0600 私有文件 `secrets.json`），`config.json` 只保存 `keychain: true` 引用标记不落模型 Key 明文（跨存储写入失败自动回滚密钥与内存配置）；设置页支持配置更新源、检查更新并下载更新包（可选 SHA256 校验）。
- **主题与备份** — 支持跟随系统 / 浅色 / 深色主题（选择后立即预览并自动保存）；支持导出/导入配置与数据备份（自动剔除密钥，包含配置、人格设定、技能、指令、记忆与定时任务；记忆导入为整份覆盖（备份含记忆时覆盖本机 `MEMORY.md`，备份不含时保留本机记忆）；备份含人格时覆盖本机 `SOUL.md`；导入不静默启用插件，备份建议启用且本机已安装的插件经确认弹窗同意后逐个走完整启用流程，非致命导入失败会在回执中逐项列出；回合或定时任务运行中拒绝导入，写入前先全量预校验 JSON 与 cron 定义）。
- **模型按 Provider 归类** — 设置页按 Provider 分组管理模型：每个 Provider 填一次地址、密钥与协议（内置 OpenAI、DeepSeek、OpenRouter、Gemini、通义千问、Moonshot、SiliconFlow、Groq、Ollama、Anthropic、Azure OpenAI 与自定义 Provider 模板，模板只预填地址与协议）；每个模型只需自行填写**模型名称**、**模型 ID**，并可声明上下文窗口、是否支持视觉输入与工具调用等能力。模型行用单选标记唯一的**默认模型**，新会话默认使用它；其余已配置模型用于会话级切换与高级路由。
- **模型征询** — 需要用户拍板或补充信息时，主 Agent 可调用 `ask_user` 弹出提问：可提供 0~4 个快捷选项，也可以不提供选项、只给一个自由文本输入框；有选项时用户既能点选也能自己输入。关闭弹窗、按 Stop 或无人值守执行都按「未作答」返回，模型会基于已有信息继续；定时任务与子代理拿不到这个工具。自由答复回传前截断到 2000 字符，避免撑爆上下文。
- **思考过程展示** — 流式与非流式响应都会解析 `reasoning_content` / `reasoning` / `thinking` 等常见思考字段，在回合内以可折叠「思考过程」块实时展示（运行中提示「思考中…」），定稿后随回合摘要持久化，重启与切换会话后可继续查看。
- **上下文压缩与错误恢复** — 逼近上下文上限时按四层流水线压缩历史：大工具结果落盘引用、裁剪中间消息、旧工具结果占位替换、最后经 LLM 摘要兜底并保存压缩前 transcript；遇到 `prompt_too_long` 时先做摘要式应急压缩，再做尾部裁剪。瞬时错误（429/5xx/529/超时）指数退避重试；输出撞 `max_tokens` 时先升级上限（8192 → 65536），仍截断则限次续写，恢复状态按回合复位。
- **跨会话记忆** — 纯文件 Markdown 存储（单文件 `.memory/MEMORY.md`，整份纯文本自由书写，无分节/标题/元数据，与人格 `SOUL.md` 对称，可直接用文本编辑器修改），不依赖 SQLite、BM25、分词或全文索引；`memory_write` 是模型侧写入口（整份覆盖，内容原样落盘、不自动脱敏；由模型决定何时写入，没有后台自动提取流水线；界面在同一页直接编辑整份文本，留空保存清除；设置页「安全与隐私」提供记忆功能总开关，关闭后读写与注入全部停用，已有记忆保留）。每回合对话都把整份记忆作为背景上下文注入系统提示（与人格段对称，明确为程序提供的背景而非用户输入；上限 8KB，超出时读取截断，写入超限拒绝并提示精简），因此正常写入的记忆每轮都会完整带入；`memory_read` 用于核对当前保存的内容（如刚写入后），`memory_write` 写入整份新内容（传空清除）。记忆库不可用时优雅降级（写入报错、读取为空），不影响对话主流程。
- **人格设定（SOUL.md）** — 用户级数据根下的 `SOUL.md` 保存助手的语气、观点、简洁度、幽默与边界等行为风格，保持简短（上限 4KB，0600 原子写，空内容删除文件，拒绝符号链接/目录并在读取超限时按 UTF-8 边界截断）。非空时注入主 Agent、定时任务与子代理的系统提示（紧跟身份段，冲突时服从安全规则与用户显式指令），保存后刷新系统提示上下文并在下一回合生效；侧栏「人格」页可直接编辑保存；随备份导出/导入。
- **Skill 系统** — 严格按 agentskills.io 规范解析 SKILL.md frontmatter（`name` 与目录名一致，未知字段报错），支持技能目录子目录资源访问（如 references/、assets/、scripts/，也兼容 agents/、eval-viewer/ 等第三方技能自带目录；根目录文件与隐藏目录拒绝）与 zip 导入（限制文件数、单文件与解压总量）；技能支持启用开关、新建、编辑、改名、删除与搜索。内置技能经 `go:embed` 打包进二进制（当前内置 `skill-creator`），启动时落盘到数据目录 `builtin-skills/` 并作为只读来源挂载（界面不可编辑/删除，可启用开关）；同名优先级为用户 > 内置 > 插件。不合规的技能目录扫描时跳过，被禁用的技能不进入提示词且无法加载。
- **MCP 插件** — 支持 stdio / sse / http 服务器新增与编辑；启用即连接、启动自动重连，连接超时 30s、单次工具调用超时 120s；服务器与服务器内单个工具均可开关，连接错误就地展示；外部工具返回的文本、描述与 schema 有大小上限，标准错误输出保留尾部用于排障。

### 插件与子代理

- **插件系统** — 支持本地目录安装与 zip 导入插件包（支持 Claude Code `.claude-plugin` 布局与 Codex / Agent Plugins 根 `plugin.json` 布局）：单个 MCP 服务器语义非法仅跳过该条并记入插件告警，不拖垮技能/命令等其余组件；安装后默认停用；启用前弹出确认并列出将执行的 hooks 与 MCP 命令。插件可提供技能（`插件名:技能名` 只读接入）、MCP 服务器（`插件名__服务器名` 命名空间）、hooks、斜杠命令、具名子代理与 `userConfig` 表单配置；启用/停用即时热挂载或卸载，移除时同时清理安装副本、数据目录与敏感 `pluginUserConfig`。详见 [docs/plugins.md](docs/plugins.md)。
- **插件市场** — 支持添加官方市场（`anthropics/claude-plugins-official`）或自定义市场：本地目录、GitHub `owner/repo`、Git 地址、`npm:包名` 与 zip URL；支持刷新缓存、安装插件、以及与已安装版本对比后一键更新（原子替换安装副本，保留 `plugins/data/<name>` 与启用状态，失败恢复旧版本）。市场下载与子进程执行受统一外发约束（公网 http/https、拒绝回环/私网/云元数据、逐跳重定向校验、Git 协议白名单与 `safeenv` 环境过滤）。
- **斜杠指令** — 插件 `commands/*.md` 声明指令，输入 `/` 前缀时在输入框上方展示匹配建议，点击填入；提交或运行中作为引导插入前展开 `$ARGUMENTS` / `${ARGUMENTS}` / `$1..$N` 与插件路径/userConfig 变量，对话气泡与引导记录仍展示用户原始输入。
- **具名子代理** — 用户可在「子代理」页新建/编辑/搜索/删除自定义子代理，插件可在 `agents/*.md` 随包提供子代理；`spawn_subagent` 支持 `subagent_type`，系统提示动态列出全部可用名称与描述。支持工具白名单（显式 `tools` 列表，空列表即不允许任何工具）、按已配置模型名解析独立端点/密钥的模型覆盖（默认与自定义子代理未指定模型时均跟随设置中的默认模型，不随会话级模型覆盖变化，也不继承默认子代理模型）、MCP 访问策略；工具白名单默认全选全部可开内置工具（`bash` / `read_file` / `write_file` / `edit_file` / `glob` / `grep` / `get_current_time` / `send_email` / `list_skills` / `load_skill` / `load_skill_resource` / `save_artifact` / `load_artifact` / `list_artifacts` / `list_artifact_versions` / `delete_artifact`），不再提供「允许全部工具」开关，用户只需按需取消勾选；默认子代理未配置、新建自定义子代理以及插件子代理省略 `tools` 时都使用这套默认工具集；MCP 工具由 MCP 服务器权限单独控制，不在工具白名单里勾选 `mcp__服务器__*`。子代理不允许配置插件，也不提供子代理级技能权限：全部已启用技能（用户、内置与已启用插件提供的技能）对所有子代理统一可见，仅受全局技能开关与工具白名单（`list_skills` / `load_skill` / `load_skill_resource`）限制。配置弹窗用卡片式分组（「基本信息 / 执行 / 权限 / 系统提示」），工具白名单与 MCP 服务器都基于当前快照显式勾选，不提供「允许全部」开关（新建自定义子代理的 MCP 服务器默认不勾选），模型、MCP 服务器或工具引用失效时在卡片和候选项中标注「未配置」，取消勾选即可移除；内置默认子代理以固定名称 `default` 排在列表首位（自定义子代理不得占用该名称，`spawn_subagent` 省略 `subagent_type` 或传 `default` 均可调用），卡片只展示名称、内置徽标、模型徽标与描述，点击「编辑配置」打开与自定义子代理一致的配置弹窗，可修改描述、轮次上限、模型、工具白名单、MCP 服务器与系统提示（模型留空跟随默认模型；系统提示默认填入内置通用提示，可直接编辑，清空保存恢复内置提示，运行时会再补充工作目录、人格设定与工具/技能说明；名称固定 `default` 不可改名、不提供删除入口）；自定义子代理的模型可留空跟随默认模型或明确选择已配置模型，系统提示必须明确填写（用户自定义同名优先，插件限定名 `plugin:agent` 始终可用，插件短名仅跨插件唯一时接受）；插件 `subagentAccess` 只开放本插件自身 MCP 组件。

### 网络、时间与通知

- **联网抓页** — `web_fetch` 把公开网页转成可读文本，零配置、不需要搜索服务或 API Key。仅允许 http/https 的 80/443；DNS 解析后拒绝回环、私网与云元数据地址，重定向最多 5 跳且每跳重新校验，响应上限 512KB、正文上限约 2 万字符。
- **联网搜索** — `web_search` 支持 Brave / Tavily / DuckDuckGo 三种后端：默认 DuckDuckGo，零配置直接可用；Brave / Tavily 在设置页填入 API Key 启用。默认返回 5 条，可传 `max_results`（上限 10），设置保存后下一次搜索立即生效。
- **当前时间** — `get_current_time` 无参数，返回本地时间、ISO 8601、星期、时区名、UTC 与 Unix 时间戳；主 Agent、定时任务与子代理均可使用。时区在设置页「工具与服务」分组选择（默认跟随系统，保存后下一次查询立即生效）。日期不写入系统提示，避免破坏跨回合前缀缓存；模型遇到日期、时间、星期或相对时间请求时先调用该工具。
- **SMTP 邮件** — 设置页「工具与服务」分组配置发信账号并测试连通性；`send_email` 由主 Agent、定时任务与子代理按调用参数显式发信（不会自动发送通知或定时任务结果）。

### 调度、安全与配置

- **定时任务** — 周期任务（5 字段 cron 表达式，按本地时区）与一次性任务（指定绝对时刻）两类，可指定执行模型（留空跟随当前模型），状态机 active / paused / completed / missed。到点先申请执行准入，被拒绝（关机 / 重入）时定义原样保留、下次到点重试；一次性任务触发后转 completed，错过时刻转 missed、不补跑，定义均保留供查看。默认单次超时 600s，重叠触发自动跳过，运行历史环形保留（每任务 20 条），结果在任务卡历史记录中查看，不自动发系统通知或邮件；需要邮件时由任务内容让 Agent 调用 `send_email`。无人值守执行中，需审批的工具自动拒绝（可在设置页改为「无需审批」放行）。面板支持新建、编辑、搜索、停用/启用、立即运行、停止与删除。
- **权限控制** — 所有工具调用统一审批：硬拒绝（`sudo`、`shutdown`、`reboot`、`dd`、`fdisk`、根/家目录 `rm -rf` 等，不可配置）+ 工具审批（默认模式与按工具覆盖，支持「每次审批 / 本会话审批 / 无需审批」）+ 越过工作区独立审批。同一调用的多道待确认闸门合并一次弹窗；定时任务及其派生的子代理无人值守，需审批即安全拒绝（主对话派生的子代理仍走主界面确认）。
- **Hook 系统** — 内置安全/观察 hook（权限硬拒绝与审批、敏感词拦截、调用日志、大输出告警）固定注册且不可绕过；可在设置页「工具与服务 → 脚本 Hooks」或 `config.json` 的 `hooks` 列表追加用户脚本 hook，覆盖 `UserPromptSubmit` / `PreToolUse` / `PostToolUse` / `Stop` / `SessionStart` / `SessionEnd` / `PreCompact` / `SubagentStop`，经 stdin JSON 接收载荷，支持 matcher、超时控制、shell 模式、附加上下文注入、工具输出替换与拦截/观察语义。
- **敏感词检测** — 内置约 1.6 万条分类敏感词（go-swd，AC 自动机），可开关：开启后用户输入命中即拦截（不发给模型、不落盘），拦截原因直接展示；支持自定义词库热加载。
- **多模型与生成参数** — 设置页按 Provider 分组维护模型：同一 Provider 下的模型共享地址、密钥、API 协议（OpenAI Chat Completions / Responses API / Azure OpenAI / Anthropic 原生 Messages）、自定义请求头、额外请求体、超时与代理；模型自身只有用户自行填写的模型名称与 API 模型 ID，以及并发上限、流式开关与可选生成参数（温度 0–2、Top P 0–1、最大 tokens、频率/存在惩罚 -2~2、随机种子、停止词、响应格式、工具选择、推理预算与思考强度）；支持模型连通性测试、拉取 `/models` 列表与上下文窗口/视觉/工具能力声明。支持会话级模型覆盖、默认子代理模型（在「子代理」页默认子代理的「编辑配置」弹窗中配置）、辅助/压缩模型、失败回退链与模型冷却健康状态；「高级路由（可选）」默认收起，展开后辅助模型用下拉选择、回退链用有序列表增删与排序（全部从已填写名称的模型中选择，不再手填名称）；输入框旁点选即切换当前会话的模型并落盘（仅覆盖本会话，与默认模型不同时显示「本会话：xxx」；模型选择器中默认模型带「默认」标记），主 Agent、子代理、压缩与定时任务模型热生效。
- **配置保护与日志** — 配置读取/解析失败时保护原文件不被覆盖（解析失败先备份为 `config.json.corrupt`，当前进程禁止保存并提示修复后重启）；日志全局脱敏、按 10MB 滚动保留最多 7 份/7 天并压缩，可在设置页导出为 zip（经保存对话框自选路径，0600）。

---

## 快速开始

### 环境要求

- [Go 1.27.4+](https://go.dev/dl/)
- [MyGo](https://github.com/egoist/mygo) CLI v0.9.0（与 `go.mod` 中的 `github.com/egoist/mygo v0.9.0` 保持一致）
- 本项目使用原生 UI，**不需要 Node/Bun，不需要 WebView，也不需要 cgo/C 编译器**

安装 MyGo CLI（二选一）：

```sh
# 安装到 GOPATH/bin，之后可直接使用 mygo 命令
go install github.com/egoist/mygo/cmd/mygo@v0.9.0

# 不安装：每次经 go run 调用固定版本
go run github.com/egoist/mygo/cmd/mygo@v0.9.0 <command>
```

### 启动开发模式

```sh
git clone <repo-url>
cd desktop-agent
mygo dev
```

`mygo dev` 会编译并启动开发版应用（窗口标题带 `Dev` 后缀，包标识为 `com.example.desktopagent.dev`，数据与正式版隔离）；修改 Go 代码、配置、图标或资源后自动重新编译并重启应用。首次启动不预置任何 Provider 或模型，会自动打开设置页；在模型面板选择服务商并点「+ 添加 Provider」，填写模型名称、模型 ID、API 地址与 Key 后保存即可对话。首次启动也不会预置 MCP 服务器，用户可在「工具 → MCP 服务器」中添加。

---

## 构建与分发

项目通过 MyGo CLI 编译打包，应用元数据来自根目录的 `mygo.json`：

```json
{
  "name": "desktop-agent",
  "identifier": "com.example.desktopagent",
  "version": "0.1.0",
  "out": "build"
}
```

### 构建正式版

```sh
mygo build
```

产物按平台输出到 `build/<os>-<arch>/`（对应 `mygo.json` 的 `out`）：

| 平台 | 产物 |
|------|------|
| Windows | `desktop-agent.exe`、同目录 `icon.png` 等资源，以及安装包 `desktop-agent-setup-0.1.0-amd64.exe`（由 NSIS 制作，未安装时自动下载；`-skip-installer` 跳过） |
| macOS | `desktop-agent.app` 与磁盘镜像 `desktop-agent-0.1.0-arm64.dmg`（`darwin/universal` 为 `desktop-agent-0.1.0.dmg`）；默认 ad hoc 签名，仅供本机运行，正式分发需按[签名与公证](#签名与公证)换成 Developer ID 签名并公证；DMG 与签名公证只能在 macOS 上完成，其他平台自动跳过 |
| Linux | 可执行文件 `desktop-agent`、`.desktop` 启动器、图标与 MIME 定义、`desktop-agent-0.1.0-linux-amd64.tar.gz`（含 `install.sh`），以及 `.deb`、`.rpm` 与 Arch `PKGBUILD` |

MyGo 默认关闭 cgo（`CGO_ENABLED=0`），项目本身无 cgo 依赖，因此可在任意平台直接交叉编译所有目标：

```sh
# 一次构建多平台（darwin/universal 合并 arm64 与 amd64）
mygo build -platform darwin/universal,windows/amd64,linux/amd64,linux/arm64
```

常用参数：

- `-platform <GOOS/GOARCH,...>`：目标平台列表，默认当前平台；
- `-o <dir>`：输出目录，默认 `mygo.json` 的 `out`（`build`）；
- `-debug`：保留开发特性（如原生 UI 检查器）；
- `-skip-installer` / `-skip-dmg` / `-skip-notarize`：跳过对应打包步骤；
- `-upload`：配合 `updates` 配置发布安装包与更新包。

### 版本号

- 应用打包元数据（窗口/安装包/系统标识）使用 `mygo.json` 的 `version`。
- 设置页「系统与维护」展示的版本来自 `backend.Version`（默认 `dev`），发布构建时通过 MyGo 的 `MYGO_LDFLAGS` 注入，与 `mygo.json` 保持一致：

```sh
MYGO_LDFLAGS="-X desktop-agent/backend.Version=0.1.0" mygo build
```

> PowerShell 下：`$env:MYGO_LDFLAGS="-X desktop-agent/backend.Version=0.1.0"; mygo build`

开发调试也可直接用 `go run .` 启动，但产物打包、图标/元数据嵌入与安装包均以 `mygo build` 为准。

### 签名与公证

默认构建只做 **ad hoc 签名**（macOS 的 `-`、Windows 不签名）：产物能在本机运行，但别人下载后会被 macOS Gatekeeper 拦下、在 Windows 上触发 SmartScreen 警告。正式分发需要按平台签名；macOS 还要把 DMG 提交给 Apple 公证（notarization）。本节全部通过命令行完成，**不改动 `mygo.json`**，因此密钥、账号等信息不会进仓库。

#### macOS：Developer ID 签名 + 公证

一次性准备：

1. 加入 Apple Developer Program（$99/年），申请 **Developer ID Application** 证书并安装到构建 Mac 的钥匙串。证书（含公钥）和私钥是一对，签名时二者缺一不可：
   - **生成私钥**：打开「钥匙串访问」→ 证书助理 → 从证书颁发机构请求证书 → 填邮箱和名称 → 选「存储到磁盘」。这一步在 Mac 上生成私钥（自动留在登录钥匙串）并产出 `.certSigningRequest`（CSR）文件。
   - **申请并下载证书**：在开发者后台上传该 CSR，签发后下载 `.cer`。
   - **导入钥匙串**：双击 `.cer` 即导入登录钥匙串，并与上一步的私钥自动配对。命令行等价写法：`security import DeveloperIDApplication.cer -k ~/Library/Keychains/login.keychain-db -T /usr/bin/codesign`。
   - **验证配对**：`security find-identity -v -p codesigning`，能看到 `Developer ID Application: ...` 即成功（第 4 步会用它的完整名称）。

   > 私钥是在生成 CSR 时创建的，Apple 不会给你；只需把签发的证书导回来配对，不存在"单独上传公钥"这一步。
2. 在 appleid.apple.com 生成 **App 专用密码**。
3. 把公证服务的**账号凭证**存进钥匙串，起一个 profile 名（下文用 `AC_PROFILE`）。注意这里存的是 Apple ID + 密码，不是第 1 步的签名证书，两者用途不同：
   ```sh
   xcrun notarytool store-credentials "AC_PROFILE" \
     --apple-id <AppleID> --team-id <TEAMID> --password <App专用密码>
   ```
   三个值的含义：
   - `<AppleID>`：登录 Apple 开发者账号的邮箱；
   - `<TEAMID>`：**团队 ID**，10 位字母数字，在 [developer.apple.com](https://developer.apple.com) → 账户 → Membership 页面查看，也就是下面签名身份括号里那串；公证服务靠它确定提交到哪个团队，须与签名证书一致；
   - `<App专用密码>`：在 [appleid.apple.com](https://appleid.apple.com) 生成的专用密码，不是 Apple ID 的登录密码。
4. 查出签名身份的准确名称，形如 `Developer ID Application: Your Name (ABCDE12345)`——括号里的 10 位就是 Team ID：
   ```sh
   security find-identity -v -p codesigning
   ```

用真实身份签名并构建（**必须在 Mac 上**，`-sign` 覆盖默认的 ad hoc 签名；mygo 会签 app（带 hardened runtime 与安全时间戳）和 DMG（带安全时间戳），公证要求的两项都已具备）：

```sh
MYGO_LDFLAGS="-X desktop-agent/backend.Version=0.1.0" \
  mygo build -platform darwin/universal \
  -sign "Developer ID Application: Your Name (ABCDE12345)"
```

把示例里的名字和括号里的 Team ID 换成你自己的——就是第 4 步 `security find-identity` 查到的那串完整名称，需与钥匙串中的证书完全一致。

提交公证并盖章（mygo 未配 `macos.notarize` 时手动执行这两步）：

```sh
DMG=build/darwin-universal/desktop-agent-0.1.0.dmg
APP=build/darwin-universal/desktop-agent.app

xcrun notarytool submit "$DMG" --keychain-profile "AC_PROFILE" --wait
xcrun stapler staple "$DMG"
xcrun stapler staple "$APP"     # 票据也盖到 app，供更新器安装裸 app 时用
```

验证（Gatekeeper 显示 `source=Notarized Developer ID` 即成功）：

```sh
spctl -a -vvv -t install "$APP"
xcrun stapler validate "$DMG"
codesign --verify --deep --strict --verbose=2 "$APP"
```

> 公证要求 hardened runtime 和安全时间戳，mygo 用真实身份签名时会自动带上，无需手写 `codesign`。若这段 Go 代码调用了 JIT 等受限能力，才需要额外的 entitlements（通过 `macos.entitlements` 配置）；本项目是纯 Go、无 cgo，一般无需。上传被拒时，`notarytool submit` 会打印一个 submission ID，用它查具体原因：`xcrun notarytool log <submission-id> --keychain-profile "AC_PROFILE"`。

#### Windows：代码签名

准备一张代码签名证书（`.pfx`，OV 或 EV），在装有 Windows SDK 的机器上用 `signtool` 给 exe 和安装包签名，消除 SmartScreen 警告。先把证书密码设进环境变量（只在当前会话生效，不写进命令历史）：

```powershell
$env:MYGO_WINDOWS_CERTIFICATE_PASSWORD = "<证书密码>"
```

然后签名：

```powershell
$pfx  = "C:\path\to\code-sign.pfx"
$cert = $env:MYGO_WINDOWS_CERTIFICATE_PASSWORD
$ts   = "http://timestamp.digicert.com"

signtool sign /f $pfx /p $cert /fd sha256 /tr $ts /td sha256 `
  build\windows-amd64\desktop-agent.exe
signtool sign /f $pfx /p $cert /fd sha256 /tr $ts /td sha256 `
  build\windows-amd64\desktop-agent-setup-0.1.0-amd64.exe
```

- `/tr` + `/td` 是 RFC 3161 安全时间戳，务必保留：证书过期后已签名的文件仍然有效。
- 卸载程序也需签名时要 NSIS 3.08+；未签名安装器会触发 SmartScreen，EV 证书可立即建立声誉、OV 证书需逐步累积下载量。
- 非 Windows 机器上可用 `osslsigncode` 达到同样效果。
- 验证：`signtool verify /pa /v build\windows-amd64\desktop-agent.exe`。

> 若希望 mygo 在 `mygo build` 时自动完成签名/公证，可改用 `mygo.json` 的 `macos.signingIdentity` + `macos.notarize.keychainProfile`、`windows.certificate`（密码走 `MYGO_WINDOWS_CERTIFICATE_PASSWORD`）或 `windows.signCommand`。这些是发布者私有信息，建议只放在构建机或 CI 的私有配置里，不要提交进仓库。

#### Linux

无需签名或公证，`mygo build` 产出的 tar.gz / deb / rpm / PKGBUILD 可直接分发。

### 测试与检查

```sh
go test ./...
CGO_ENABLED=0 go test ./...
go vet ./...
mygo vet .
```

- `mygo vet` 检查原生 UI 的构建期生命周期、goroutine 捕获等问题；
- 不运行 `go test -race`（本环境已禁用；需要竞态验证时改用普通测试或人工审查）。

---

## 配置

全部通过设置页配置，保存即写盘 `~/.desktop-agent/config.json` 并热切换生效（不支持环境变量配置模型）。设置页分为五组：

- **模型**：按 Provider 分组的模型列表（Provider 连接参数 + 模型名称/模型 ID/采样参数/思考强度），用单选标记唯一的**默认模型**（新会话使用，其余模型用于会话级切换与高级路由）；「高级路由（可选）」默认收起，展开后用下拉/有序列表选择辅助模型与回退链（均按模型行选择，改名不失配）；默认子代理模型在「子代理」页默认子代理的「编辑配置」弹窗中配置。
- **工具与服务**：脚本 hooks（增删改事件脚本配置，保存后下一次事件触发生效）、联网搜索后端与 Key、SMTP 邮件发送配置及测试发信、`get_current_time` 使用的时区（跟随系统或常用 IANA 时区）。
- **安全与隐私**：权限审批（默认/按工具/越界）、敏感词检测开关与跨会话记忆总开关。
- **界面与偏好**：外观主题、界面语言（简体中文 / English，选择后立即切换并自动保存，无需重启）、快捷键说明。
- **系统与维护**：环境信息与日志导出、用量统计、更新源与检查更新、配置与数据备份。

回合进行中保存的配置从下一回合生效；若配置进入 `loadDegraded` 保护（含凭据段或整文件损坏），界面顶部会提示且后端拒绝保存，避免默认值覆盖原文件中的密钥。

### 模型列表

`model` 段示例：

```json
{
  "model": {
    "active": "gpt-4o",
    "models": [
      {
        "provider": "openai",
        "name": "gpt-4o",
        "modelId": "gpt-4o",
        "baseUrl": "https://api.openai.com/v1",
        "apiKey": "sk-...",
        "temperature": 0.7,
        "topP": 0.95,
        "maxTokens": 4096,
        "frequencyPenalty": 0,
        "presencePenalty": 0,
        "seed": 42,
        "reasoningEffort": "medium"
      }
    ]
  }
}
```

- `provider` 是界面归类用的 Provider 标识（`openai`/`deepseek`/`custom`/`custom-2` 等）；设置页同一 Provider 下的模型共享一份地址/密钥/协议，保存时写入每个模型条目的 `baseUrl`/`apiKey` 等字段（配置文件仍按扁平模型列表落盘）。`name` 唯一且不能为空（模型名称，由用户填写；用于输入区下拉、路由与 `active` 引用）；`modelId` 是发给 API 的模型 ID，留空回退 `name`；`apiKey` 每模型必填；`active` 是默认模型名，必须在列表中，否则取第一项。
- 可选生成参数留空时不发送，使用端点默认值；`maxTokens` 留空时使用内置 8192，撞顶后升级到 65536。

### 权限审批

`permissions` 段：

```json
{
  "permissions": {
    "default": "ask",
    "outsideWorkspace": "ask",
    "tools": {
      "write_file": "session",
      "edit_file": "session",
      "web_fetch": "session",
      "read_file": "allow"
    }
  }
}
```

取值：`ask`（每次审批，弹窗可选「允许一次」或「本会话允许」临时在会话内记住）、`session`（本会话内同一审批对象确认一次）、`allow`（无需审批）。内置默认：`read_file`、`glob`、`grep`、`list_skills`、`load_skill`、`load_skill_resource`、`memory_read`、`list_schedule_tasks`、`todo_write`、`compact`、`ask_user` 为 `allow`；`write_file`、`edit_file`、`web_fetch`、`web_search` 为 `session`；其余工具跟随默认 `ask`，越界访问固定默认 `ask`。非法取值加载时回退为 `ask`。工具覆盖传空值（界面选「跟随默认」）会删除该覆盖；MCP 工具以 `mcp__服务器__工具` 完整名配置。

### 用户脚本 hooks

`hooks` 段为有序列表（可选，缺省不启用）。完整配置字段、输入输出协议与 8 类事件示例见 [docs/hooks.md](docs/hooks.md)。

```json
{
  "hooks": [
    {
      "event": "PreToolUse",
      "command": "/path/to/hook",
      "args": ["--mode", "guard"],
      "matcher": "bash|write_file",
      "shell": false,
      "onFailure": "block",
      "timeoutSeconds": 10
    }
  ]
}
```

- `event` 支持 `UserPromptSubmit` / `PreToolUse` / `PostToolUse` / `Stop` / `SessionStart` / `SessionEnd` / `PreCompact` / `SubagentStop`（大小写、连字符、下划线不敏感）。`matcher` 可选匹配表达式按事件匹配目标字段：工具事件匹配工具名，`SessionStart` 匹配 `source`，`SessionEnd` 匹配 `reason`，`PreCompact` 匹配 `trigger`，`SubagentStop` 匹配 `agent_type`；空或 `*` 匹配全部，`UserPromptSubmit` / `Stop` 忽略 matcher。不含正则元字符的简单工具名列表（按 `,` 或 `|` 分隔，如 `"Edit, Write"`、`"Bash | Read"`、`"bash|write_file"`）先把 Claude 工具名别名映射为原生工具名再做**精确匹配**；含正则元字符的表达式按 Go RE2 正则匹配（编译结果有容量上限缓存）。`timeoutSeconds` 缺省或 `=0` 默认 10 秒，负数拒绝，上限 300 秒（超过收敛到 300）。
- `command` 默认直接经 exec 启动（`args` 逐项传入、不经过 shell）；`shell: true` 时经系统 shell 执行 `command` 并将 `args` 加引号追加，支持管道、重定向等 shell 语法。
- `onFailure` 为脚本失败（启动失败、普通非零退出、超时、取消）策略：默认 `block`（fail-closed）；`allow` 时放行并记告警。退出码 `2` 始终拦截。
- 脚本从 stdin 读取 JSON 载荷，同时提供主流产品字段别名：`event` / `hook_event_name`、`cwd`、`session_id`；输入事件带 `prompt`；工具事件带 `tool` / `tool_name`、`toolCallId` / `tool_use_id`、`input` / `tool_input`；`PostToolUse` 额外带 `output` / `tool_response`（超过 1MB 截断并置 `outputTruncated: true`）；`Stop` 带 `last_assistant_message` 与 `stop_hook_active`；`SessionStart` 带 `source`（startup/resume/clear/compact）与 `model`；`SessionEnd` 带 `reason`（clear/prompt_input_exit/other 等）；`PreCompact` 带 `trigger`（manual/auto）与 `custom_instructions`；`SubagentStop` 带 `agent_id`、`agent_type`、`last_assistant_message` 与 `stop_hook_active`。环境变量提供 `DESKTOP_AGENT_HOOK_EVENT`，宿主敏感环境变量经 `safeenv` 过滤不继承。
- 返回语义：退出码 0 且 stdout 为空放行；stdout 为 JSON 决策时支持 `decision: "block"` + `reason`、`hookSpecificOutput.permissionDecision: "deny"` + `permissionDecisionReason`、`continue: false`（拦截），`permissionDecision: "allow"` 或 `decision: "approve"` 放行；`PreToolUse` 支持 `hookSpecificOutput.updatedInput` 改写工具参数（Agent 重新序列化后执行；改写结果会先重跑内置权限/硬拒绝检查，未通过则拒绝本次调用）；阻塞类事件中 stdout 为非 JSON 普通文本时仍以其为拦截原因；退出码 2 拦截（优先 JSON 原因或 stderr）。
- 附加上下文与工具结果改写：`UserPromptSubmit`、`PreToolUse`、`PostToolUse`、`Stop`、`SessionStart`、`SubagentStop` 可返回 `additionalContext` / `additional_context`（下划线别名）或其 `hookSpecificOutput.` 嵌套形式；上下文以 `<system-reminder>` 注入模型请求或工具结果，不作为普通 UI 聊天消息落盘，嵌套标签会转义，全部上下文合计超过 10000 字符时截断并标注。`PostToolUse` 支持 `hookSpecificOutput.updatedToolOutput` / `updatedMCPToolOutput`（或顶层 `updatedToolOutput` / `updatedOutput` / `updatedMCPToolOutput`）替换工具输出，`decision: "block"` + `reason` 作为反馈附加在结果旁（不丢弃工具输出）；多个匹配脚本并发执行，替换输出按配置顺序以后者为准，失败转成反馈告警而不改变原结果。
- 生命周期：`SessionStart` 在启动/恢复/新建/切换/压缩后触发，普通文本 stdout 或 `additionalContext` 作为会话上下文注入后续模型请求（不可阻塞）；`SessionEnd` 在切换/关闭应用时触发，仅作观察副作用；`PreCompact` 在手动或自动压缩前触发，`decision: "block"` / 退出码 2 阻止本次压缩并反馈原因，普通文本 stdout 或 `additionalContext` 作为追加给摘要模型的指示；`SubagentStop` 在子代理结束（正常/异常/取消/撞顶）时触发，返回非空反馈时子代理继续执行，最多 3 次（`stop_hook_active` 会置为 true）。`Stop` 返回非空原因时模型带着该反馈继续本轮（最多 3 次，防止死循环）。内置权限、敏感词等安全 hook 始终先于脚本执行，脚本不能绕过。
- 非法条目（含负数 `timeoutSeconds`、非法 matcher 正则）加载时跳过并告警；可在设置页「工具与服务 → 脚本 Hooks」新增/编辑/删除（即时保存），或手工编辑 `config.json` 后重启生效；经 `SetScriptHooks` 保存后下一次事件触发即生效。

### SMTP 邮件发送

为 `send_email` 工具提供发信账号，由主 Agent、定时任务与子代理按调用参数显式发信（不会自动发送通知或定时任务结果）：

```json
{
  "smtp": {
    "enabled": true,
    "host": "smtp.qq.com",
    "port": 465,
    "user": "me@example.com",
    "password": "授权码",
    "from": "me@example.com"
  }
}
```

端口 465 走隐式 TLS，其余走 STARTTLS（端口留空/非法回退 465）；`from` 留空回退到 `user`；QQ/163 等邮箱通常使用授权码而非登录密码。设置页可用当前草稿发送测试邮件验证连通性。

### 联网搜索

`webSearch` 段：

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

`provider` 可选 `duckduckgo`（默认，零配置）、`brave`、`tavily`，非法值回退 `duckduckgo`；`maxResults` 收敛到 1–10（缺省或 ≤0 为 5）。Key 首尾空白自动去除，保存后下一次搜索立即生效。

### 时区

`timezone` 字段（空字符串或字段缺省 = 跟随系统本地时区，其余须为 IANA 时区名，非法值加载时回退为跟随系统）；`get_current_time` 每次执行时实时读取，保存后下一次查询生效。

### 敏感词检测

`sensitiveWord.enabled` 开关，即时生效；内置词库在首次启用并检测时懒加载，关闭状态不构建自动机：

- 用户输入命中 → 直接拦截返回：不发给模型、不写入历史与落盘，拦截原因（含命中词列表）直接展示给用户；
- 内置词库来自 [go-swd](https://github.com/kirklin/go-swd)（约 1.6 万条，含色情低俗/涉政/暴恐/违禁/广告法等分类）；
- 自定义词库：`~/.desktop-agent/sensitive-words.txt`，一行一词（`#` 开头为注释），修改保存后自动热加载；热加载构造完整新词库后一次性原子替换，检测不会读到半更新状态。

### MCP 服务器

`mcpServers` 按名称索引，支持 stdio / sse / http：

```json
{
  "mcpServers": {
    "filesystem": {
      "transport": "stdio",
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/path"],
      "env": ["KEY=VALUE"],
      "enabled": true,
      "disabledTools": ["dangerous_tool"]
    }
  }
}
```

`sse` / `http` 使用 `url` 与可选 `headers`。禁用服务器后不连接、不参与工具池；单个工具可通过 `disabledTools` 禁用。

### 工具与技能开关

`disabledTools` 与 `disabledSkills` 为被禁用名称列表，其余默认启用。

### 插件与自定义子代理

插件包 manifest、市场清单、`userConfig`、`subagentAccess`、斜杠命令占位符与完整配置字段见 [docs/plugins.md](docs/plugins.md)。

`config.json` 新增字段：

- `enabledPlugins`：已启用插件名列表（插件默认停用，需用户确认后启用）。
- `marketplaces`：已添加插件市场记录（`name` + 原始来源）。
- `pluginUserConfig`：插件 `userConfig` 值（敏感值随 config.json 0600 落盘；移除插件时自动清理）。
- `subagents`：用户自定义具名子代理数组（`name` / `description` / `model` / `tools` / `prompt` / `maxTurns` / `mcpServers`）。

---

## 内置工具

| 分组 | 工具 | 说明 |
|------|------|------|
| 文件与执行 | `bash` | 在工作区执行 shell 命令，单次超时 120s，超大输出只保留尾部 |
| | `read_file` / `write_file` / `edit_file` / `glob` | 工作区文件读写与精确替换、glob 匹配（最多 2000 条，拒绝链接逃逸） |
| | `grep` | 纯 Go 正则搜索文件内容（返回 `路径:行号:内容`，支持 `path`/`include`/忽略大小写/`max_results`，跳过二进制、符号链接与 VCS 目录；默认免审批，越界 `path` 走越界审批闸） |
| 技能与记忆 | `list_skills` / `load_skill` / `load_skill_resource` | 枚举、加载 SKILL.md 与技能资源文件（单资源上限 50MB） |
| | `memory_write` / `memory_read` | 整份覆盖写入记忆与读取全文（写入仅主 Agent；读写可在设置页按工具配置审批） |
| 协作与上下文 | `todo_write` | 维护当前回合计划（整表替换），计划面板同步展示 |
| | `spawn_subagent` | 启动子代理处理子任务，返回最终摘要；子代理默认最多 30 轮（具名子代理可配置 1-100 轮）且不可递归 |
| | `compact` | 主动压缩历史摘要以释放上下文 |
| | `ask_user` / `get_current_time` | 向用户提问（0~4 个快捷选项 + 自由输入）/ 查询当前日期时间 |
| 网络 | `web_fetch` / `web_search` / `send_email` | 抓取公开网页 / 联网搜索 / 经已配置 SMTP 发信 |
| 定时任务 | `create_schedule_task` / `list_schedule_tasks` / `delete_schedule_task` | 创建、列出、删除周期或一次性定时任务 |

工具可用范围：主 Agent 拥有全部 22 个工具，其中 `memory_write`、`ask_user` 仅主 Agent 可用（`memory_read` 只读工具同时供主 Agent 与定时任务使用）；定时任务 Agent 使用共享工具表 + 只读记忆工具（`memory_read`，不含 `memory_write`、`ask_user`）；子代理始终不递归、不访问记忆/定时任务，默认全选全部可开内置工具（`bash` / `read_file` / `write_file` / `edit_file` / `glob` / `grep` / `get_current_time` / `send_email` / `list_skills` / `load_skill` / `load_skill_resource` / `save_artifact` / `load_artifact` / `list_artifacts` / `list_artifact_versions` / `delete_artifact`），可按工具白名单逐项取消；技能目录统一为全部已启用技能，技能工具受工具白名单限制，MCP 工具由 MCP 服务器权限（用户配置或插件 `subagentAccess`）单独控制。设置页关闭某个工具后，它会从提示词和工具池中移除（设置页工具列表覆盖全部内置工具，含主 Agent 专属工具）。

---

## 架构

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
   │                        ├ plugin  插件包解析、启停、市场分发、斜杠命令与插件 hooks
   │                        ├ memory  跨会话记忆（单文件 MEMORY.md）
   │                        ├ skill   SKILL.md 加载、校验与 zip 导入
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
- **单 Agent 实例隔离与热切换** — 每个 Agent 独立组装系统提示与工具表；回合开头绑定模型/客户端/工作区快照，配置保存后新回合生效，辅助 LLM 调用即时取最新快照。回合执行权（`tryBeginTurn`）与会话切换占位（`tryBeginSessionSwitch`）互斥且无跨 IO/脚本持锁。
- **状态同步以服务端单调版本为准** — 后端 `StateVersion` 在写操作门面提交与事件发射时单调递增（纯读接口不涨版本），`AgentEvent.Version` 携带事件版本；前端快照抓取前后比对 `StateVersion`（seqlock 一致快照）并按各领域乐观水印 `version >= minVersion` 采信，替代本地请求序号猜测；cron 先释放运行态再发结束事件，保证结束事件版本之后的快照不再含已结束任务运行态。
- **Anthropic / Responses 强类型协议构造** — `model_raw.go` 用强类型结构体构造 Anthropic / Responses 请求消息与工具块；发送前校验历史工具调用 `arguments`（空参数按 `{}`，非法 JSON 或非 JSON 对象直接报错，不再伪造 `_raw`）；未适配的未知消息分片类型转为明确说明文本块而非静默丢弃；私有 thinking 回放字段不会泄漏进请求。

### 目录职责

| 目录 | 职责 |
|------|------|
| `main.go` | 入口：单实例锁 + 信号处理 + `backend.Setup()` + `frontend.Run` |
| `mygo.json` | MyGo 应用元数据：应用名、标识、版本号与输出目录 |
| `backend/` | 组装根：Setup、TurnEngine、System 门面、工作区切换、日志与会话导出、cron 端口适配、视图类型 |
| `backend/agent/` | Agent 核心循环、系统提示词、工具分发、子代理、会话与压缩恢复、事件 |
| `backend/cron/` | 定时任务领域：调度器（定义持久化 + 活跃调度）+ 执行器（到点准入 / 重叠 / 超时 / 运行历史） |
| `backend/tools/` | 全部内置工具（一个工具一个文件）：Tool 接口 + ToolRegistry + 27 个内置工具；`web_http.go` 统一受约束 HTTP 客户端 |
| `backend/config/` | 配置域：模型 / MCP / SMTP / 权限 / 联网搜索 / 时区 / 脚本 hooks / 开关与加载保护 |
| `backend/mcp/` | MCP 插件系统（stdio / sse / http，官方 SDK，工具池与重连） |
| `backend/plugin/` | 插件包领域：manifest/扩展解析校验、本地/zip 启停与更新、市场缓存分发、斜杠命令展开、插件 userConfig 与 hooks 解析 |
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
| `backend/workspace/` | 工作区路径校验：词法 + 物理双重检查、链接/junction 拦截、可切换工作区根与运行期切换锁 |
| `backend/textutil/` | 共享文本工具（slug/截断/脱敏/编码处理），零业务依赖 |
| `frontend/` | 原生 UI：侧栏导航、对话流、会话抽屉、定时任务、工具/MCP、技能、子代理、插件/插件市场、人格、记忆、设置、工作区切换、桌面集成 |
| `docs/` | 专题文档（`hooks.md`：脚本 hook 配置与输入输出协议；`plugins.md`：插件包/市场/斜杠命令/具名子代理与配置） |
| `resources/` | 嵌入资源：应用图标 `icon.png` 与内置技能 `skills/`（当前为 anthropics/skills 的 `skill-creator`，Apache-2.0 许可，详见 `LICENSE.txt`） |
| `.agents/skills/` | MyGo 维护与原生模块技能说明（供 AI 编码代理使用） |

---

## 数据与安全

数据目录 `~/.desktop-agent`（或隔离后的临时回退目录）布局：

| 路径 | 内容 |
|------|------|
| `config.json` | 配置：模型列表（模型 Key 以钥匙串引用标记为主）/ MCP 服务器 / 工具与技能开关 / 审批策略 / SMTP / 联网搜索 / 敏感词 / 时区 / 脚本 hooks / 已启用插件 / 插件市场 / 插件 userConfig / 自定义子代理（0600，仍含 SMTP 密码等私有字段） |
| `workspace.json` | 当前工作区目录与最近使用目录（最近在前、上限 8 项；0600 原子写） |
| `.sessions/` | 主会话增量日志 `session.jsonl` 与索引（每行一条消息/回合记录；turn 摘要含纯用户输入 `prompt`、附件原始路径 `attachments` 与显式消息下标 `msgIndex`，被压缩移出的回合记 `-1`，重启恢复的权威数据源） |
| `.cron-sessions/` | 定时任务会话库（与主会话分库，互不串会话） |
| `.memory/MEMORY.md` | 跨会话记忆文件：整份纯文本自由书写，无分节/标题/元数据，0600 原子写，可直接编辑；保存空内容（或删除最后一条旧数据）后文件移除 |
| `artifacts/` | 会话产物目录：`<会话ID>/<文件名>/<版本>.data` 与 `<版本>.meta.json`（0600，按会话删除时清理；整个数据目录启动时统一清扫 `.tmp-*` 残留） |
| `SOUL.md` | 人格设定文件（语气、观点、简洁度、幽默与边界；上限 4KB），0600 原子写，可直接编辑；保存为空时移除文件 |
| `skills/` | 用户技能目录（SKILL.md + 资源子目录） |
| `builtin-skills/` | 嵌入的内置技能落盘目录（只读来源，启动时按嵌入内容重建，不随备份导出） |
| `plugins/installed/` | 已安装插件副本（`<name>/`，只读缓存；安装/更新失败清理 `.tmp-*`，崩溃残留 `.bak-update-*` 自动恢复或清理） |
| `plugins/marketplaces/` | 插件市场缓存（`<market>/`，含市场清单与插件来源目录） |
| `plugins/data/` | 插件持久数据（`<name>/`；停用/更新保留，移除插件时删除） |
| `commands/` | 用户自定义斜杠命令（`<name>.md`，frontmatter + 提示词正文） |
| `usage.json` | token 用量统计（今日、累计、按模型与会话） |
| `secrets.json` | 系统钥匙串不可用时的密钥回退存储（0600，不含明文于 config.json） |
| `sensitive-words.txt` | 自定义敏感词词库（一行一词，# 注释，热加载） |
| `.scheduled_tasks.json` | 定时任务定义（含一次性任务已触发的保留记录） |
| `cron-runs/` | 定时任务运行历史（每任务环形 20 条，损坏行写入时自动剔除） |
| `.transcripts/` | 上下文压缩前的对话 transcript 快照 |
| `.tool-results/` | 大工具结果落盘（对话历史留占位符引用 + 预览） |
| `logs/` | 运行日志 `agent.log`（10MB 滚动，最多 7 份 / 7 天，gzip 压缩） |
| `config.json.corrupt` | 配置解析失败时的原文备份（含密钥，按 0600 落盘） |

- 配置文件与数据按 `0600` 落盘、目录 `0700`（模型 Key 由 `Config` 领域统一经注入的 SecretStore 托管，注入后 `config.json` 不落模型 Key 明文；SMTP 密码等仍在 `0600` 配置内明文保存）；全部应用数据（cron 定义与运行记录、记忆、日志、配置）走 `backend/fileutil` 原子替换（临时文件 + `fsync` + `rename`），会话日志按 JSONL 逐条追加并 `fsync`（失败回滚，编辑/压缩改写历史时整文件原子重写），崩溃不留半份数据；崩溃/退出残留的 `.<name>.tmp-*` 文件在启动时自动清扫。用户工作区源码文件不走此链路，仍按常规权限写入。运行历史读入旧记录时逐行校验 JSON，存量半行不计入 20 条环形名额，下次写入时随整体重写清除。
- 配置加载分层容错：文件读取失败、整份非合法 JSON / 非对象、或含凭据的段（`model`/`smtp`/`mcpServers`/`webSearch`/`pluginUserConfig`）JSON 类型损坏时，先备份原文为 `config.json.corrupt` 再以安全默认值运行并置 `loadDegraded` 禁止本进程一切写盘（防覆盖密钥）；非敏感段类型损坏只重置该段为安全默认（`permissions` 回最严格 `ask`），原文仍备份 `config.json.corrupt` 但不阻塞其余设置保存；各设置 setter 为事务式落盘（写盘失败自动回滚内存修改，保证「磁盘未变 = 内存未变」）；加载、保存、备份恢复共用 `NormalizeModelConfig` / `NormalizeMCPServerConfig` 同一套校验归一，非法条目跳过并告警。
- 数据目录隔离：`~/.desktop-agent` 若落在工作区内，启动时迁到系统临时目录；工作区切换也拒绝位于数据目录内或包含数据目录的路径（含符号链接/junction 重叠），防止文件工具读到配置中的 API Key、会话与记忆。
- 文件与搜索工具路径经 `safePath` / `ResolvePath` 双重校验：词法越界检查 + 对已存在最长祖先 `EvalSymlinks` + 逐段 `Readlink`（junction 同样拦截），确认真实路径仍在工作区内，阻止链接逃逸；`read_file` 只 Open 一次，Stat 与读取走同一 fd，读取上限 +1 字节兜底防止内容暴涨撑爆内存；glob 与技能资源读取另有上限。
- 子进程环境（bash、MCP stdio、脚本 hook、市场拉取使用的 git/npm）经 `safeenv` 过滤：凭据类变量（secret/token/password/api_key 等）与带凭据的代理配置不继承到子进程，用户显式为 MCP 服务器配置的环境变量除外。
- 工作区切换不走 `os.Chdir`：共享工作区容器为并发回合与定时任务提供一致的目录快照，运行期间持有共享锁、切换取独占锁，因此回合或 cron 执行中不能切换；目标目录经 `filepath.Abs` + `filepath.EvalSymlinks` 规范化并要求真实存在且为目录，持久化失败时内存状态保持不变。
- 权限模型三层：bash 硬拒绝与 `rm -rf` 根/家目录检查不可配置；工具审批与越界审批按配置逐闸门判定，越界检测覆盖文件工具与 `grep` 的路径参数以及 bash 的 `cp`/`mv`/重定向目标。bash 越界为静态检查而非沙箱，`cd` 后相对写入与解释器内联代码属已知边界。
- 脚本 hook 隔离：内置安全 hook 始终先执行；脚本改写工具参数后强制重跑内置权限/硬拒绝检查；`cmd.exe` 调用禁用 AutoRun 与延迟展开并对参数做双层转义，`%`/换行等无法安全承载的输入在配置校验期即拒绝；插件 hooks 与配置页 hooks 共用同一校验/规范化入口（含 Windows shell 参数检查）。输出与捕获有界，超时/取消默认 fail-closed。
- 网络外发统一受约束：`web_fetch` / `web_search` 与插件市场下载共用 `backend/netguard` 客户端，仅允许公网 http/https 与 80/443，禁止代理与连接复用，拨号层按解析 IP 拒绝回环、私网、链路本地（含云元数据）与保留网段，重定向逐跳校验；插件市场 Git 来源只接受 http/https（拒绝 ssh/git/scp、`file://`/`ext::`、内嵌凭据），clone 前解析主机并拒绝非公网地址，Git 子进程经本地受约束代理拨号（复用 netguard 固定公网 IP 并关闭 HTTP 重定向）；MCP 外部返回内容有文本/描述/schema 与工具数量上限。
- 插件边界：安装/更新校验 manifest 与资源大小（文件数/单文件/总量/文档上限），拒绝链接、越界路径与压缩包 slip；插件启用前确认 hooks 与 MCP 命令；移除插件清理其 `pluginUserConfig`（可能含敏感凭据）与数据目录；更新原子替换并保留插件数据，崩溃残留自动恢复或清理。
- 来自 LLM 输出的文件名（工具结果落盘、transcript 等）一律白名单规整（仅字母/数字/下划线/连字符），杜绝 `..\..\evil` 任意路径写。
- 工具参数与日志做敏感信息脱敏（API Key、Bearer、token 等形态遮蔽），日志 handler 在唯一写入口对 Message 与属性兜底脱敏。
- 全部后台 goroutine（回合、cron、MCP 连接与重连、UI 异步回调、关闭收尾）经 `backend/safego` 启动：单个任务的 panic 被记录为含任务名与调用栈的 error 日志后结束该任务，不会拖垮整个进程；任务内部的清理 defer 照常执行。
- `System.Shutdown()` 由窗口关闭或 SIGINT/SIGTERM 触发：先关门拒绝新任务并取消运行中工作，并行等待主回合、cron 调度器与在飞 cron 任务（各带超时兜底），再关闭 MCP 子进程、记忆库与日志句柄。

---

## License

[MIT](LICENSE)
