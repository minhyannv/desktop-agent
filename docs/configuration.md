# 配置参考

> 返回 [README](../README.md) · 相关：[Hooks 指南](hooks.md) · [插件与子代理](plugins.md) · [内置工具](tools.md) · [English](en/configuration.md)

全部通过设置页配置，保存即写盘 `~/.desktop-agent/config.json` 并热切换生效（不支持环境变量配置模型）。设置页分为五组：

- **模型**：按 Provider 分组的模型列表（Provider 连接参数 + 模型名称/模型 ID/采样参数/思考强度），用单选标记唯一的**默认模型**（新会话使用，其余模型用于会话级切换与高级路由）；「高级路由（可选）」默认收起，展开后用下拉/有序列表选择辅助模型与回退链（均按模型行选择，改名不失配）；默认子代理模型在「子代理」页默认子代理的「编辑配置」弹窗中配置。
- **工具与服务**：脚本 hooks（增删改事件脚本配置，保存后下一次事件触发生效）、联网搜索后端与 Key、SMTP 邮件发送配置及测试发信、`get_current_time` 使用的时区（跟随系统或常用 IANA 时区）。
- **安全与隐私**：权限审批（默认/按工具/越界）、敏感词检测开关与跨会话记忆总开关。
- **界面与偏好**：外观主题、界面语言（简体中文 / English，选择后立即切换并自动保存，无需重启）、快捷键说明。
- **系统与维护**：环境信息与日志导出、用量统计、检查更新（GitHub Releases）、配置与数据备份。

回合进行中保存的配置从下一回合生效；若配置进入 `loadDegraded` 保护（含凭据段或整文件损坏），界面顶部会提示且后端拒绝保存，避免默认值覆盖原文件中的密钥。

#### 模型列表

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

#### 权限审批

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

#### 用户脚本 hooks

`hooks` 段为有序列表（可选，缺省不启用）。完整配置字段、输入输出协议与 8 类事件示例见 [Hooks 指南](hooks.md)。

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

#### SMTP 邮件发送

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

#### 联网搜索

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

#### 时区

`timezone` 字段（空字符串或字段缺省 = 跟随系统本地时区，其余须为 IANA 时区名，非法值加载时回退为跟随系统）；`get_current_time` 每次执行时实时读取，保存后下一次查询生效。

#### 敏感词检测

`sensitiveWord.enabled` 开关，即时生效；内置词库在首次启用并检测时懒加载，关闭状态不构建自动机：

- 用户输入命中 → 直接拦截返回：不发给模型、不写入历史与落盘，拦截原因（含命中词列表）直接展示给用户；
- 内置词库来自 [go-swd](https://github.com/kirklin/go-swd)（约 1.6 万条，含色情低俗/涉政/暴恐/违禁/广告法等分类）；
- 自定义词库：`~/.desktop-agent/sensitive-words.txt`，一行一词（`#` 开头为注释），修改保存后自动热加载；热加载构造完整新词库后一次性原子替换，检测不会读到半更新状态。

#### MCP 服务器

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

#### 工具与技能开关

`disabledTools` 与 `disabledSkills` 为被禁用名称列表，其余默认启用。

#### 插件与自定义子代理

插件只包含技能，插件状态保存在 `plugins/installed.json`（不再写入 `config.json`）；插件包、市场清单与具名子代理配置见 [插件与子代理](plugins.md)。

`config.json` 中与子代理相关的字段：

- `subagents`：用户自定义具名子代理数组（`name` / `description` / `model` / `tools` / `skills` / `prompt` / `maxTurns` / `mcpServers`）。
