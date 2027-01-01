# 技能插件、插件市场与具名子代理

> 返回 [README](../README.md) · [English](en/plugins.md)

本文档说明只包含技能的插件包格式、插件市场来源与安装流程、具名子代理配置和各自的安全边界。插件实现位于 `backend/plugin/`（领域）、`backend/plugin_adapters.go`（运行时适配）与 `frontend/view_plugins.go` / `frontend/view_marketplace.go`（界面）。

## 设计原则

- 插件只提供技能，不承载 MCP 服务器、hooks、斜杠命令、子代理或用户配置；manifest 里的其他能力字段一律忽略。
- 插件没有启用/停用状态与配置表单：从市场安装或更新成功后技能立即进入技能目录，卸载插件即移除其技能。
- 市场只是目录：添加市场不会自动安装插件，安装、更新与卸载都以市场条目为单位操作。
- 插件状态只有一个事实来源：`<dataDir>/plugins/installed.json`；不再写进 `config.json`。

## 插件包布局

插件安装目录：`<dataDir>/plugins/<插件名>/`。两个可选文件/目录：

- 身份 manifest：`.claude-plugin/plugin.json`（不存在时按空 manifest 处理，不影响技能加载）。只读取 `name` / `description` / `version` / `author` / `homepage` / `repository` / `license` / `keywords`。
- 技能：根目录 `SKILL.md`（单技能，技能名取 frontmatter `name`），或 `skills/<技能名>/SKILL.md`（可多个，目录名必须与 frontmatter `name` 一致）。

`SKILL.md` 按 agentskills.io 规则校验；技能目录与 `SKILL.md` 不能是符号链接或非常规文件。单个技能校验失败会在插件卡片里记为告警并跳过，不阻止同包其余合法技能加载；没有任何合法技能时，从市场安装/更新会被拒绝。

安装后的技能以原名注入技能目录（不再使用 `插件名:技能名` 前缀），界面来源标记为 `plugin:<插件名>` 且只读。同名优先级：用户技能 > 内置技能 > 插件技能；多个插件提供同名技能时，按插件名的字典序后加载者覆盖前者（界面按当前生效来源判断）。

## 安装、更新与移除

- **安装**：只能通过插件市场条目安装。安装会校验插件名、来源安全与 `SKILL.md`，至少包含一个合法技能；复制到临时目录后再替换正式目录，失败清理临时目录。
- **更新**：安装时会把市场清单版本记入 `installed.json` 的 `catalogVersion`；市场条目版本经语义化版本比较高于该值时显示「更新」按钮。更新先复制到暂存目录并校验技能，再备份旧目录、替换新目录；替换失败回滚旧副本。
- **移除**：删除安装目录与 `installed.json` 中的记录；删除前先备份目录，删除或写记录失败时恢复。移除后面板中的技能立即失效，用户自建同名技能重新生效。
- **启动清理**：启动时清理 `.tmp-*` 临时目录，并尝试从 `.tmp-rollback-<插件名>` 恢复上次中断的更新/卸载。

安装限制：文件数 ≤ 2000、单文件 ≤ 10MB、总量 ≤ 50MB；拒绝符号链接、设备文件等非常规文件，跳过 `.git` 目录；写入走 `backend/fileutil`（目录 0700，普通文件 0600，保留可执行位 0700）。

## 插件市场

市场目录：`plugins/marketplaces/<市场名>/`（远程市场）或用户指定的本机目录（本地市场原地读取）。市场清单固定为 `.claude-plugin/marketplace.json`：

```json
{
  "name": "my-market",
  "plugins": [
    { "name": "alpha", "description": "Alpha 技能插件", "version": "1.0.0", "source": "./plugins/alpha" },
    { "name": "beta", "version": "2.0.0", "source": { "source": "github", "repo": "owner/repo", "ref": "main", "path": "packages/beta" } }
  ]
}
```

清单要求：至少一个插件条目、插件名唯一、来源合法；市场名缺失时回退目录名。插件名必须是安全的单级目录名（不能为空、首尾空白、隐藏名、路径分隔符、`.`/`..` 或保留名 `marketplaces` / `installed.json`）。

支持的来源类型：

- `relative`：字符串相对路径（如 `./plugins/alpha`）或 `{"source":"relative","path":"..."}`，解析后必须留在市场目录内。
- `github`：`{"source":"github","repo":"owner/repo","ref":"main","path":"sub"}`。
- `url`：`{"source":"url","url":"https://host/repo.git","path":"sub"}`，按 Git 仓库克隆。
- `git-subdir`：`{"source":"git-subdir","url":"https://host/repo.git","path":"sub","ref":"..."}`。

不支持 `npm`、zip 归档、命令或 ssh 等来源；不支持的来源类型在校验清单时直接报错。

