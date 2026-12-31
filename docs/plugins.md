# 插件、插件市场与具名子代理

本文档说明插件包格式、插件市场来源、插件斜杠命令、插件配置（userConfig）、插件 hooks、具名子代理与相关安全边界。实现位于 `backend/plugin/`（领域）、`backend/plugin_adapters.go`（运行时适配）与 `frontend/`（界面）。

## 插件包布局

兼容 Agent Plugins 可移植布局与 Claude Code 布局（Codex 使用 `plugin.json`），manifest 按优先级查找：

1. `plugin.json`
2. `.claude-plugin/plugin.json`

`plugin.json` 常用字段：

```json
{
  "name": "my-plugin",
  "version": "1.0.0",
  "description": "示例插件",
  "skills": ["./extra-skills"],
  "commands": ["./extra-commands"],
  "agents": ["./extra-agents"],
  "mcpServers": {
    "fetch": { "type": "http", "url": "https://example.com/mcp", "headers": { "Authorization": "Bearer ${user_config.apiKey}" } }
  },
  "hooks": {
    "PreToolUse": [
      { "matcher": "bash|write_file", "hooks": [{ "type": "command", "command": "${CLAUDE_PLUGIN_ROOT}/hooks/guard.sh" }] }
    ]
  },
  "userConfig": {
    "apiKey": { "type": "string", "title": "API Key", "required": true, "sensitive": true },
    "workdir": { "type": "directory", "title": "工作目录" }
  },
  "subagentAccess": { "mcpServers": ["fetch"] }
}
```

- **name**：kebab-case（小写字母/数字/连字符，长度 1–64，禁止连续连字符）；安装目录名必须与 manifest `name` 一致。MCP 服务器名不能包含连续下划线 `__`（保留作插件命名空间分隔符）。
- **技能**：默认扫描 `skills/`（每个含 `SKILL.md` 的子目录）与根目录 `SKILL.md`，`skills` 字段可追加文件/目录路径。SKILL.md 按 agentskills.io 规则校验，插件内技能重名或与用户/内置技能撞名时报错。
- **MCP 服务器**：默认读取 `.mcp.json` 与 `mcp.json`（后者覆盖同名），`mcpServers` 可为配置文件路径/路径数组或内联映射。传输类型取 `type`（`stdio` / `sse` / `http`，也接受 Agent Plugins 的 `"streamable-http"` 与 Codex 的 `"streamable_http"` 并统一映射为内部 `http`；缺省按 `command`/`url` 推断），`env` 为字符串值的对象映射；stdio 自动补 `CLAUDE_PLUGIN_ROOT` 与 `CLAUDE_PLUGIN_DATA` 环境变量。版本号须为字符串。
  - **单服务器容错 vs 安全边界**：单个 MCP 服务器语义非法（`type` 不支持、`stdio` 缺 `command`、远程缺 `url` 或 URL 非 http(s)/缺主机、`env` 值非字符串、服务器名非法含 `__`、单服务器字段 JSON 类型不符）只**跳过该服务器并写入插件 `Warnings`**（不含敏感展开值），其余合法 MCP 服务器与技能、命令、子代理、hooks 照常加载；而链接/越界路径（`..`/绝对路径/符号链接）、引用文件不存在或超 1MB、MCP JSON 文件语法损坏、`mcpServers` 顶层容器结构非映射/路径等安全或结构错误仍拒绝整包加载。
