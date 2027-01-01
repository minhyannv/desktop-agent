# Configuration Reference

> [简体中文](../configuration.md) | **English** · Back to [README](../../README.en.md) · See also: [Hooks Guide](hooks.md) · [Plugins & Subagents](plugins.md) · [Built-in Tools](tools.md)

Everything is configured in the settings page; saving writes `~/.desktop-agent/config.json` and applies hot (models cannot be configured via environment variables). The settings page is organized into five groups:

- **Models**: model list grouped by Provider (Provider connection parameters + model name / model ID / sampling parameters / reasoning effort), with a radio button marking the single **default model** (used by new sessions; other models are used for per-session switching and advanced routing); "Advanced routing (optional)" is collapsed by default and, when expanded, uses dropdowns / ordered lists to pick the helper model and fallback chain (all chosen from model rows, so renaming never breaks them); the default subagent model is configured in the "Edit configuration" dialog of the default subagent on the "Subagents" page.
- **Tools & services**: script hooks (add/edit/delete event script configs, effective on the next event after saving), web search backend and keys, SMTP mail settings and test sending, timezone used by `get_current_time` (follow system or common IANA timezones).
- **Security & privacy**: permission approval (default / per tool / out-of-workspace), sensitive-word detection switch and the cross-session memory master switch.
- **Interface & preferences**: appearance theme, UI language (简体中文 / English, switches immediately and saves automatically, no restart needed), shortcut reference.
- **System & maintenance**: environment info and log export, usage statistics, update check (GitHub Releases), config and data backup.

Config saved during a running turn takes effect from the next turn; if config enters `loadDegraded` protection (credential-bearing section or whole file corrupted), the UI shows a banner at the top and the backend refuses to save, so defaults never overwrite keys in the original file.

## Model list

Example `model` section:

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

- `provider` is the Provider identifier used for grouping in the UI (`openai`/`deepseek`/`custom`/`custom-2`, etc.); models under the same Provider in the settings page share one set of address/key/protocol, and saving writes `baseUrl`/`apiKey` etc. into each model entry (the config file is still stored as a flat model list). `name` must be unique and non-empty (model name entered by the user; used by the input dropdown, routing and `active`); `modelId` is the model ID sent to the API and falls back to `name` when empty; `apiKey` is required per model; `active` is the default model name and must be in the list, otherwise the first entry is used.
- Optional generation parameters are not sent when empty, using endpoint defaults; an empty `maxTokens` uses the built-in 8192, escalating to 65536 when hit.

## Permission approval

Example `permissions` section:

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

Values: `ask` (approve every time; the dialog can choose "Allow once" or "Allow for this session" to remember temporarily within the session), `session` (approve once per approval subject within the session), `allow` (no approval needed). Built-in defaults: `read_file`, `glob`, `grep`, `list_skills`, `load_skill`, `load_skill_resource`, `memory_read`, `list_schedule_tasks`, `todo_write`, `compact`, `ask_user` are `allow`; `write_file`, `edit_file`, `web_fetch`, `web_search` are `session`; all other tools follow the default `ask`, and out-of-workspace access is fixed to `ask` by default. Illegal values fall back to `ask` on load. Passing an empty value for a tool override ("Follow default" in the UI) deletes that override; MCP tools are configured by their full name `mcp__server__tool`.

## User script hooks

The `hooks` section is an ordered list (optional, disabled when absent). Full config fields, I/O protocol and examples for all 8 events are in the [Hooks Guide](hooks.md).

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

