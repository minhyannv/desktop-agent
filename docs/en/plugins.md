# Skill Plugins, Plugin Marketplaces & Named Subagents

> [简体中文](../plugins.md) | **English** · Back to [README](../../README.en.md)

This document describes the skill-only plugin package format, plugin marketplace sources and install flow, named subagent configuration and their respective security boundaries. Plugin implementation lives in `backend/plugin/` (domain), `backend/plugin_adapters.go` (runtime adapter) and `frontend/view_plugins.go` / `frontend/view_marketplace.go` (UI).

## Design principles

- Plugins provide skills only; they do not carry MCP servers, hooks, slash commands, subagents or user config. Other capability fields in the manifest are ignored.
- Plugins have no enabled/disabled state and no config form: after install or update from a marketplace, skills enter the skill catalog immediately; uninstalling a plugin removes its skills.
- A marketplace is just a catalog: adding one does not auto-install plugins; install, update and uninstall operate on individual catalog entries.
- Plugin state has a single source of truth: `<dataDir>/plugins/installed.json`; it is no longer written to `config.json`.

## Plugin package layout

Plugin install directory: `<dataDir>/plugins/<plugin-name>/`. Two optional files/directories:

- Identity manifest: `.claude-plugin/plugin.json` (treated as an empty manifest when absent; skill loading is unaffected). Only `name` / `description` / `version` / `author` / `homepage` / `repository` / `license` / `keywords` are read.
- Skills: a root `SKILL.md` (single skill; skill name from frontmatter `name`), or `skills/<skill-name>/SKILL.md` (multiple; directory name must match frontmatter `name`).

`SKILL.md` is validated per agentskills.io rules; skill directories and `SKILL.md` must not be symlinks or non-regular files. A failed skill validation is flagged as a warning on the plugin card and skipped without blocking other valid skills in the same package; if there is no valid skill at all, install/update from a marketplace is rejected.

Installed skills are injected into the skill catalog under their original name (no more `plugin:skill` prefix), labeled `plugin:<plugin-name>` in the UI and read-only. Priority for same-name skills: user skill > built-in skill > plugin skill; when multiple plugins provide a same-name skill, the one whose plugin name sorts later overrides the earlier one after loading (the UI judges by the currently effective source).

## Install, update and removal

- **Install**: only possible via a marketplace catalog entry. Install validates the plugin name, source safety and `SKILL.md`, requires at least one valid skill, copies to a temp directory before replacing the real directory, and cleans up the temp directory on failure.
- **Update**: installing records the marketplace manifest version into `catalogVersion` in `installed.json`; when the catalog entry's version is higher by semver comparison, an "Update" button appears. Update first copies to a staging directory and validates skills, then backs up the old directory and replaces it; if replacement fails, the old copy is restored.
- **Remove**: deletes the install directory and the `installed.json` record; the directory is backed up first and restored if deletion or recording fails. After removal the plugin's skills stop working immediately and a user-created same-name skill takes effect again.
- **Startup cleanup**: at startup, `.tmp-*` temp directories are removed and `.tmp-rollback-<plugin-name>` is used to recover an interrupted update/uninstall.

Install limits: ≤ 2000 files, ≤ 10MB per file, ≤ 50MB total; symlinks, device files and other non-regular files are rejected, `.git` directories are skipped; writes go through `backend/fileutil` (directories 0700, regular files 0600, executable bit preserved as 0700).

## Plugin marketplaces

Marketplace directory: `plugins/marketplaces/<market-name>/` (remote marketplaces) or a local directory chosen by the user (local marketplaces read in place). The manifest is fixed at `.claude-plugin/marketplace.json`:

```json
{
  "name": "my-market",
  "plugins": [
    { "name": "alpha", "description": "Alpha skill plugin", "version": "1.0.0", "source": "./plugins/alpha" },
    { "name": "beta", "version": "2.0.0", "source": { "source": "github", "repo": "owner/repo", "ref": "main", "path": "packages/beta" } }
  ]
}
```

Manifest requirements: at least one plugin entry, unique plugin names, valid sources; a missing marketplace name falls back to the directory name. Plugin names must be safe single-level directory names (not empty, no leading/trailing whitespace, no hidden names, path separators, `.`/`..` or reserved names `marketplaces` / `installed.json`).

Supported source types:

- `relative`: a string relative path (e.g. `./plugins/alpha`) or `{"source":"relative","path":"..."}`; after resolution it must stay within the marketplace directory.
- `github`: `{"source":"github","repo":"owner/repo","ref":"main","path":"sub"}`.
- `url`: `{"source":"url","url":"https://host/repo.git","path":"sub"}`, cloned as a Git repository.
- `git-subdir`: `{"source":"git-subdir","url":"https://host/repo.git","path":"sub","ref":"..."}`.

`npm`, zip archives, commands or ssh sources are not supported; unsupported source types fail manifest validation outright.

Adding a marketplace source supports:

- Local directory path (must already exist and be a directory);
- GitHub shorthand `owner/repo`;
- `http://` / `https://` Git addresses (embedded username/password forbidden; ssh/git/scp/`file://`/`ext::` forbidden).

Available UI actions: add the official marketplace (`anthropics/claude-plugins-official`), add a custom marketplace, refresh the marketplace cache, remove a marketplace record, and install/update a plugin from an entry. Removing a marketplace only deletes its cache and record and does not affect installed plugins; a failed refresh or a name mismatch keeps the old cache and reports an error.

### Marketplace security boundary

- Remote marketplaces and remote plugins are cloned via a Git subprocess; `backend/plugin/gitproxy.go` starts a local constrained HTTP(S) proxy for every clone, reusing `backend/netguard.DialContext` for dialing: public addresses only, ports 80/443 only, IP pinned to the DNS result, Git HTTP redirects disabled, preventing private/loopback/cloud-metadata access and DNS rebinding.
- The Git subprocess accepts only `http`/`https` addresses; refs must not start with `-` or contain control characters; the subprocess env is filtered by `backend/safeenv` and does not inherit credential-like variables; output is bounded, truncated and scrubbed; timeouts kill the whole process tree.
- Local relative sources must stay inside the marketplace/repository directory after resolution (`safeSubdir`), blocking `..` escapes.
- Plugin directory copies reject symlinks and out-of-bounds paths and limit file count, per-file and total size; all registry writes go through `fileutil.AtomicWrite` (0600).

## Registry `plugins/installed.json`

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

Plugin domain operations (add/remove/refresh marketplace, install/update/uninstall plugin) are serialized within the process; the UI shows a busy state during operations to block repeated clicks.

## Named subagents

Plugins no longer provide subagents; named subagents come only from user configuration `subagents` (stored in `config.json`, managed in the "Subagents" page). The following rules apply to subagents spawned from the main conversation as well:

- `spawn_subagent`'s `subagent_type` accepts a user-defined subagent name or `default` (the built-in default subagent, fixed name, cannot be renamed or deleted); the system prompt lists available names and descriptions dynamically.
- Available tools `tools` is an explicit list (empty list = no tools allowed; selectable built-in tools: `bash` / `read_file` / `write_file` / `edit_file` / `glob` / `grep` / `get_current_time` / `send_email` / `save_artifact` / `load_artifact` / `list_artifacts` / `list_artifact_versions` / `delete_artifact`); skill tools are controlled automatically by available skills and are not listed as available tools.
- Available skills `skills`: an explicit list; both an empty list and an unset/`nil` value mean no skills are allowed, and skills must be explicitly selected; skill tools (`list_skills` / `load_skill` / `load_skill_resource`) are enabled automatically with non-empty available skills, and the system-prompt skill catalog and load scope are filtered by available skills.
- MCP permission `mcpServers` is an explicit list of server names (empty = no MCP; `*` is not accepted); there is no plugin-level MCP authorization anymore.
- An empty `model` follows the default model from settings; a non-empty value resolves a separate endpoint and parameters by name in the model list, returning a clear error if not found. Default max turns is 30, overridable via `maxTurns` (1–100).
- Subagents do not include `spawn_subagent` / `todo_write` / memory / schedule / `ask_user` by default and cannot recurse; persona and memory are not injected into subagents.
- Subagents spawned from scheduled tasks run unattended and reject any tool call that needs approval; subagents spawned from the main conversation still use the main UI for approval.

Subagent-related fields in `config.json`:

```json
{
  "subagents": [
    {
      "name": "reviewer",
      "description": "Code review subagent",
      "model": "gpt-4o",
      "maxTurns": 20,
      "tools": ["read_file", "glob"],
      "skills": ["my-skill"],
      "mcpServers": ["fetch"],
      "prompt": "You are a code review subagent."
    }
  ]
}
```

- `name`: lowercase letters/digits/hyphens, 1–64 chars; `description` max 500 chars; `prompt` max 64KB.
- Saving an existing name overwrites it; deleting a non-existent name errors; `tools`, `skills`, `mcpServers` are validated and saved with the explicit permission-list semantics described above.