- **hooks**：磁盘 JSON 文件（默认 `hooks/hooks.json` 与根 `hooks.json`）必须以顶层 `"hooks"` 字段包裹事件映射；内联 manifest `hooks` 同时支持 Claude 无包裹事件映射 `{...}` 与 Codex 带包裹写法 `{"hooks": {...}}`（数组内联项同理）。默认发现 `hooks/hooks.json` 与根 `hooks.json`（按事件与命令参数自动去重），另支持 manifest `hooks` 与 `extensions.com.openai.hooks`（始终额外合并）。布局合并/覆盖规则：`.claude-plugin/plugin.json`（Claude 布局）将默认 hooks 文件与 manifest `hooks` 追加合并；根 `plugin.json`（Codex / Agent Plugins 布局）在 manifest 显式声明**非空 `hooks`** 时以 manifest `hooks` 为准覆盖默认文件（未声明或值为 `null`/`""`/`[]`/`{}` 时仍加载默认文件）。支持 `UserPromptSubmit` / `PreToolUse` / `PostToolUse` / `Stop` / `SessionStart` / `SessionEnd` / `PreCompact` / `SubagentStop`；不支持的 Claude 事件（如 Notification）跳过并计入告警。每条命令可选 `matcher`（规则与配置页 hooks 一致：简单工具名列表经共享别名表映射为原生工具名后精确匹配，复杂表达式按正则匹配）、`timeout`（秒，默认 10，上限 300）、`args`、`shell`（默认 `true`；false 时直接 exec 不经过 shell）、`onFailure`（`block` 默认 / `allow`）。插件 hooks 与配置页脚本 hooks 共用同一套规范化、别名表与平台 shell 参数校验（Windows 下含 `%`/换行的 shell 参数在加载期即拒绝）。
- **斜杠命令**：默认扫描 `commands/*.md`，`commands` 字段追加路径；frontmatter 可选 `name`（缺省取文件名，非法或重复报错）、`description`、`argument-hint`；正文支持 `$ARGUMENTS` / `${ARGUMENTS}` / `$1..$N` 与 `${CLAUDE_PLUGIN_ROOT}` / `${PLUGIN_ROOT}` / `${CLAUDE_PLUGIN_DATA}` / `${PLUGIN_DATA}` / `${user_config.KEY}`。占位符按单次扫描展开，用户参数与配置值不会被二次展开；模板无占位符时参数追加到末尾。
- **具名子代理**：默认扫描 `agents/*.md`，`agents` 字段追加路径；frontmatter 支持 `name`（缺省文件名）、`description`（上限 500 字符）、`tools`（逗号/空白分隔，支持 Claude 工具名别名如 `Read`→`read_file`、`Bash`→`bash`、`Grep`→`grep`（与 hooks `matcher` 共用同一张别名表），支持 `*` 后缀通配）、`model`、`max_turns`（1-100，缺省 30）；正文为系统提示前缀。
- **userConfig 字段类型**：`string` / `number` / `boolean` / `directory` / `file`；支持 `title`、`description`、`default`、`required`、`sensitive`、`multiple`、`options`（`enum` 也接受）。敏感值不向界面回显，留空保存表示保持原值；敏感多选全部取消不提交（保持原值）。展开后的敏感值不会出现在错误信息或插件快照展示的 hooks/MCP 命令中（统一替换为 `[REDACTED]`）。
- **subagentAccess**：`mcpServers` 可为 `true`、`false`、`"*"`、单个名称或名称数组；只能引用本插件的原始 MCP 服务器名称（禁止 `__` 与 `:` 跨插件限定名），未声明或 false 表示不向插件子代理开放。技能不属于子代理权限配置：全部已启用技能对子代理统一可见。

### 变量展开

单次扫描替换 `${CLAUDE_PLUGIN_ROOT}` / `${PLUGIN_ROOT}` / `${CODEX_PLUGIN_ROOT}`（安装根目录）、`${CLAUDE_PLUGIN_DATA}` / `${PLUGIN_DATA}`（`plugins/data/<name>/`）与 `${user_config.KEY}`（已保存值优先，其次字段默认值）；未配置的 `user_config` 占位符保留原样，启用前检查缺失必填项并阻止启用。变量可出现在 MCP 服务器字段、hook 命令/参数与斜杠命令正文中。

### 资源与路径限制

- 安装副本文件数 ≤ 2000、单文件 ≤ 10MB、总量 ≤ 50MB；压缩包按实际解压字节累计上限，不信任头信息。
- 所有文档/声明文件（manifest、hooks JSON、MCP JSON、SKILL.md、`*.md` 命令/子代理）单文件 ≤ 1MB。
- 拒绝符号链接、junction、设备文件与越界路径（`..`/绝对路径/盘符/`ext::`）；zip 与 tar.gz 拒绝链接条目与 zip-slip。
- 插件安装后为本地只读缓存副本（修改源目录不影响已安装内容）；安装目录与数据目录名均做路径校验。

## 安装、启用、更新与移除

