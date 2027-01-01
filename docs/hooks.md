# 用户脚本 Hooks 使用指南

> 返回 [README](../README.md) · [English](en/hooks.md)

本文档说明如何通过 `config.json` 的 `hooks` 列表（或在设置页「工具与服务 → 脚本 Hooks」中维护）扩展 desktop-agent 的事件处理：在固定生命周期点执行外部命令，实现拦截、参数改写、工具输出替换、附加上下文注入与会话记录。

> 内置安全/观察 hook（权限硬拒绝与审批、敏感词拦截、调用日志、大输出告警）固定注册且始终先于用户脚本执行，用户脚本不能绕过。

## 目录

1. [快速开始](#快速开始)
2. [配置说明](#配置说明)
3. [事件参考](#事件参考)
4. [输入协议：stdin JSON](#输入协议stdin-json)
5. [输出协议：stdout 与退出码](#输出协议stdout-与退出码)
6. [附加上下文与工具结果改写](#附加上下文与工具结果改写)
7. [各事件完整示例](#各事件完整示例)
8. [执行顺序、安全与失败策略](#执行顺序安全与失败策略)
9. [生命周期触发时机](#生命周期触发时机)
10. [常见问题与排查](#常见问题与排查)

---

## 快速开始

在 `config.json` 中加入 `hooks` 数组（可选，缺省不启用）：

```json
{
  "hooks": [
    {
      "event": "PreToolUse",
      "command": "python3",
      "args": ["/path/hooks/pre_tool.py"],
      "matcher": "bash|write_file",
      "timeoutSeconds": 10
    }
  ]
}
```

对应的 `/path/hooks/pre_tool.py`：

```python
#!/usr/bin/env python3
import json
import sys

data = json.load(sys.stdin)
tool = data.get("tool_name", "")
args = data.get("tool_input", {})

if tool == "bash" and "git push --force" in args.get("command", ""):
    print(json.dumps({
        "decision": "block",
        "reason": "禁止 force push"
    }))
```

行为：模型调用 `bash` 执行 `git push --force` 前，脚本收到 JSON 载荷并返回拦截决策，工具不会执行，拦截原因会作为工具结果回给模型。

脚本也可以通过 `/path/hooks/pre_tool.py` 的绝对路径直接执行（需要可执行权限与 shebang）：

```json
{
  "event": "PreToolUse",
  "command": "/path/hooks/pre_tool.py"
}
```

可在设置页「工具与服务 → 脚本 Hooks」新增/编辑/删除（即时保存，无需重启）；手工编辑 `config.json` 后需重启应用生效；通过 `System.SetScriptHooks` 保存配置后，下一次事件触发即生效。

---

## 配置说明

`hooks` 是**有序列表**，每条配置字段如下：

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `event` | 是 | 事件名，见[事件参考](#事件参考)。大小写、连字符、下划线不敏感，如 `pre_tool_use`、`PreToolUse` 均有效。 |
| `command` | 是 | 可执行文件路径或命令；`shell: true` 时为 shell 命令字符串。不能为空。 |
| `args` | 否 | 传给可执行文件的参数数组；`shell: true` 时逐项加引号追加到 `command` 后。 |
| `matcher` | 否 | 工具名列表或正则过滤。空或 `*` 匹配全部；简单工具名列表与复杂正则规则见下；按事件匹配不同目标字段，见下表。 |
| `shell` | 否 | 是否经系统 shell 执行，默认 `false`。 |
| `onFailure` | 否 | 失败策略：`block`（默认，fail-closed）或 `allow`（fail-open 并记告警）。 |
| `timeoutSeconds` | 否 | 单次脚本超时秒数。缺省或 `=0` 取默认 10 秒；负数非法拒绝；上限 300 秒，超过收敛到 300。 |

### matcher 匹配目标

| 事件 | 匹配字段 | 常见值示例 |
| --- | --- | --- |
| `PreToolUse` / `PostToolUse` | 工具名（`tool` / `tool_name`） | `^bash$`、`bash\|write_file`、`mcp__.*` |
| `SessionStart` | `source` | `startup\|resume`、`compact` |
| `SessionEnd` | `reason` | `clear\|prompt_input_exit` |
| `PreCompact` | `trigger` | `manual`、`auto`、`manual\|auto` |
| `SubagentStop` | `agent_type` | `subagent` |
| `UserPromptSubmit` / `Stop` | 无匹配字段，忽略 matcher | — |

匹配规则分三类：

- 空或 `*`：匹配全部。
- **简单工具名列表**（不含正则元字符的项以 `,` 或 `|` 分隔，允许空白，如 `"Edit, Write"`、`"Bash | Read"`、`"bash|write_file"`）：每项先做 Claude 工具名别名映射（`Bash`→`bash`、`Read`→`read_file`、`Edit`→`edit_file`、`Write`→`write_file`、`Glob`→`glob`、`Grep`→`grep` 等，原生工具名与 `mcp__...` 名原样保留），再与目标字段做**精确匹配**（避免 `bash` 误命中 `bash_extra`）。`"Edit, Write"` 因此匹配 `edit_file` 或 `write_file`。
- **复杂正则表达式**（含 `.` `*` `+` `?` `(` `)` `[` `]` `^` `$` `\` 等元字符，如 `mcp__.*`、`^bash$`）：按 Go RE2 正则匹配目标字段；正则编译结果带容量上限缓存，避免每次工具调用重复编译。

非法正则会在配置保存/加载时被拒绝；加载时非法条目会跳过并记告警。运行时遇到手工构造的非法 matcher，会按“匹配全部”处理，避免静默跳过校验脚本。

### shell 模式

默认 `shell: false` 直接按 `argv` 启动进程，不经过 shell，`args` 原样传递：

```json
{
  "event": "PreToolUse",
  "command": "python3",
  "args": ["/path/hooks/check.py", "--flag", "a b"],
  "matcher": "bash"
}
```

此时 `|`、`>`、`&&`、`$HOME`、通配符都不会被 shell 解释。需要管道、重定向、变量或条件判断时设置 `shell: true`：

```json
{
  "event": "PostToolUse",
  "command": "jq -r '.output' > /tmp/last-output.txt; echo '已记录'",
  "shell": true
}
```

- Linux/macOS 经 `sh -c` 执行；Windows 经 `cmd.exe /d /v:off /s /c` 执行（关闭 AutoRun 与延迟扩展，避免 `!` 被展开）。
- 同时配置 `args` 时，每个参数会被加引号后追加到命令字符串末尾；`command` 本身保留 shell 语义（可含管道、重定向、变量等）。
  - Windows 下 `args` 先按 MSVCRT 规则加双引号并转义反斜杠/引号，再做 cmd 脱字符转义，空格、引号、反斜杠、`& | < > ( ) ^` 等字符均会原样传给子进程。
  - 受 `cmd.exe` 限制，Windows 下 `args` 不能包含 `%`（即使双引号内也会展开 `%VAR%` 且无法安全转义）或换行、回车、NUL；这类配置在保存/加载与执行时都会被拒绝，请把变量写进 `command` 或改用 `shell: false`。
- shell 模式会带来命令注入与平台差异风险；参数中可能包含空格/引号时优先考虑默认模式或显式调用解释器脚本。

### 脚本运行环境

- **工作目录**：工具事件优先使用工具调用的工作目录，否则使用当前工作区；其余事件使用当前工作区。
- **stdin**：单个 JSON 对象，见[输入协议](#输入协议stdin-json)。
- **环境变量**：继承经 `safeenv` 过滤后的环境（宿主敏感变量不会传入），并额外设置 `DESKTOP_AGENT_HOOK_EVENT=<事件名>`。
- **输出缓冲**：stdout 与 stderr 各最多保留末尾 64KB，防止脚本输出占满内存。
- **PostToolUse 输出截断**：传给脚本的 `output` / `tool_response` 超过 1MB 时会截断，并设置 `outputTruncated: true`。
- **超时与取消**：超过 `timeoutSeconds`、回合取消或应用关闭时会终止脚本进程；`cmd.WaitDelay` 避免孙进程占住管道导致永久阻塞。

### 配置加载与校验

- 加载 `config.json` 时：非法条目（未知事件、空命令、非法 matcher、未知 `onFailure`、负超时等）跳过并记录告警，不影响应用启动。
- 在设置页「工具与服务 → 脚本 Hooks」保存或调用 `System.SetScriptHooks` 保存时：遇到非法条目直接返回错误，不修改当前配置也不写盘。
- 清空列表后保存会移除配置中的 `hooks` 字段。
- 配置快照在每次事件触发时实时读取，因此保存后无需重建 HookSystem。

---

## 事件参考

支持 8 类事件：

| 事件 | 作用 | 可阻塞 | 普通文本 stdout 语义 | 能否注入 `additionalContext` |
| --- | --- | --- | --- | --- |
| `UserPromptSubmit` | 用户输入提交后、发给模型前 | 是（拦截输入） | 作为拦截原因 | 是（需 JSON） |
| `PreToolUse` | 工具执行前 | 是（拒绝/改写调用） | 作为拦截原因 | 是（JSON） |
| `PostToolUse` | 工具执行后 | 否 | 作为反馈附加给模型 | 是（JSON） |
| `Stop` | 模型给出最终文本、准备收尾前 | 是（要求继续本轮） | 作为继续反馈 | 是（JSON） |
| `SessionStart` | 会话启动/恢复/新建/切换/压缩后 | 否 | 作为会话上下文注入 | 是（JSON） |
| `SessionEnd` | 会话结束/切换/退出时 | 否 | 忽略 | 否 |
| `PreCompact` | 上下文压缩前 | 是（阻止本次压缩） | 作为摘要附加指示 | 是（JSON） |
| `SubagentStop` | 子代理结束时 | 是（要求子代理继续，正常结束时） | 作为继续反馈 | 是（JSON） |

---

## 输入协议：stdin JSON

脚本从 stdin 读取一个 JSON 对象。公共字段与主流产品常用别名会同时输出：

| 字段 | 别名 | 出现事件 | 说明 |
| --- | --- | --- | --- |
| `event` | `hook_event_name` | 全部 | 事件名，规范大小写如 `PreToolUse`。 |
| `session_id` | — | 全部 | 当前会话 ID；未绑定会话时可能为空。 |
| `cwd` | — | 全部 | 当前工作目录或本次工具调用目录。 |
| `prompt` | — | `UserPromptSubmit` | 用户输入内容。 |
| `tool` | `tool_name` | `PreToolUse` / `PostToolUse` | 工具名。 |
| `toolCallId` | `tool_use_id` | `PreToolUse` / `PostToolUse` | 工具调用 ID。 |
| `input` | `tool_input` | `PreToolUse` / `PostToolUse` | 工具参数对象。 |
| `output` | `tool_response` | `PostToolUse` | 工具执行结果文本（超过 1MB 截断）。 |
| `outputTruncated` | — | `PostToolUse` | 传给脚本的 output 是否被截断。 |
| `last_assistant_message` | — | `Stop` / `SubagentStop` | 模型/子代理最后一条助手文本。 |
| `stop_hook_active` | — | `Stop` / `SubagentStop` | 当前是否因对应的 Stop hook 要求继续而再次触发。 |
| `source` | — | `SessionStart` | `startup` / `resume` / `clear` / `compact`。 |
| `model` | — | `SessionStart` | 当前模型名。 |
| `reason` | — | `SessionEnd` | `clear` / `prompt_input_exit` / `other` 等。 |
| `trigger` | — | `PreCompact` | `manual` / `auto`。 |
| `custom_instructions` | — | `PreCompact` | 自定义压缩指示（当前通常为空字符串/省略）。 |
| `agent_id` | — | `SubagentStop` | 子代理运行 ID，如 `sub-1`。 |
| `agent_type` | — | `SubagentStop` | 子代理类型，当前固定为 `subagent`。 |

包含空值的可选字段会通过 `omitempty` 省略。脚本应始终按缺失字段容错读取。

---

## 输出协议：stdout 与退出码

### 退出码规则

| 退出情况 | 语义 |
| --- | --- |
| 退出码 `0` | 正常返回，再解析 stdout。 |
| 退出码 `2` | **始终拦截**（即使配置了 `onFailure: "allow"`）。优先使用 JSON 原因，其次 stderr，其次普通文本 stdout。 |
| 其他非零退出、启动失败、超时、取消 | 按 `onFailure` 处理：默认 `block`（fail-closed，转为拦截/反馈）；`allow` 时放行并记告警。 |

各事件对“拦截”的具体表现不同：

- `UserPromptSubmit`：拒绝本次输入，不发给模型。
- `PreToolUse`：拒绝本次工具调用，原因作为工具结果回给模型。
- `PreCompact`：跳过本次压缩，原因反馈给模型/调用方。
- `Stop` / `SubagentStop`：非零或文本反馈会要求继续（受 3 次上限保护）。
- `PostToolUse`：不阻止工具，失败/文本会转成附加反馈（不改变工具输出）。
- `SessionStart` / `SessionEnd`：只记录告警，不阻断会话。

### 退出码 0 时的 stdout 解析

1. **stdout 为空（仅空白）**：放行。
2. **普通文本（非 `{` 开头）**：
   - `UserPromptSubmit` / `PreToolUse`：作为拦截原因；
   - `PreCompact`：作为追加给摘要模型的指示；
   - `SessionStart`：作为会话上下文文本；
   - `PostToolUse` / `Stop` / `SubagentStop`：作为面向模型的反馈；
   - `SessionEnd`：忽略。
3. **JSON 对象**：按字段解析决策。

> 注意：如果你要返回 `additionalContext`，必须输出合法 JSON。普通文本不会自动识别为上下文，其语义见上表。

### JSON 输出字段

顶层字段：

```json
{
  "decision": "block",
  "reason": "可选原因",
  "continue": false,
  "stopReason": "continue=false 时的停止原因",
  "additionalContext": "附加上下文",
  "additional_context": "附加上下文（下划线别名）",
  "updatedInput": {"command": "echo safe"},
  "updatedToolOutput": "替换后的工具输出",
  "updatedOutput": "替换后的工具输出（别名）",
  "updatedMCPToolOutput": "替换后的工具输出（别名）",
  "hookSpecificOutput": {
    "hookEventName": "PostToolUse",
    "permissionDecision": "allow",
    "permissionDecisionReason": "可选原因",
    "additionalContext": "附加上下文",
    "additional_context": "附加上下文（下划线别名）",
    "updatedInput": {"command": "echo safe"},
    "updatedToolOutput": "替换后的工具输出",
    "updatedOutput": "替换后的工具输出（别名）",
    "updatedMCPToolOutput": "替换后的工具输出（别名）"
  }
}
```

决策判定规则：

- `hookSpecificOutput.permissionDecision` 优先于顶层 `decision`：
  - `deny`：拦截，原因取 `permissionDecisionReason` → 顶层 `reason` → 默认文本；
  - `ask`：当前没有脚本级 UI 询问通道，安全默认**按拒绝处理**并说明不支持；
  - `allow`：放行（不会绕过已执行的内置安全检查）。
- 顶层 `decision`：
  - `block` / `deny`：拦截，原因取 `reason` 或默认文本；
  - `approve` / `allow`：放行。
- `continue: false`：拦截，原因取 `stopReason` → `reason` → 默认文本。
- `additionalContext` / `additional_context`（别名）：同时支持顶层与 `hookSpecificOutput`，各处都有时都会收集并按顺序去重。
- `updatedInput`：支持顶层与 `hookSpecificOutput`，后者优先。
- `updatedToolOutput` / `updatedOutput` / `updatedMCPToolOutput`：支持顶层与 `hookSpecificOutput`，按 `hookSpecificOutput.updatedToolOutput` → `updatedOutput` → `updatedMCPToolOutput` → 顶层 `updatedToolOutput` → `updatedOutput` → `updatedMCPToolOutput` 的顺序取第一个可用值；非字符串值会序列化为 JSON 字符串。

注意：JSON 解析失败且以 `{` 开头的输出会按普通文本处理（保持 fail-closed 语义）。

---

## 附加上下文与工具结果改写

### additionalContext 注入方式

可产生上下文的来源：

- `SessionStart`：会话级上下文，缓存至当前会话切换/结束；触发后从后续模型请求开始注入。
- `UserPromptSubmit`：本轮上下文，随本回合请求注入。
- `PreToolUse`：附加到本次工具结果旁。
- `PostToolUse`：附加到本次工具结果旁。
- `Stop` / `SubagentStop`：作为继续反馈的一部分交给模型。
- `PreCompact`：作为摘要模型的附加指示（不是聊天上下文）。

格式与限制：

- 上下文统一包装为 `<system-reminder>...</system-reminder>`，作为模型输入的一部分，不作为普通 UI 聊天消息落盘。
- 文本内嵌套的 `<system-reminder>` / `</system-reminder>` 会被转义为 `&lt;system-reminder>` 等，避免提前闭合标签。
- 单次上下文注入合计最多 10000 字符，超出会截断并附加 `[hook context truncated]`，后续上下文不再追加。
- 请求级上下文（`SessionStart` / `UserPromptSubmit` / `PreCompact` 阻止原因）会拼在最后一条 user 消息前，不写入持久化历史。

### PostToolUse 替换输出

- `updatedToolOutput` / `updatedOutput` / `updatedMCPToolOutput` 会替换工具结果本身，替换**先于**大输出落盘（`PersistLargeOutput`）和最终 ToolMessage 生成。
- 主 Agent 与子代理的工具调用路径都会应用替换与上下文。
- 多个匹配 `PostToolUse` 脚本会并发执行，替换输出按配置顺序合并，后配置脚本的替换结果生效；附加上下文与反馈按配置顺序累积。
- `decision: "block"` + `reason` 不会丢弃工具输出，而是把 `reason` 作为反馈附加在工具结果旁。
- 脚本失败默认转成反馈告警（`hook script failed: ...`），不丢弃原始工具结果；`onFailure: "allow"` 时仅记录日志。

### PreToolUse 改写参数

- 脚本返回 `updatedInput` 后，Agent 会按改写后的参数重新序列化再执行工具。
- 改写结果会先重新经过内置权限/硬拒绝校验；校验不通过则拒绝本次调用。
- 没有配置内置校验器时，`updatedInput` 会被拒绝（`hook updatedInput rejected: no input validator configured`），避免绕过安全检查。
- `additionalContext` 会附加在本次工具结果旁，无论工具成功还是返回错误输出。

---

## 各事件完整示例

以下示例均为 Python 3，配置使用 `python3` 执行脚本；实际使用时替换脚本路径。所有脚本都必须从 `sys.stdin` 读取 JSON。

### 1. UserPromptSubmit

配置：

```json
{
  "event": "UserPromptSubmit",
  "command": "python3",
  "args": ["/path/hooks/user_prompt.py"]
}
```

`user_prompt.py`：

```python
#!/usr/bin/env python3
import json
import sys

data = json.load(sys.stdin)
prompt = data.get("prompt", "")

if "force push" in prompt:
    print(json.dumps({"decision": "block", "reason": "禁止直接 force push"}))
else:
    print(json.dumps({
        "hookSpecificOutput": {
            "hookEventName": "UserPromptSubmit",
            "additionalContext": "当前仓库规范：提交前必须运行 gofmt 和 go build。"
        }
    }))
```

行为：
- 命中拦截时输入不会发给模型，也不落盘；原因展示给用户。
- 放行时 `additionalContext` 只进入模型请求，不作为聊天消息显示。
- 内置敏感词拦截先于脚本执行，命中后脚本不会运行。

### 2. PreToolUse

配置：

```json
{
  "event": "PreToolUse",
  "command": "python3",
  "args": ["/path/hooks/pre_tool.py"],
  "matcher": "bash|write_file"
}
```

`pre_tool.py`：

```python
#!/usr/bin/env python3
import json
import sys

data = json.load(sys.stdin)
tool = data.get("tool_name", "")
args = data.get("tool_input", {})

if tool == "bash":
    cmd = args.get("command", "")

    if "git push --force" in cmd:
        print(json.dumps({
            "hookSpecificOutput": {
                "hookEventName": "PreToolUse",
                "permissionDecision": "deny",
                "permissionDecisionReason": "禁止 force push"
            }
        }))
    elif "cat README.md" in cmd:
        print(json.dumps({
            "hookSpecificOutput": {
                "hookEventName": "PreToolUse",
                "permissionDecision": "allow",
                "updatedInput": {"command": "sed -n '1,120p' README.md"},
                "additionalContext": "已把 cat 改写为分页查看 README"
            }
        }))
```

行为：
- `deny` / `block` / 普通文本 / 退出码 2 均拒绝本次工具调用。
- `allow` 只是脚本层不拦截，内置权限 hook 仍会先执行。
- `updatedInput` 改写参数后会重新通过内置权限/硬拒绝校验。
- `tool_input` / `input` 包含原始工具参数对象；`tool` / `tool_name` 为工具名。

### 3. PostToolUse

配置：

```json
{
  "event": "PostToolUse",
  "command": "python3",
  "args": ["/path/hooks/post_tool.py"],
  "matcher": "bash"
}
```

`post_tool.py`：

```python
#!/usr/bin/env python3
import json
import sys

data = json.load(sys.stdin)
output = data.get("output", "")

if "FAIL" in output:
    print(json.dumps({
        "hookSpecificOutput": {
            "hookEventName": "PostToolUse",
            "additionalContext": "检测到测试失败，请先修复再继续。",
            "updatedToolOutput": output + "\n[hook] 已标记为失败输出"
        }
    }))
```

行为：
- 脚本看到的 `output` / `tool_response` 已做 1MB 截断标记。
- `updatedToolOutput` 替换最终工具结果；`additionalContext` 以 `<system-reminder>` 附加。
- 多个匹配脚本并发执行，按配置顺序合并结果。
- `decision: "block"` + `reason` 只作为反馈附加，不丢弃工具输出。

### 4. Stop

配置：

```json
{
  "event": "Stop",
  "command": "python3",
  "args": ["/path/hooks/stop.py"]
}
```

`stop.py`：

```python
#!/usr/bin/env python3
import json
import sys

data = json.load(sys.stdin)

# 已经因 Stop hook 继续过一次时避免死循环（Agent 自身也有最多 3 次上限）
if data.get("stop_hook_active"):
    sys.exit(0)

msg = data.get("last_assistant_message", "")

if "测试通过" not in msg and "无需测试" not in msg:
    print(json.dumps({
        "decision": "block",
        "reason": "结束前请运行测试并说明测试结果。"
    }))
```

行为：
- 模型给出最终文本且无待办提醒时触发。
- 返回非空反馈时，Agent 追加用户消息 `Stop hook feedback: <反馈>` 并继续本轮，最多 3 次。
- 第二次及以后触发时 `stop_hook_active` 为 `true`。

### 5. SessionStart

配置：

```json
{
  "event": "SessionStart",
  "command": "python3",
  "args": ["/path/hooks/session_start.py"]
}
```

`session_start.py`：

```python
#!/usr/bin/env python3
import json
import sys

data = json.load(sys.stdin)
source = data.get("source", "")   # startup / resume / clear / compact
model = data.get("model", "")

context = (
    f"当前会话来源：{source}，模型：{model}。"
    "项目要求：修改 Go 代码后运行 gofmt 与 go build。"
)

if source == "compact":
    context += " 压缩后请保留未完成 TODO、关键文件路径和失败测试原因。"

print(json.dumps({
    "hookSpecificOutput": {
        "hookEventName": "SessionStart",
        "additionalContext": context
    }
}))
```

行为：
- 普通文本 stdout 或 JSON `additionalContext` 都会作为会话级上下文缓存，并从后续模型请求开始注入。
- 启动（`startup`）、切换/恢复（`resume`）、新建/清空（`clear`）、压缩后（`compact`）触发。
- 脚本失败只记录告警，不阻断会话。

### 6. SessionEnd

配置：

```json
{
  "event": "SessionEnd",
  "command": "python3",
  "args": ["/path/hooks/session_end.py"]
}
```

`session_end.py`：

```python
#!/usr/bin/env python3
import json
import os
import sys
import time

data = json.load(sys.stdin)
line = f"{time.time()} session={data.get('session_id')} reason={data.get('reason')}\n"

os.makedirs(os.path.expanduser("~/.desktop-agent"), exist_ok=True)
with open(os.path.expanduser("~/.desktop-agent/hook-session.log"), "a", encoding="utf-8") as f:
    f.write(line)
```

行为：
- 仅用于副作用（写日志、清理临时文件等），stdout 不会作为决策。
- 触发场景包括切换会话、新建会话替换旧会话、删除当前会话、关闭应用退出、定时任务执行结束。
- 脚本失败只记录告警，不阻断操作。

### 7. PreCompact

配置：

```json
{
  "event": "PreCompact",
  "command": "python3",
  "args": ["/path/hooks/pre_compact.py"],
  "matcher": "manual|auto"
}
```

`pre_compact.py`：

```python
#!/usr/bin/env python3
import json
import os
import sys

data = json.load(sys.stdin)
trigger = data.get("trigger", "")  # manual / auto

if trigger == "auto" and os.environ.get("NO_COMPACT") == "1":
    print(json.dumps({
        "decision": "block",
        "reason": "当前环境禁止自动压缩"
    }))
else:
    # 普通文本 stdout 会作为追加给摘要模型的指示
    print("摘要必须保留：未完成 TODO、关键文件路径、最近失败测试及原因。")
```

阻止手动压缩也可以：

```python
print(json.dumps({"decision": "block", "reason": "手动压缩前请先确认"}))
```

行为：
- 可通过 `decision: "block"` / `deny`、`hookSpecificOutput.permissionDecision: "deny"`、退出码 2 阻止本次压缩。
- `continue` 字段在 `PreCompact` 中不用于阻止；请使用上面列出的阻止方式。
- 普通文本 stdout 或 JSON `additionalContext` 会作为附加指示传给摘要模型。
- 自动压缩被阻止时跳过 L4 完整摘要（L3/L1/L2 轻量裁剪仍会执行），阻止原因会注入上下文；应急压缩被阻止时会终止本轮并记录原因；手动 `compact` 被阻止时返回拒绝的工具结果。
- 脚本失败默认 fail-closed 阻止压缩，配置 `onFailure: "allow"` 后放行并告警。

### 8. SubagentStop

配置：

```json
{
  "event": "SubagentStop",
  "command": "python3",
  "args": ["/path/hooks/subagent_stop.py"],
  "matcher": "subagent"
}
```

`subagent_stop.py`：

```python
#!/usr/bin/env python3
import json
import sys

data = json.load(sys.stdin)

if data.get("stop_hook_active"):
    sys.exit(0)

msg = data.get("last_assistant_message", "")

if "修改的文件" not in msg:
    print("请补充说明修改了哪些文件、运行了哪些测试以及结果。")
```

行为：
- 子代理正常给出最终答复时触发，非空反馈会让子代理带着反馈继续运行（最多 3 次）。
- 第二次及以后触发时 `stop_hook_active` 为 `true`。
- 子代理异常、取消、撞轮数上限时也会触发一次用于观察，但此时反馈不会让子代理继续（只记录告警）。
- JSON `additionalContext` / `decision: "block"` + `reason` 同样可作为继续反馈。
- 脚本失败默认按 fail-closed 转成继续反馈，仍受 3 次上限保护；可选 `onFailure: "allow"`。

---

## 执行顺序、安全与失败策略

### 内置 hook 始终在先

- `PreToolUse`：内置权限审批/硬拒绝/越界检查 → 调用日志 → 用户脚本。脚本 `allow` 不能覆盖内置拒绝；`updatedInput` 会重新执行内置权限校验。
- `UserPromptSubmit`：内置敏感词拦截 → 上下文观察 → 用户脚本。命中的敏感词拦截会直接返回，脚本不会执行。
- `PostToolUse`：内置大输出观察 → 用户脚本。脚本不能修改内置安全 hook 的结果。
- 主 Agent 与 cron/子代理共享同一套基础安全 hook；cron 及其派生的子代理标记为无人值守，需要审批的操作会被安全拒绝，不会弹出 UI。主 Agent 派生的子代理共享主 Agent 的 hooks 与审批通道。

### 失败策略

- 默认 `onFailure: "block"`：脚本启动失败、普通非零退出、超时、取消均按拦截/反馈处理（fail-closed）。
- `onFailure: "allow"`：上述失败放行并记录告警；但退出码 `2` 仍始终拦截。
- 观察类事件（`PostToolUse`、`SessionStart`、`SessionEnd`）不会阻断主流程；`PostToolUse` 默认把失败转成反馈附加在工具结果旁。
- `SessionEnd` 与 `PostToolUse` 的多个匹配脚本并发执行；`PostToolUse` 结果按配置顺序合并，后配置的替换输出生效。
- `SessionStart`、`Stop`、`SubagentStop` 按配置顺序执行并合并全部输出/反馈。
- `UserPromptSubmit`、`PreToolUse`、`PreCompact` 按配置顺序执行，遇到首个拦截/阻止即短路。

### 安全注意

- 脚本以当前用户权限运行，可以读取文件与环境；请只配置可信脚本。
- stdin 可能包含用户输入、工具参数与工具输出（可能含敏感信息）；不要在脚本里把敏感内容打印到 stdout，除非确实要注入模型。
- 调试信息请写到 stderr 或文件；stdout 是协议通道，多余输出会影响判定。
- 避免长时间阻塞的脚本：默认超时 10 秒，过长的同步 hook 会拖慢回合/压缩/会话切换。
- 并发执行的 `PostToolUse` 脚本之间不要依赖彼此的执行顺序。

---

## 生命周期触发时机

### SessionStart

| 场景 | source |
| --- | --- |
| 应用启动创建 Agent / cron 任务创建 Agent | `startup` |
| 新建会话（清空） | `clear` |
| 切换到已有会话 / 删除当前会话后切到最近会话 | `resume` |
| 上下文压缩完成（自动 L4、应急压缩、手动 `compact`）后 | `compact` |

上下文的缓存与清理：`SessionStart` 的上下文保存在当前会话上；切换/新建/结束会话时清空，不再带回旧会话。

### SessionEnd

| 场景 | reason |
| --- | --- |
| 新建会话替换旧会话 | `clear` |
| 切换会话、删除当前会话、定时任务结束 | `other` |
| 关闭应用退出（主会话） | `prompt_input_exit` |

### PreCompact

- 自动 L4 摘要前：`trigger = "auto"`。
- Prompt 超长触发应急压缩前：`trigger = "auto"`。
- 模型调用 `compact` 工具前：`trigger = "manual"`。

### Stop 与 SubagentStop 的继续上限

- `Stop`：最多要求模型继续 3 次；每次继续时 `stop_hook_active` 为 `true`。
- `SubagentStop`：正常结束时最多要求子代理继续 3 次；子代理总轮数上限仍受其配置约束（默认 30 轮，默认或具名子代理均可覆盖）。

---

## 常见问题与排查

**Q：为什么脚本没有被执行？**

- 检查 `event` 拼写是否能被规范化（`pre_tool_use`、`PreToolUse` 均可）。
- 检查 `matcher` 是否命中目标字段：工具事件匹配工具名而不是参数；`PreCompact` 匹配 `trigger`；`SessionStart` 匹配 `source`。
- `config.json` 是手工编辑时需重启；通过 API 保存后才热生效。
- 非法条目在加载时会被跳过并记录告警，查看日志中的 `config: invalid hook ignored`。

**Q：脚本打印了 JSON，为什么仍被当成普通文本拦截/反馈？**

- 确认 stdout 只输出一个合法 JSON 对象，且没有其他调试打印、日志行或换行干扰。
- `{` 开头但 JSON 解析失败会按普通文本处理。
- 普通文本在 `UserPromptSubmit` / `PreToolUse` 中代表拦截原因，不是附加上下文。

**Q：如何本地手动测试脚本？**

从 stdin 喂一个模拟载荷：

```sh
echo '{"event":"PreToolUse","hook_event_name":"PreToolUse","tool_name":"bash","tool":"bash","tool_input":{"command":"git push --force"},"input":{"command":"git push --force"}}' \
  | python3 /path/hooks/pre_tool.py
echo "exit=$?"
```

**Q：为什么错误信息里有 `hook script timed out` / `failed to start`？**

- 检查 `command` 是否可执行、路径是否正确、解释器是否在 PATH 中。
- 检查脚本是否超过 `timeoutSeconds`。
- 默认 fail-closed 会把这些失败当成拦截；不重要的观察脚本可设置 `"onFailure": "allow"`。

**Q：为什么 `updatedInput` 被拒绝？**

- 改写后的参数仍会重新经过内置权限/硬拒绝校验；如果改写后的命令触发硬拒绝或需要审批但无人响应，会被拒绝。
- 运行时未注册内置校验器时也会拒绝。
- 确认 `updatedInput` 是 JSON 对象，而不是字符串。

**Q：`PostToolUse` 返回 `decision: "block"` 为什么没有阻止工具？**

- 工具已经执行完成，`PostToolUse` 不阻断执行；`block` 的 `reason` 会作为反馈附加在工具结果旁供模型处理。

**Q：`PreCompact` 的 `continue: false` 为什么没有阻止压缩？**

- `PreCompact` 的阻止方式是 `decision: "block"` / `deny`、`hookSpecificOutput.permissionDecision: "deny"` 或退出码 2；`continue` 字段在该事件中不生效。

**Q：如何禁止 hook 把敏感环境变量传给脚本？**

- 宿主敏感环境变量默认经 `safeenv` 过滤，不会继承给脚本；但脚本仍以自己的文件权限运行，请勿在脚本中泄露数据。