添加市场来源支持：

- 本地目录路径（必须已存在且是目录）；
- GitHub 简写 `owner/repo`；
- `http://` / `https://` Git 地址（禁止内嵌用户名/密码、禁止 ssh/git/scp/`file://`/`ext::`）。

支持的界面操作：添加官方市场（`anthropics/claude-plugins-official`）、添加自定义市场、刷新市场缓存、移除市场记录，以及从条目安装/更新插件。移除市场只删除缓存与记录，不影响已安装插件；刷新失败或名称不一致时保留旧缓存并报错。

### 市场安全边界

- 远程市场与远程插件通过 Git 子进程克隆，`backend/plugin/gitproxy.go` 在每次 clone 启动本地受约束 HTTP(S) 代理，拨号复用 `backend/netguard.DialContext`：仅公网地址、仅 80/443、按 DNS 解析结果固定 IP、关闭 Git HTTP 重定向，避免私网/回环/云元数据访问与 DNS rebinding。
- Git 子进程只接受 `http`/`https` 地址；ref 不能以 `-` 开头或包含控制字符；子进程环境经 `backend/safeenv` 过滤，不继承凭据类环境变量；输出有界截断并做脱敏，超时回收整棵进程树。
- 本地相对来源解析后必须留在市场/仓库目录内（`safeSubdir`），防止 `..` 逃逸。
- 插件目录复制拒绝链接与越界路径，并限制文件数、单文件与总量；所有注册表写入走 `fileutil.AtomicWrite`（0600）。

## 注册表 `plugins/installed.json`

```json
{
  "version": 1,
  "marketplaces": {
    "official": {
      "source": "anthropics/claude-plugins-official",
      "installLocation": "/path/to/data/plugins/marketplaces/official",
      "lastUpdated": "2026-01-01T00:00:00Z"
    }
  },
  "plugins": {
    "alpha": {
      "marketplace": "official",
      "version": "1.0.0",
      "url": "https://github.com/owner/repo.git",
      "ref": "main",
      "sha": "abc123",
      "path": "packages/alpha",
      "installedAt": "2026-01-01T00:00:00Z"
    }
  }
}
```

插件领域操作（添加/移除/刷新市场、安装/更新/卸载插件）在进程内串行执行；界面操作期间使用忙碌状态阻止重复点击。

## 具名子代理

插件不再提供子代理；具名子代理只来自用户配置 `subagents`（保存在 `config.json`，界面「子代理」页管理）。以下规则同时适用于主对话派生的子代理：

- `spawn_subagent` 的 `subagent_type` 可填用户自定义子代理名称，或 `default`（内置默认子代理，固定名称不可改名/删除）；系统提示动态列出可用名称与描述。
- 可用工具 `tools` 是显式列表（空列表 = 不允许任何工具；可开内置工具 `bash` / `read_file` / `write_file` / `edit_file` / `glob` / `grep` / `get_current_time` / `send_email` / `save_artifact` / `load_artifact` / `list_artifacts` / `list_artifact_versions` / `delete_artifact`）；技能工具由可用技能自动控制，不列入可用工具。
- 可用技能 `skills`：显式列表，空列表或未配置（含 `nil`）均表示不允许任何技能，需显式勾选；技能工具（`list_skills` / `load_skill` / `load_skill_resource`）随非空可用技能自动启用，并按可用技能过滤系统提示技能目录与加载范围。
- MCP 权限 `mcpServers` 是显式服务器名列表（空 = 无 MCP，不接受 `*`）；不再有插件级 MCP 授权。
- `model` 为空跟随设置中的默认模型；非空时按名称在模型列表中解析独立端点与参数，找不到时返回明确错误。默认最多 30 轮，可用 `maxTurns`（1-100）覆盖。
- 子代理默认不含 `spawn_subagent` / `todo_write` / 记忆 / 日程 / `ask_user`，不可递归；子代理不注入人格与记忆。
- 定时任务派生的子代理无人值守，遇到需要审批的工具调用直接拒绝；主对话派生的子代理仍走主界面审批。

`config.json` 中与子代理相关的字段：

```json
{
  "subagents": [
    {
      "name": "reviewer",
      "description": "代码审查子代理",
      "model": "gpt-4o",
      "maxTurns": 20,
      "tools": ["read_file", "glob"],
      "skills": ["my-skill"],
      "mcpServers": ["fetch"],
      "prompt": "你是一个代码审查子代理。"
    }
  ]
}
```

- `name`：小写字母/数字/连字符，1–64 字符；`description` 上限 500 字符；`prompt` 上限 64KB。
- 同名保存覆盖，删除不存在名称报错；`tools`、`skills`、`mcpServers` 按上述显式权限列表语义校验与保存。