- **安装**：插件页「安装目录」或「导入压缩包」；安装后默认停用，不自动执行 hooks 或连接 MCP。
- **启用**：启用前必须满足必填 userConfig；前端弹出确认弹窗，列出将立即执行的 hooks、MCP 服务器命令以及其他接入能力。启用后技能以 `插件名:技能名` 注册到技能目录，MCP 服务器以 `插件名__服务器名` 进入工具池并异步连接，hooks 追加到脚本 hook 链，斜杠命令与具名子代理可用。写盘失败或技能同步失败会回滚启用状态。
- **停用**：断开该插件的 MCP 服务器（进行中的连接代际失效），移除技能、hooks、命令与插件子代理（下一回合/下一次事件生效）。
- **移除**：`Manager.Remove` 先校验插件存在、已停用，清理 config.json 中该插件的 `pluginUserConfig`（避免残留敏感凭据），再删除安装副本、`plugins/data/<name>` 与配置记录。
- **更新**：市场条目版本与本机已安装版本不同时显示「更新」按钮。更新先按已保存的 `userConfig` 校验新包（新版本新增必填项时，启用中的插件需先停用再更新，避免替换后配置损坏），复制到临时目录后原子替换安装副本（失败恢复旧副本），保留 `plugins/data/<name>` 与启用状态；启用中的插件会同步技能并重连新旧 MCP 服务器。启动时 `CleanTempDirs` 清理 `.tmp-*` 与更新遗留的 `.bak-update-*`（正式目录缺失时先恢复备份并重建插件索引）。

## 插件市场

市场缓存目录：`plugins/marketplaces/<市场名>/`；清单为 `.claude-plugin/marketplace.json`：

```json
{
  "name": "my-market",
  "plugins": [
    { "name": "alpha", "description": "Alpha 插件", "version": "1.0.0", "source": "./plugins/alpha" },
    { "name": "beta", "source": { "source": "github", "repo": "owner/repo", "ref": "main", "path": "packages/beta" } }
  ]
}
```

支持的来源类型：

- `local` / 字符串相对路径：`./plugins/alpha`、`plugins/alpha`（必须留在市场缓存目录内）；也可写 `{"source":"local","path":"..."}`。
- `github`：`{"source":"github","repo":"owner/repo","ref":"main","path":"sub"}`。
- `git`：`{"source":"git","url":"https://host/repo.git","ref":"v1","path":"sub"}`。
- `url`：`{"source":"url","url":"https://host/plugin.zip","path":"sub"}`（`.zip` 下载解压，否则按 Git 克隆）。
- `npm`：`{"source":"npm","package":"@scope/pkg","version":"1.2.3","path":"pkg"}`。

添加市场来源支持：本地目录、`owner/repo` 简写、Git 地址、`npm:<包名>[@版本]`、`https://.../plugin.zip`。市场支持刷新（名称不一致或清单损坏时保留旧缓存并报错）与移除（不影响已安装插件）。

### 市场安全边界

- 下载与 `web_fetch` / `web_search` 共用 `backend/netguard`：仅 http/https、拒绝 URL 内嵌用户名密码、禁止代理与连接复用、拨号层按 DNS 解析结果拒绝回环/私网/链路本地/云元数据/保留网段、重定向逐跳校验、只允许 80/443 端口，响应大小有上限。
- Git 来源只接受 `http` / `https`（拒绝 ssh/git/scp、`file://`、本地路径、`ext::` 与内嵌用户名/密码的 URL）；clone 前解析主机并拒绝非公网地址，ref 禁止以 `-` 开头或含控制字符。Git 子进程通过每次 clone 启动的本地代理访问 HTTP(S)，代理拨号复用 `netguard.DialContext`（按解析结果固定公网 IP、仅 80/443），并关闭 Git HTTP 重定向（`http.followRedirects=false`），防止 DNS rebinding 与子进程自行解析绕过 SSRF 边界。
- `git` / `npm` 子进程环境经 `backend/safeenv` 过滤，不继承宿主凭据类环境变量；子进程输出有界截断保留尾部、超时/取消回收整棵进程树；Git clone 禁用 HTTP 跨主机重定向（`http.followRedirects=false`）且拒绝内嵌用户名/密码的远程地址；错误信息脱敏且不回显完整参数，市场来源日志同样脱敏。Git 子进程实际连接仍由系统 Git 完成（启动前公网解析预检不能防御 DNS rebinding），需要更强隔离时请在系统/容器网络层限制。
- 市场条目名必须与插件 manifest `name` 一致；本地/远程来源解析后的子目录必须留在来源根内。

## 具名子代理调用与权限

