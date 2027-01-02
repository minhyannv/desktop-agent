# Built-in Tools

> [简体中文](../tools.md) | **English** · Back to [README](../../README.en.md) · See also: [Configuration Reference](configuration.md)

| Group | Tools | Description |
|-------|-------|-------------|
| File & exec | `bash` | Run shell commands in the workspace; 120s timeout per call; only the tail of oversized output is kept |
| | `read_file` / `write_file` / `edit_file` / `glob` | Workspace file read/write, exact replacement and glob matching (max 2000 entries, symlink escape rejected) |
| | `grep` | Pure-Go regex content search (returns `path:line:content`; supports `path`/`include`/case-insensitive/`max_results`; skips binaries, symlinks and VCS directories; allowed by default, out-of-workspace `path` goes through the out-of-workspace approval gate) |
| Artifacts | `save_artifact` / `load_artifact` / `list_artifacts` / `list_artifact_versions` / `delete_artifact` | Save, read, list versions of and delete per-session artifacts; 10MB per version, stored only under `artifacts/` in the data directory, never written to the workspace |
| Skills & memory | `list_skills` / `load_skill` / `load_skill_resource` | Enumerate skills, load SKILL.md and skill resource files (50MB per resource) |
| | `memory_write` / `memory_read` | Overwrite and read the full memory file (write is main-Agent only; approval for both is configurable per tool in settings) |
| Collaboration & context | `todo_write` | Maintain the current turn's plan (whole-table replacement); mirrored in the plan panel |
| | `spawn_subagent` | Start a subagent for a subtask and return its final summary; subagents default to at most 30 turns (configurable 1–100 for both `default` and named subagents) and cannot recurse |
| | `compact` | Actively compact history into a summary to free context |
| | `ask_user` / `get_current_time` | Ask the user a question (0–4 quick options + free input) / query the current date and time (system local timezone by default; pass an IANA timezone name to query another timezone) |
| Network | `web_fetch` / `web_search` / `send_email` | Fetch public web pages / search the web / send email via the configured SMTP account |
| Scheduled tasks | `create_schedule_task` / `list_schedule_tasks` / `delete_schedule_task` | Create, list and delete recurring or one-shot scheduled tasks |

Tool availability: the main Agent owns all 27 built-in tools by default (subject to the global switches in settings); `memory_write` and `ask_user` are main-Agent only (`memory_read` is additionally available to scheduled tasks). Scheduled-task Agents use the shared tool table (including the scheduled-task tools), the read-only `memory_read`, and the 5 artifact tools registered per session (no `memory_write` or `ask_user`); they may spawn subagents, and subagents cannot recurse. Subagents have no access to memory or scheduled tasks, and by default get no tools, MCP servers or skills — they must be explicitly ticked per subagent (available built-in tools: `bash` / `read_file` / `write_file` / `edit_file` / `glob` / `grep` / `get_current_time` / `send_email` / `save_artifact` / `load_artifact` / `list_artifacts` / `list_artifact_versions` / `delete_artifact`); globally disabled items cannot be selected and are not loaded at runtime. A subagent's skill catalog and skill tools are controlled by its available skills (both unconfigured and an empty list mean no skills; enabled skills must be listed explicitly; skill tools are enabled automatically and no longer appear in the available-tools list), while MCP tools are controlled separately by the MCP server permission list (the explicit `mcpServers` list configured by the user). Disabling a tool in settings removes it from the system prompt and the tool pool (the settings tool list covers all built-in tools, including main-Agent-only ones).