- `event` accepts `UserPromptSubmit` / `PreToolUse` / `PostToolUse` / `Stop` / `SessionStart` / `SessionEnd` / `PreCompact` / `SubagentStop` (case, hyphen and underscore insensitive). `matcher` is an optional match expression applied to a target field depending on the event: tool events match the tool name, `SessionStart` matches `source`, `SessionEnd` matches `reason`, `PreCompact` matches `trigger`, `SubagentStop` matches `agent_type`; empty or `*` matches everything, `UserPromptSubmit` / `Stop` ignore matcher. A simple tool-name list without regex metacharacters (separated by `,` or `|`, e.g. `"Edit, Write"`, `"Bash | Read"`, `"bash|write_file"`) first maps Claude tool names to native tool names and then does **exact matching**; expressions containing regex metacharacters match with Go RE2 regex (compiled results are cached with a capacity cap). `timeoutSeconds` defaults to 10 seconds when absent or `=0`; negative values are rejected; the cap is 300 seconds (larger values are clamped to 300).
- `command` is launched directly via exec by default (`args` passed item by item, no shell); with `shell: true` it runs through the system shell with `args` quoted and appended, supporting pipes, redirection and other shell syntax.
- `onFailure` is the policy for script failures (start failure, ordinary non-zero exit, timeout, cancel): default `block` (fail-closed); `allow` lets it pass and logs a warning. Exit code `2` always blocks.
- Scripts read a JSON payload from stdin and also get mainstream product field aliases: `event` / `hook_event_name`, `cwd`, `session_id`; input events carry `prompt`; tool events carry `tool` / `tool_name`, `toolCallId` / `tool_use_id`, `input` / `tool_input`; `PostToolUse` additionally carries `output` / `tool_response` (truncated above 1MB with `outputTruncated: true`); `Stop` carries `last_assistant_message` and `stop_hook_active`; `SessionStart` carries `source` (startup/resume/clear/compact) and `model`; `SessionEnd` carries `reason` (clear/prompt_input_exit/other, etc.); `PreCompact` carries `trigger` (manual/auto) and `custom_instructions`; `SubagentStop` carries `agent_id`, `agent_type`, `last_assistant_message` and `stop_hook_active`. The env provides `DESKTOP_AGENT_HOOK_EVENT`; host sensitive variables are filtered by `safeenv` and not inherited.
- Return semantics: exit code 0 with empty stdout passes; JSON decisions on stdout support `decision: "block"` + `reason`, `hookSpecificOutput.permissionDecision: "deny"` + `permissionDecisionReason`, `continue: false` (block), while `permissionDecision: "allow"` or `decision: "approve"` passes; `PreToolUse` supports `hookSpecificOutput.updatedInput` to rewrite tool arguments (the Agent re-serializes and executes; the rewritten result re-runs built-in permission/hard-deny checks first and the call is rejected if it fails); plain non-JSON stdout in blocking events is still used as the block reason; exit code 2 blocks (preferring the JSON reason or stderr).
- Additional context and tool result rewriting: `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, `Stop`, `SessionStart`, `SubagentStop` may return `additionalContext` / `additional_context` (underscore alias) or its nested `hookSpecificOutput.` form; context is injected as `<system-reminder>` into model requests or tool results, not persisted as a normal UI chat message; nested tags are escaped; total context over 10000 chars is truncated and annotated. `PostToolUse` supports `hookSpecificOutput.updatedToolOutput` / `updatedMCPToolOutput` (or top-level `updatedToolOutput` / `updatedOutput` / `updatedMCPToolOutput`) to replace tool output, while `decision: "block"` + `reason` is attached as feedback next to the result (tool output is not discarded); multiple matching scripts run concurrently, replacement output follows config order with the later one winning, and failures turn into feedback warnings without changing the original result.
- Lifecycle: `SessionStart` fires after startup/resume/new/switch/compaction, and plain-text stdout or `additionalContext` is injected as session context into subsequent model requests (cannot block); `SessionEnd` fires on switch/app close and is observation-only; `PreCompact` fires before manual or automatic compaction, where `decision: "block"` / exit code 2 prevents this compaction and feeds back the reason, and plain-text stdout or `additionalContext` is appended as instructions to the summary model; `SubagentStop` fires when a subagent ends (normal/error/cancel/turn-limit), and non-empty feedback makes the subagent continue, at most 3 times (`stop_hook_active` is set to true). When `Stop` returns a non-empty reason, the model continues this turn with that feedback (at most 3 times, to prevent loops). Built-in permission, sensitive-word and other security hooks always run before scripts and cannot be bypassed by scripts.
- Invalid entries (negative `timeoutSeconds`, illegal matcher regex) are skipped with a warning on load; they can be added/edited/deleted in settings ("Tools & services → Script Hooks", saved immediately) or edited in `config.json` and applied after restart; once saved through `SetScriptHooks`, they take effect on the next event trigger.

## SMTP email sending

Provides the sending account for the `send_email` tool; the main Agent, scheduled tasks and subagents send mail explicitly from tool arguments (nothing auto-sends notifications or scheduled-task results):

```json
{
  "smtp": {
    "enabled": true,
    "host": "smtp.qq.com",
    "port": 465,
    "user": "me@example.com",
    "password": "auth-code",
    "from": "me@example.com"
  }
}
```

Port 465 uses implicit TLS, other ports use STARTTLS (empty/invalid port falls back to 465); an empty `from` falls back to `user`; QQ/163 and similar mailboxes usually need an authorization code instead of the login password. Settings can send a test email with the current draft to verify connectivity.

## Web search

`webSearch` section:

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

`provider` can be `duckduckgo` (default, zero config), `brave` or `tavily`; illegal values fall back to `duckduckgo`; `maxResults` is clamped to 1–10 (absent or ≤0 means 5). Keys are trimmed of leading/trailing whitespace, and changes apply on the next search after saving.

## Timezone

The `timezone` field (empty string or absent = follow the system local timezone; otherwise must be an IANA timezone name, illegal values fall back to following the system on load); `get_current_time` reads it in real time on each call, so saving takes effect on the next query.

## Sensitive-word detection

`sensitiveWord.enabled` switch, effective immediately; the built-in word list is lazy-loaded on first enable and check, and no automaton is built while disabled:

- User input match → blocked immediately: not sent to the model, not written to history or disk; the block reason (including the matched words) is shown directly to the user;
- Built-in word list comes from [go-swd](https://github.com/kirklin/go-swd) (about 16k entries covering pornography/vulgarity, politics, violence/terrorism, prohibited items, advertising law, etc.);
- Custom word list: `~/.desktop-agent/sensitive-words.txt`, one word per line (`#` starts a comment), hot-reloaded automatically after saving changes; reload builds a complete new word list and atomically swaps it in, so checks never see a half-updated state.

## MCP servers

`mcpServers` is indexed by name and supports stdio / sse / http:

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

`sse` / `http` use `url` and optional `headers`. A disabled server is not connected and does not join the tool pool; individual tools can be disabled via `disabledTools`.

## Tool and skill switches

`disabledTools` and `disabledSkills` are lists of disabled names; everything else is enabled by default.

## Plugins and custom subagents

Plugins contain skills only, and plugin state is stored in `plugins/installed.json` (no longer written to `config.json`); see [Plugins & Subagents](plugins.md) for the plugin package, marketplace manifest and named subagent config.

Subagent-related fields in `config.json`:

- `subagents`: array of user-defined named subagents (`name` / `description` / `model` / `tools` / `skills` / `prompt` / `maxTurns` / `mcpServers`).