- `spawn_subagent` 参数 `subagent_type` 可填用户自定义子代理名称、插件限定名 `插件名:子代理名`，或跨插件唯一的插件短名。解析优先级：用户自定义同名 > 插件限定名；插件短名仅在无同名用户子代理且跨插件唯一时接受。
- 主 Agent 系统提示在 `spawn_subagent` 工具可用时动态列出全部可选名称与描述（插件停用/启用、用户配置增删后下一次上下文刷新生效），模型据此选择 `subagent_type`。插件页与子代理页展示描述以供用户确认。
- 工具白名单与默认工具集：用户自定义与默认子代理显式保存 `tools` 列表（空列表 = 不允许任何工具），支持 `*` 后缀通配；不再提供「允许全部工具」开关。默认工具集为全部可开内置工具：`bash` / `read_file` / `write_file` / `edit_file` / `glob` / `grep` / `get_current_time` / `send_email` / `list_skills` / `load_skill` / `load_skill_resource` / `save_artifact` / `load_artifact` / `list_artifacts` / `list_artifact_versions` / `delete_artifact`；默认子代理未配置、新建自定义子代理、以及 frontmatter 省略 `tools` 的插件子代理都使用该默认工具集，用户可逐项取消勾选。MCP 工具由 MCP 服务器权限（`mcpServers` 或插件 `subagentAccess`）单独控制，不在工具白名单中配置 `mcp__server__*`；子代理不支持「允许全部 MCP 服务器」，`mcpServers` 必须显式列出具体服务器（不允许 `*`）。子代理默认始终不含 `spawn_subagent` / `todo_write` / 记忆 / 日程 / `ask_user`，不可递归。
- 访问策略：
  - 默认子代理（未指定类型或传 `default`，固定名称 `default` 为内置保留名称）：可在「子代理」页编辑描述、轮次上限、模型、工具白名单、MCP 服务器与系统提示（名称不可改、不可删除）；未勾选 MCP 服务器时不获得任何插件 MCP 能力；默认工具白名单全选全部可开内置工具，可按需取消勾选（产物工具 `save_artifact` / `load_artifact` / `list_artifacts` / `list_artifact_versions` / `delete_artifact`，其中 `save_artifact` 可按 `path` 读取工作区文件，产物文件只存放在配置目录下）。
  - 用户自定义子代理：`mcpServers` 显式列出可见的 MCP 服务器（空 = 不允许任何 MCP；不再支持 `*` 通配与「允许全部」），按当前服务器列表逐项勾选；子代理不允许配置插件，也不提供子代理级技能白名单。
  - 插件子代理：仅按其所属插件 manifest `subagentAccess.mcpServers` 开放该插件自身 MCP 服务器，不跨插件继承，插件停用后权限消失。
  - 技能：全部已启用技能（用户、内置与已启用插件提供的技能）对所有子代理统一可见，不按插件或子代理单独筛选；仅受全局技能启用开关与工具白名单（`list_skills` / `load_skill` / `load_skill_resource`）限制。
- 模型覆盖：`model` 为空跟随设置中的默认模型（默认与自定义子代理一致，不随会话级模型覆盖变化，也不继承默认子代理模型；界面下拉选择「跟随默认模型」）；非空时按名称在设置页模型列表中查找，使用该模型独立的 BaseURL / API Key 与采样参数（配置了思考强度时按其执行，否则保持子代理默认抑制思考）。找不到名称时子代理返回明确错误而不是把名称硬发给当前端点。
- 子代理默认最多 30 轮，具名子代理可通过插件 frontmatter `max_turns` 或用户配置 `maxTurns` 覆盖（范围 1-100）；工具调用同样经过 `PreToolUse` / `PostToolUse` hooks 与权限审批；定时任务及其派生的子代理无人值守，需审批即拒绝，主对话派生的子代理仍走主界面确认。工具白名单在 hook 执行前先判定，白名单外调用不会触发审批或脚本。

## config.json 相关字段

```json
{
  "enabledPlugins": ["my-plugin"],
  "marketplaces": [{ "name": "official", "source": "anthropics/claude-plugins-official" }],
  "pluginUserConfig": {
    "my-plugin": { "apiKey": "secret", "verbose": false }
  },
  "subagents": [
    {
      "name": "reviewer",
      "description": "代码审查子代理",
      "model": "gpt-4o",
      "maxTurns": 20,
      "tools": ["read_file", "glob"],
      "mcpServers": ["my-plugin__fetch"]
    }
  ]
}
```

- `subagents[].name`：小写字母/数字/连字符，1–64 字符；同名保存覆盖，删除不存在名称报错；`tools` 为工具白名单（空列表表示无工具；MCP 权限由 `mcpServers` 显式控制）；`mcpServers` 为允许的 MCP 服务器名列表（空 = 不允许任何 MCP；不支持 `*` 通配）；`maxTurns` 为轮次上限（1-100，省略或 0 使用默认 30 轮）；`prompt` 上限 64KB，`description` 上限 500 字符。
- `pluginUserConfig` 含敏感值，随 `config.json` 以 0600 落盘；移除插件时自动清理对应条目。
