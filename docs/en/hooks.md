# User Script Hooks Guide

> [简体中文](../hooks.md) | **English** · Back to [README](../../README.en.md)

This document explains how to extend desktop-agent's event handling through the `hooks` list in `config.json` (or in settings under "Tools & services → Script Hooks"): run external commands at fixed lifecycle points to block, rewrite arguments, replace tool output, inject additional context and record sessions.

> Built-in safety/observation hooks (permission hard-deny and approval, sensitive-word blocking, invocation logging, large-output warnings) are always registered and always run before user scripts; user scripts cannot bypass them.

## Table of contents

1. [Quick start](#quick-start)
2. [Configuration](#configuration)
3. [Event reference](#event-reference)
4. [Input protocol: stdin JSON](#input-protocol-stdin-json)
5. [Output protocol: stdout and exit codes](#output-protocol-stdout-and-exit-codes)
6. [Additional context and tool output rewriting](#additional-context-and-tool-output-rewriting)
7. [Full examples for each event](#full-examples-for-each-event)
8. [Execution order, safety and failure policy](#execution-order-safety-and-failure-policy)
9. [Lifecycle trigger timing](#lifecycle-trigger-timing)
10. [FAQ and troubleshooting](#faq-and-troubleshooting)

---

## Quick start

Add a `hooks` array to `config.json` (optional, disabled when absent):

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

The corresponding `/path/hooks/pre_tool.py`:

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
        "reason": "force push is not allowed"
    }))
```

Behavior: before the model calls `bash` to run `git push --force`, the script receives the JSON payload and returns a block decision; the tool does not execute and the block reason is returned to the model as the tool result.

The script can also be executed directly via its absolute path `/path/hooks/pre_tool.py` (requires executable permission and a shebang):

```json
{
  "event": "PreToolUse",
  "command": "/path/hooks/pre_tool.py"
}
```

Add/edit/delete in settings ("Tools & services → Script Hooks"; saved immediately, no restart needed). After editing `config.json` by hand, restart the app to apply; saving through `System.SetScriptHooks` takes effect on the next event trigger.

---

## Configuration

`hooks` is an **ordered list**; each entry has the following fields:

| Field | Required | Description |
| --- | --- | --- |
| `event` | Yes | Event name, see [Event reference](#event-reference). Case, hyphens and underscores are insensitive; e.g. `pre_tool_use` and `PreToolUse` are both valid. |
| `command` | Yes | Executable path or command; with `shell: true` it is a shell command string. Must not be empty. |
| `args` | No | Arguments passed to the executable; with `shell: true` each is quoted and appended after `command`. |
| `matcher` | No | Tool-name list or regex filter. Empty or `*` matches everything; simple tool-name lists and complex regex rules are described below; the target field depends on the event, see the table. |
| `shell` | No | Whether to run through the system shell, default `false`. |
| `onFailure` | No | Failure policy: `block` (default, fail-closed) or `allow` (fail-open with a warning). |
| `timeoutSeconds` | No | Per-script timeout in seconds. Absent or `=0` uses the default 10 seconds; negative values are invalid and rejected; max 300 seconds, larger values are clamped to 300. |

### matcher target fields

| Event | Matched field | Common value examples |
| --- | --- | --- |
| `PreToolUse` / `PostToolUse` | Tool name (`tool` / `tool_name`) | `^bash$`, `bash\|write_file`, `mcp__.*` |
| `SessionStart` | `source` | `startup\|resume`, `compact` |
| `SessionEnd` | `reason` | `clear\|prompt_input_exit` |
| `PreCompact` | `trigger` | `manual`, `auto`, `manual\|auto` |
| `SubagentStop` | `agent_type` | `subagent` |
| `UserPromptSubmit` / `Stop` | No matched field; matcher is ignored | — |

Matching rules fall into three kinds:

- Empty or `*`: matches everything.
- **Simple tool-name list** (items without regex metacharacters separated by `,` or `|`, whitespace allowed, e.g. `"Edit, Write"`, `"Bash | Read"`, `"bash|write_file"`): each item first gets Claude tool-name alias mapping (`Bash`→`bash`, `Read`→`read_file`, `Edit`→`edit_file`, `Write`→`write_file`, `Glob`→`glob`, `Grep`→`grep`, etc.; native tool names and `mcp__...` names are kept as-is), then is **matched exactly** against the target field (so `bash` does not accidentally match `bash_extra`). `"Edit, Write"` therefore matches `edit_file` or `write_file`.
- **Complex regular expression** (contains metacharacters such as `.` `*` `+` `?` `(` `)` `[` `]` `^` `$` `\`, e.g. `mcp__.*`, `^bash$`): matches the target field with a Go RE2 regex; compiled results are cached with a capacity cap to avoid recompiling on every tool call.

Invalid regexes are rejected when saving/loading config; invalid entries are skipped with a warning on load. At runtime, a hand-crafted invalid matcher is treated as "match everything", so validation scripts are never silently skipped.

### shell mode

With the default `shell: false`, the process is launched directly by `argv` without a shell and `args` are passed verbatim:

```json
{
  "event": "PreToolUse",
  "command": "python3",
  "args": ["/path/hooks/check.py", "--flag", "a b"],
  "matcher": "bash"
}
```

Here `|`, `>`, `&&`, `$HOME` and wildcards are not interpreted by a shell. Set `shell: true` when you need pipes, redirection, variables or conditionals:

```json
{
  "event": "PostToolUse",
  "command": "jq -r '.output' > /tmp/last-output.txt; echo 'recorded'",
  "shell": true
}
```

- Linux/macOS run through `sh -c`; Windows runs through `cmd.exe /d /v:off /s /c` (AutoRun and delayed expansion disabled so `!` is not expanded).
- When `args` is also configured, each argument is quoted and appended to the end of the command string; `command` itself keeps shell semantics (may contain pipes, redirection, variables, etc.).
  - On Windows, `args` are first double-quoted and backslash/quote-escaped per MSVCRT rules, then caret-escaped for cmd, so spaces, quotes, backslashes and `& | < > ( ) ^` are all passed to the child process verbatim.
  - Due to `cmd.exe` limitations, `args` on Windows must not contain `%` (it expands `%VAR%` even inside double quotes and cannot be safely escaped) or newline, carriage return or NUL; such configs are rejected on save/load and at execution. Put variables into `command` or use `shell: false` instead.
- Shell mode brings command-injection and platform-difference risks; when arguments may contain spaces/quotes, prefer the default mode or explicitly invoke an interpreter script.

### Script runtime environment

- **Working directory**: tool events prefer the tool call's working directory, otherwise the current workspace; other events use the current workspace.
- **stdin**: a single JSON object, see [Input protocol](#input-protocol-stdin-json).
- **Environment variables**: inherits the environment filtered by `safeenv` (host sensitive variables are not passed), plus `DESKTOP_AGENT_HOOK_EVENT=<event name>`.
- **Output buffering**: stdout and stderr each keep at most the last 64KB, preventing script output from filling memory.
- **PostToolUse output truncation**: the `output` / `tool_response` passed to the script is truncated when over 1MB, with `outputTruncated: true` set.
- **Timeout and cancellation**: exceeding `timeoutSeconds`, a cancelled turn or app shutdown terminates the script process; `cmd.WaitDelay` prevents grandchild processes from holding pipes open and blocking forever.

### Config loading and validation

- When loading `config.json`: invalid entries (unknown event, empty command, illegal matcher, unknown `onFailure`, negative timeout, etc.) are skipped with a warning and do not affect app startup.
- When saving in settings ("Tools & services → Script Hooks") or calling `System.SetScriptHooks`: invalid entries return an error immediately without changing the current config or writing to disk.
- Saving an empty list removes the `hooks` field from config.
- The config snapshot is read live on each event trigger, so saving requires no rebuild of HookSystem.

---

## Event reference

8 events are supported:

| Event | Purpose | Can block | Plain-text stdout semantics | Can inject `additionalContext` |
| --- | --- | --- | --- | --- |
| `UserPromptSubmit` | After user input is submitted, before it is sent to the model | Yes (block input) | Block reason | Yes (JSON required) |
| `PreToolUse` | Before tool execution | Yes (deny/rewrite call) | Block reason | Yes (JSON) |
| `PostToolUse` | After tool execution | No | Attached to the model as feedback | Yes (JSON) |
| `Stop` | After the model gives its final text, before wrapping up | Yes (require the turn to continue) | Continuation feedback | Yes (JSON) |
| `SessionStart` | After session start/resume/new/switch/compaction | No | Injected as session context | Yes (JSON) |
| `SessionEnd` | On session end/switch/exit | No | Ignored | No |
| `PreCompact` | Before context compaction | Yes (prevent this compaction) | Appended summary instructions | Yes (JSON) |
| `SubagentStop` | When a subagent ends | Yes (require the subagent to continue, on normal end) | Continuation feedback | Yes (JSON) |

---

## Input protocol: stdin JSON

The script reads one JSON object from stdin. Common fields and mainstream product aliases are emitted together:

| Field | Alias | Events | Description |
| --- | --- | --- | --- |
| `event` | `hook_event_name` | All | Event name in canonical case, e.g. `PreToolUse`. |
| `session_id` | — | All | Current session ID; may be empty when no session is bound. |
| `cwd` | — | All | Current working directory or this tool call's directory. |
| `prompt` | — | `UserPromptSubmit` | User input text. |
| `tool` | `tool_name` | `PreToolUse` / `PostToolUse` | Tool name. |
| `toolCallId` | `tool_use_id` | `PreToolUse` / `PostToolUse` | Tool call ID. |
| `input` | `tool_input` | `PreToolUse` / `PostToolUse` | Tool argument object. |
| `output` | `tool_response` | `PostToolUse` | Tool result text (truncated above 1MB). |
| `outputTruncated` | — | `PostToolUse` | Whether the output passed to the script was truncated. |
| `last_assistant_message` | — | `Stop` / `SubagentStop` | Last assistant text from the model/subagent. |
| `stop_hook_active` | — | `Stop` / `SubagentStop` | Whether this is a re-trigger caused by the corresponding Stop hook requiring continuation. |
| `source` | — | `SessionStart` | `startup` / `resume` / `clear` / `compact`. |
| `model` | — | `SessionStart` | Current model name. |
| `reason` | — | `SessionEnd` | `clear` / `prompt_input_exit` / `other`, etc. |
| `trigger` | — | `PreCompact` | `manual` / `auto`. |
| `custom_instructions` | — | `PreCompact` | Custom compaction instructions (currently usually an empty string / omitted). |
| `agent_id` | — | `SubagentStop` | Subagent run ID, e.g. `sub-1`. |
| `agent_type` | — | `SubagentStop` | Subagent type, currently always `subagent`. |

Optional fields with empty values are omitted via `omitempty`. Scripts should always read fields defensively.

---

## Output protocol: stdout and exit codes

### Exit code rules

| Exit situation | Semantics |
| --- | --- |
| Exit code `0` | Normal return; stdout is then parsed. |
| Exit code `2` | **Always blocks** (even with `onFailure: "allow"` configured). Prefers the JSON reason, then stderr, then plain-text stdout. |
| Other non-zero exit, start failure, timeout, cancel | Handled per `onFailure`: default `block` (fail-closed, turned into block/feedback); `allow` lets it pass and logs a warning. |

What "blocking" means differs per event:

- `UserPromptSubmit`: rejects this input; it is not sent to the model.
- `PreToolUse`: rejects this tool call; the reason is returned to the model as the tool result.
- `PreCompact`: skips this compaction; the reason is fed back to the model/caller.
- `Stop` / `SubagentStop`: non-zero exit or text feedback requests continuation (guarded by a 3-time limit).
- `PostToolUse`: does not block the tool; failures/text are turned into attached feedback (tool output unchanged).
- `SessionStart` / `SessionEnd`: only logs a warning, never blocks the session.

### stdout parsing with exit code 0

1. **stdout is empty (whitespace only)**: pass.
2. **Plain text (not starting with `{`)**:
   - `UserPromptSubmit` / `PreToolUse`: block reason;
   - `PreCompact`: instructions appended for the summary model;
   - `SessionStart`: session context text;
   - `PostToolUse` / `Stop` / `SubagentStop`: feedback for the model;
   - `SessionEnd`: ignored.
3. **JSON object**: parse decisions by field.

> Note: if you want to return `additionalContext`, you must output valid JSON. Plain text is not automatically treated as context; its semantics are listed above.

### JSON output fields

Top-level fields:

```json
{
  "decision": "block",
  "reason": "optional reason",
  "continue": false,
  "stopReason": "stop reason when continue=false",
  "additionalContext": "additional context",
  "additional_context": "additional context (underscore alias)",
  "updatedInput": {"command": "echo safe"},
  "updatedToolOutput": "replacement tool output",
  "updatedOutput": "replacement tool output (alias)",
  "updatedMCPToolOutput": "replacement tool output (alias)",
  "hookSpecificOutput": {
    "hookEventName": "PostToolUse",
    "permissionDecision": "allow",
    "permissionDecisionReason": "optional reason",
    "additionalContext": "additional context",
    "additional_context": "additional context (underscore alias)",
    "updatedInput": {"command": "echo safe"},
    "updatedToolOutput": "replacement tool output",
    "updatedOutput": "replacement tool output (alias)",
    "updatedMCPToolOutput": "replacement tool output (alias)"
  }
}
```

Decision rules:

- `hookSpecificOutput.permissionDecision` takes precedence over top-level `decision`:
  - `deny`: block; reason from `permissionDecisionReason` → top-level `reason` → default text;
  - `ask`: there is currently no script-level UI prompt channel, so the safe default is to **treat it as denied** and explain it is unsupported;
  - `allow`: pass (does not bypass built-in security checks that already ran).
- Top-level `decision`:
  - `block` / `deny`: block; reason from `reason` or default text;
  - `approve` / `allow`: pass.
- `continue: false`: block; reason from `stopReason` → `reason` → default text.
- `additionalContext` / `additional_context` (alias): supported both at top level and in `hookSpecificOutput`; when present in several places all are collected, deduplicated and ordered.
- `updatedInput`: supported at top level and in `hookSpecificOutput`, the latter winning.
- `updatedToolOutput` / `updatedOutput` / `updatedMCPToolOutput`: supported at top level and in `hookSpecificOutput`, taking the first available value in the order `hookSpecificOutput.updatedToolOutput` → `updatedOutput` → `updatedMCPToolOutput` → top-level `updatedToolOutput` → `updatedOutput` → `updatedMCPToolOutput`; non-string values are serialized to a JSON string.

Note: output that starts with `{` but fails JSON parsing is treated as plain text (preserving fail-closed semantics).

---

## Additional context and tool output rewriting

### How additionalContext is injected

Sources of context:

- `SessionStart`: session-level context, cached until the current session switches/ends; injected into subsequent model requests once triggered.
- `UserPromptSubmit`: current-turn context, injected with this turn's request.
- `PreToolUse`: attached next to this tool result.
- `PostToolUse`: attached next to this tool result.
- `Stop` / `SubagentStop`: delivered to the model as part of continuation feedback.
- `PreCompact`: appended instructions to the summary model (not chat context).

Format and limits:

- Context is wrapped as `<system-reminder>...</system-reminder>` and becomes part of the model input; it is not stored as a normal UI chat message.
- Nested `<system-reminder>` / `</system-reminder>` tags inside the text are escaped to `&lt;system-reminder>` etc., preventing premature closing of the tag.
- A single context injection is capped at 10000 characters in total; excess is truncated with `[hook context truncated]` appended, and later context is not appended.
- Request-level context (`SessionStart` / `UserPromptSubmit` / `PreCompact` block reasons) is prepended before the last user message and not written to persisted history.

### PostToolUse output replacement

- `updatedToolOutput` / `updatedOutput` / `updatedMCPToolOutput` replaces the tool result itself, **before** large-output offloading (`PersistLargeOutput`) and final ToolMessage generation.
- Replacement and context apply to tool calls from both the main Agent and subagents.
- Multiple matching `PostToolUse` scripts run concurrently; replacement output is merged in config order, the script configured later wins; attached context and feedback accumulate in config order.
- `decision: "block"` + `reason` does not discard tool output; `reason` is attached as feedback next to the tool result.
- Script failures become feedback warnings by default (`hook script failed: ...`) without discarding the original tool result; with `onFailure: "allow"` they are only logged.

### PreToolUse argument rewriting

- When a script returns `updatedInput`, the Agent re-serializes the rewritten arguments and executes the tool.
- Rewritten arguments first go through the built-in permission/hard-deny checks again; if those fail, the call is rejected.
- When no built-in validator is configured, `updatedInput` is rejected (`hook updatedInput rejected: no input validator configured`) to avoid bypassing safety checks.
- `additionalContext` is attached next to this tool result, whether the tool succeeds or returns an error output.

---

## Full examples for each event

All examples are Python 3 and configured to run with `python3`; replace script paths for real use. Every script must read JSON from `sys.stdin`.

### 1. UserPromptSubmit

Config:

```json
{
  "event": "UserPromptSubmit",
  "command": "python3",
  "args": ["/path/hooks/user_prompt.py"]
}
```

`user_prompt.py`:

```python
#!/usr/bin/env python3
import json
import sys

data = json.load(sys.stdin)
prompt = data.get("prompt", "")

if "force push" in prompt:
    print(json.dumps({"decision": "block", "reason": "direct force push is not allowed"}))
else:
    print(json.dumps({
        "hookSpecificOutput": {
            "hookEventName": "UserPromptSubmit",
            "additionalContext": "Repository rule: always run gofmt and go build before committing."
        }
    }))
```

Behavior:
- When blocked, the input is not sent to the model nor stored; the reason is shown to the user.
- When passed, `additionalContext` only enters the model request and is not shown as a chat message.
- Built-in sensitive-word blocking runs before scripts; on a match the script does not run.

### 2. PreToolUse

Config:

```json
{
  "event": "PreToolUse",
  "command": "python3",
  "args": ["/path/hooks/pre_tool.py"],
  "matcher": "bash|write_file"
}
```

`pre_tool.py`:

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
                "permissionDecisionReason": "force push is not allowed"
            }
        }))
    elif "cat README.md" in cmd:
        print(json.dumps({
            "hookSpecificOutput": {
                "hookEventName": "PreToolUse",
                "permissionDecision": "allow",
                "updatedInput": {"command": "sed -n '1,120p' README.md"},
                "additionalContext": "Rewrote cat to page through README"
            }
        }))
```

Behavior:
- `deny` / `block` / plain text / exit code 2 all reject this tool call.
- `allow` only means the script layer does not block; built-in permission hooks still run first.
- After `updatedInput` rewrites arguments, built-in permission/hard-deny checks run again.
- `tool_input` / `input` contain the original tool argument object; `tool` / `tool_name` is the tool name.

### 3. PostToolUse

Config:

```json
{
  "event": "PostToolUse",
  "command": "python3",
  "args": ["/path/hooks/post_tool.py"],
  "matcher": "bash"
}
```

`post_tool.py`:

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
            "additionalContext": "Test failure detected; fix it before continuing.",
            "updatedToolOutput": output + "\n[hook] marked as failed output"
        }
    }))
```

Behavior:
- The `output` / `tool_response` seen by the script is already 1MB-truncated and flagged.
- `updatedToolOutput` replaces the final tool result; `additionalContext` is attached as `<system-reminder>`.
- Multiple matching scripts run concurrently and merge results in config order.
- `decision: "block"` + `reason` is only attached as feedback and does not discard tool output.

### 4. Stop

Config:

```json
{
  "event": "Stop",
  "command": "python3",
  "args": ["/path/hooks/stop.py"]
}
```

`stop.py`:

```python
#!/usr/bin/env python3
import json
import sys

data = json.load(sys.stdin)

# Avoid loops when already continued once due to the Stop hook (the Agent also caps at 3)
if data.get("stop_hook_active"):
    sys.exit(0)

msg = data.get("last_assistant_message", "")

if "tests passed" not in msg and "no tests needed" not in msg:
    print(json.dumps({
        "decision": "block",
        "reason": "Run the tests before finishing and report the results."
    }))
```

Behavior:
- Fires when the model gives its final text and there is no pending todo reminder.
- On non-empty feedback, the Agent appends a user message `Stop hook feedback: <feedback>` and continues the turn, at most 3 times.
- From the second trigger onward, `stop_hook_active` is `true`.

### 5. SessionStart

Config:

```json
{
  "event": "SessionStart",
  "command": "python3",
  "args": ["/path/hooks/session_start.py"]
}
```

`session_start.py`:

```python
#!/usr/bin/env python3
import json
import sys

data = json.load(sys.stdin)
source = data.get("source", "")   # startup / resume / clear / compact
model = data.get("model", "")

context = (
    f"Session source: {source}, model: {model}. "
    "Project rule: run gofmt and go build after editing Go code."
)

if source == "compact":
    context += " After compaction, keep unfinished TODOs, key file paths and failing test reasons."

print(json.dumps({
    "hookSpecificOutput": {
        "hookEventName": "SessionStart",
        "additionalContext": context
    }
}))
```

Behavior:
- Plain-text stdout or JSON `additionalContext` is cached as session-level context and injected starting from subsequent model requests.
- Fires on startup (`startup`), switch/resume (`resume`), new/clear (`clear`) and after compaction (`compact`).
- Script failures only log a warning and never block the session.

### 6. SessionEnd

Config:

```json
{
  "event": "SessionEnd",
  "command": "python3",
  "args": ["/path/hooks/session_end.py"]
}
```

`session_end.py`:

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

Behavior:
- For side effects only (logging, temp file cleanup, etc.); stdout is never treated as a decision.
- Triggered by switching sessions, creating a new session replacing the old one, deleting the current session, closing the app and the end of a scheduled-task run.
- Script failures only log a warning and never block the operation.

### 7. PreCompact

Config:

```json
{
  "event": "PreCompact",
  "command": "python3",
  "args": ["/path/hooks/pre_compact.py"],
  "matcher": "manual|auto"
}
```

`pre_compact.py`:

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
        "reason": "automatic compaction is disabled in this environment"
    }))
else:
    # Plain-text stdout is appended as instructions for the summary model
    print("The summary must keep: unfinished TODOs, key file paths, recent failing tests and reasons.")
```

Blocking manual compaction works the same way:

```python
print(json.dumps({"decision": "block", "reason": "Confirm before manual compaction"}))
```

Behavior:
- This compaction can be prevented by `decision: "block"` / `deny`, `hookSpecificOutput.permissionDecision: "deny"`, or exit code 2.
- The `continue` field does not block in `PreCompact`; use the blocking forms listed above.
- Plain-text stdout or JSON `additionalContext` is passed to the summary model as appended instructions.
- When automatic compaction is blocked, the L4 full summary is skipped (lightweight L3/L1/L2 trimming still runs) and the block reason is injected into context; when emergency compaction is blocked the turn ends and the reason is logged; when a manual `compact` is blocked the tool returns a rejection result.
- Script failure is fail-closed by default and blocks compaction; with `onFailure: "allow"` it passes with a warning.

### 8. SubagentStop

Config:

```json
{
  "event": "SubagentStop",
  "command": "python3",
  "args": ["/path/hooks/subagent_stop.py"],
  "matcher": "subagent"
}
```

`subagent_stop.py`:

```python
#!/usr/bin/env python3
import json
import sys

data = json.load(sys.stdin)

if data.get("stop_hook_active"):
    sys.exit(0)

msg = data.get("last_assistant_message", "")

if "modified files" not in msg:
    print("Please list which files you modified, which tests you ran and the results.")
```

Behavior:
- Fires when the subagent gives its final answer normally; non-empty feedback makes the subagent continue with that feedback (at most 3 times).
- From the second trigger onward, `stop_hook_active` is `true`.
- Also fires once for observation when the subagent errors, is cancelled or hits its turn limit, but then feedback does not make it continue (only a warning is logged).
- JSON `additionalContext` / `decision: "block"` + `reason` also work as continuation feedback.
- Script failure is fail-closed by default and turned into continuation feedback, still capped at 3 times; `onFailure: "allow"` is optional.

---

## Execution order, safety and failure policy

### Built-in hooks always run first

- `PreToolUse`: built-in permission approval/hard-deny/out-of-workspace checks → invocation logging → user scripts. A script's `allow` cannot override a built-in deny; `updatedInput` re-runs built-in permission checks.
- `UserPromptSubmit`: built-in sensitive-word blocking → context observation → user scripts. A sensitive-word match returns immediately and scripts do not run.
- `PostToolUse`: built-in large-output observation → user scripts. Scripts cannot change the results of built-in safety hooks.
- The main Agent and cron/subagents share the same base safety hooks; cron and its subagents are marked unattended, so operations needing approval are safely rejected without a UI prompt. Subagents spawned by the main Agent share the main Agent's hooks and approval channel.

### Failure policy

- Default `onFailure: "block"`: script start failure, ordinary non-zero exit, timeout and cancel are all handled as block/feedback (fail-closed).
- `onFailure: "allow"`: the above failures pass with a warning; exit code `2` still always blocks.
- Observation events (`PostToolUse`, `SessionStart`, `SessionEnd`) never block the main flow; `PostToolUse` turns failures into attached feedback next to the tool result by default.
- Multiple matching scripts for `SessionEnd` and `PostToolUse` run concurrently; `PostToolUse` results merge in config order and the later replacement output wins.
- `SessionStart`, `Stop`, `SubagentStop` run in config order and merge all output/feedback.
- `UserPromptSubmit`, `PreToolUse`, `PreCompact` run in config order and short-circuit on the first block/prevent.

### Safety notes

- Scripts run with the current user's permissions and can read files and the environment; only configure trusted scripts.
- stdin may contain user input, tool arguments and tool output (possibly sensitive); do not print sensitive content to stdout unless you really intend to inject it into the model.
- Write debugging output to stderr or a file; stdout is the protocol channel and extra output affects decisions.
- Avoid long-blocking scripts: the default timeout is 10 seconds, and slow synchronous hooks delay turns/compaction/session switching.
- Concurrent `PostToolUse` scripts must not depend on each other's execution order.

---

## Lifecycle trigger timing

### SessionStart

| Scenario | source |
| --- | --- |
| App startup creating an Agent / cron task creating an Agent | `startup` |
| New session (clear) | `clear` |
| Switching to an existing session / switching to the most recent session after deleting the current one | `resume` |
| After context compaction completes (automatic L4, emergency compaction, manual `compact`) | `compact` |

Context caching and clearing: `SessionStart` context is kept on the current session; it is cleared when switching/new/ending sessions and never carried over from an old session.

### SessionEnd

| Scenario | reason |
| --- | --- |
| New session replacing the old one | `clear` |
| Switching sessions, deleting the current session, scheduled task ending | `other` |
| Closing the app (main session) | `prompt_input_exit` |

### PreCompact

- Before automatic L4 summarization: `trigger = "auto"`.
- Before emergency compaction when the prompt is too long: `trigger = "auto"`.
- Before the model calls the `compact` tool: `trigger = "manual"`.

### Continuation limits for Stop and SubagentStop

- `Stop`: requires the model to continue at most 3 times; `stop_hook_active` is `true` on each continuation.
- `SubagentStop`: requires the subagent to continue at most 3 times on normal end; the subagent's total turn limit is still governed by its config (default 30 turns, overridable for both default and named subagents).

---

## FAQ and troubleshooting

**Q: Why didn't my script run?**

- Check that the `event` spelling canonicalizes (`pre_tool_use` and `PreToolUse` both work).
- Check that `matcher` hits the target field: tool events match the tool name, not arguments; `PreCompact` matches `trigger`; `SessionStart` matches `source`.
- `config.json` edited by hand needs a restart; saving through the API applies hot.
- Invalid entries are skipped on load with a warning; look for `config: invalid hook ignored` in the logs.

**Q: My script printed JSON, why is it still treated as plain-text block/feedback?**

- Make sure stdout contains exactly one valid JSON object, with no other debug prints, log lines or newlines interfering.
- Output starting with `{` that fails JSON parsing is treated as plain text.
- Plain text in `UserPromptSubmit` / `PreToolUse` means the block reason, not additional context.

**Q: How do I test a script locally?**

Feed a simulated payload on stdin:

```sh
echo '{"event":"PreToolUse","hook_event_name":"PreToolUse","tool_name":"bash","tool":"bash","tool_input":{"command":"git push --force"},"input":{"command":"git push --force"}}' \
  | python3 /path/hooks/pre_tool.py
echo "exit=$?"
```

**Q: Why do errors mention `hook script timed out` / `failed to start`?**

- Check that `command` is executable, the path is correct and the interpreter is on PATH.
- Check whether the script exceeds `timeoutSeconds`.
- The default fail-closed policy treats these failures as blocks; for non-critical observation scripts set `"onFailure": "allow"`.

**Q: Why was `updatedInput` rejected?**

- Rewritten arguments still go through the built-in permission/hard-deny checks; if the rewritten command triggers a hard deny or needs approval with nobody to respond, it is rejected.
- It is also rejected when no built-in validator is registered at runtime.
- Make sure `updatedInput` is a JSON object, not a string.

**Q: Why didn't `PostToolUse` returning `decision: "block"` stop the tool?**

- The tool has already finished; `PostToolUse` does not block execution. The `block` `reason` is attached as feedback next to the tool result for the model.

**Q: Why didn't `continue: false` in `PreCompact` stop compaction?**

- `PreCompact` is blocked via `decision: "block"` / `deny`, `hookSpecificOutput.permissionDecision: "deny"` or exit code 2; the `continue` field has no effect in this event.

**Q: How do I prevent hooks from passing sensitive environment variables to scripts?**

- Host sensitive environment variables are filtered by `safeenv` by default and not inherited by scripts; scripts still run with your file permissions, so do not leak data from inside them.
