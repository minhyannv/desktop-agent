package tools

import (
	"encoding/json"
	"regexp"
	"testing"

	"desktop-agent/backend/artifact"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/workspace"
)

var definitionGolden = map[string]string{
	"delete_artifact":        "{\"function\":{\"name\":\"delete_artifact\",\"description\":\"Delete an artifact and all of its saved versions from the current session. This cannot be undone; saving the same filename again restarts at version 0.\",\"parameters\":{\"properties\":{\"filename\":{\"description\":\"Artifact filename to delete, including all of its versions.\",\"type\":\"string\"}},\"required\":[\"filename\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"save_artifact":          "{\"function\":{\"name\":\"save_artifact\",\"description\":\"Save a file artifact in the current session, either from inline text content or from a file in the workspace. Artifacts are versioned: saving the same filename again creates a new version (starting at 0) and keeps earlier versions. Returns the assigned version number.\",\"parameters\":{\"properties\":{\"content\":{\"description\":\"Inline text content of the artifact (at most 10 MB). Provide either content or path, not both.\",\"type\":\"string\"},\"filename\":{\"description\":\"Artifact filename used as its key within the session, e.g. \\\"report.md\\\". Reuse the same filename to create a new version.\",\"type\":\"string\"},\"mime_type\":{\"description\":\"Optional MIME type, e.g. \\\"text/markdown\\\". Inferred from the filename extension or content when omitted.\",\"type\":\"string\"},\"name\":{\"description\":\"Optional human-readable display name. Defaults to the filename.\",\"type\":\"string\"},\"path\":{\"description\":\"Workspace file path to read bytes from (supports binary files, at most 10 MB). Provide either content or path, not both.\",\"type\":\"string\"}},\"required\":[\"filename\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"load_artifact":          "{\"function\":{\"name\":\"load_artifact\",\"description\":\"Load a saved artifact from the current session as text. Omit version to load the latest version, or pass a 0-based version number to load that exact version.\",\"parameters\":{\"properties\":{\"filename\":{\"description\":\"Artifact filename to load.\",\"type\":\"string\"},\"version\":{\"description\":\"Optional 0-based version number. Omit to load the latest version.\",\"type\":\"integer\"}},\"required\":[\"filename\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"list_artifacts":         "{\"function\":{\"name\":\"list_artifacts\",\"description\":\"List all artifact filenames saved in the current session.\",\"parameters\":{\"properties\":{},\"type\":\"object\"}},\"type\":\"function\"}",
	"list_artifact_versions": "{\"function\":{\"name\":\"list_artifact_versions\",\"description\":\"List all saved versions of an artifact in the current session, in ascending order.\",\"parameters\":{\"properties\":{\"filename\":{\"description\":\"Artifact filename to list versions for.\",\"type\":\"string\"}},\"required\":[\"filename\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"ask_user":               "{\"function\":{\"name\":\"ask_user\",\"description\":\"Ask the user a question when you cannot decide safely on your own. You may provide 0 to 4 short options as quick picks; without options the user gets a free-text box. The user can pick an option, type a free-form answer, or dismiss without answering. Do not use this tool for permission requests. If it reports that asking is unavailable (unattended run), continue using the information you already have instead of retrying.\",\"parameters\":{\"properties\":{\"options\":{\"description\":\"Optional 0 to 4 short options as quick picks. Omit to let the user answer in free text; even with options the user may type their own answer.\",\"items\":{\"type\":\"string\"},\"maxItems\":4,\"type\":\"array\"},\"question\":{\"description\":\"The question to show the user. Keep it short and concrete.\",\"type\":\"string\"}},\"required\":[\"question\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"bash":                   "{\"function\":{\"name\":\"bash\",\"description\":\"Run a shell command in the workspace. Commands time out after 120 seconds; for very large output only the tail is kept.\",\"parameters\":{\"properties\":{\"command\":{\"description\":\"Shell command to execute in the current working directory.\",\"type\":\"string\"}},\"required\":[\"command\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"delete_schedule_task":   "{\"function\":{\"name\":\"delete_schedule_task\",\"description\":\"Permanently delete a scheduled task by its ID; a run in progress is aborted. If you do not know the ID, look it up in the scheduled task list first.\",\"parameters\":{\"properties\":{\"job_id\":{\"description\":\"The scheduled task ID to delete\",\"type\":\"string\"}},\"required\":[\"job_id\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"compact":                "{\"function\":{\"name\":\"compact\",\"description\":\"Summarize earlier conversation to free context space.\",\"parameters\":{\"properties\":{},\"type\":\"object\"}},\"type\":\"function\"}",
	"edit_file":              "{\"function\":{\"name\":\"edit_file\",\"description\":\"Replace exact text in a file once.\",\"parameters\":{\"properties\":{\"new_text\":{\"description\":\"Replacement text to substitute in place of old_text.\",\"type\":\"string\"},\"old_text\":{\"description\":\"Exact text to find in the file. Must appear exactly once; include enough context to make it unique.\",\"type\":\"string\"},\"path\":{\"description\":\"File path relative to the workspace directory.\",\"type\":\"string\"}},\"required\":[\"path\",\"old_text\",\"new_text\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"glob":                   "{\"function\":{\"name\":\"glob\",\"description\":\"Find files matching a glob pattern. Patterns are relative to the workspace root; VCS, dependency and build directories (e.g. .git, node_modules, vendor, dist, target) are skipped; at most 2000 matches are returned.\",\"parameters\":{\"properties\":{\"pattern\":{\"description\":\"Glob pattern to match files, e.g. \\\"**/*.go\\\" (recursive) or \\\"src/*.ts\\\".\",\"type\":\"string\"}},\"required\":[\"pattern\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"grep":                   "{\"function\":{\"name\":\"grep\",\"description\":\"Search file contents with a regular expression and return matching lines as path:line:text. Symlinks, binary files, VCS directories and dependency/build directories (e.g. node_modules, vendor, dist, build, target) are skipped; large files and results are bounded.\",\"parameters\":{\"properties\":{\"case_insensitive\":{\"description\":\"Match case-insensitively. Defaults to false.\",\"type\":\"boolean\"},\"include\":{\"description\":\"Optional glob filter for files: matched against the file name (e.g. \\\"*.go\\\"), or against the workspace-relative slash path when it contains \\\"/\\\" (e.g. \\\"src/**/*.ts\\\").\",\"type\":\"string\"},\"max_results\":{\"description\":\"Maximum matching lines to return (default 100, max 500). 0 uses the default.\",\"type\":\"integer\"},\"path\":{\"description\":\"Directory or file to search, relative to the workspace root. Omit to search the whole workspace.\",\"type\":\"string\"},\"pattern\":{\"description\":\"Regular expression to match line by line (Go RE2 syntax).\",\"type\":\"string\"}},\"required\":[\"pattern\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"get_current_time":       "{\"function\":{\"name\":\"get_current_time\",\"description\":\"Get the current date, time and weekday. Uses the system local timezone by default; pass an optional IANA timezone name such as Asia/Shanghai to query another timezone. Call this whenever a request involves the current date, time, weekday, or relative time such as today, tomorrow or next week; do not guess the current date or time. Returns local time, ISO 8601 timestamp, weekday, timezone name, UTC time and Unix timestamp.\",\"parameters\":{\"properties\":{\"timezone\":{\"description\":\"Optional IANA timezone name, e.g. Asia/Shanghai. Omit to use the system local timezone.\",\"type\":\"string\"}},\"type\":\"object\"}},\"type\":\"function\"}",
	"list_schedule_tasks":    "{\"function\":{\"name\":\"list_schedule_tasks\",\"description\":\"List all scheduled tasks with their kind and state, including paused, completed and missed tasks.\",\"parameters\":{\"properties\":{},\"required\":[],\"type\":\"object\"}},\"type\":\"function\"}",
	"list_skills":            "{\"function\":{\"name\":\"list_skills\",\"description\":\"Lists all available skills with their names and descriptions.\",\"parameters\":{\"properties\":{},\"type\":\"object\"}},\"type\":\"function\"}",
	"load_skill":             "{\"function\":{\"name\":\"load_skill\",\"description\":\"Loads the SKILL.md instructions for a given skill, including its frontmatter. Use it when a task matches an available skill; follow the loaded instructions before proceeding.\",\"parameters\":{\"properties\":{\"name\":{\"description\":\"The name of the skill to load.\",\"type\":\"string\"}},\"required\":[\"name\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"load_skill_resource":    "{\"function\":{\"name\":\"load_skill_resource\",\"description\":\"Loads a resource file within a skill directory (e.g. references/, assets/, scripts/, or other bundled subdirectories). Use it to read files bundled with a skill instead of general file tools.\",\"parameters\":{\"properties\":{\"path\":{\"description\":\"Resource path relative to the skill directory, e.g. references/example.md.\",\"type\":\"string\"},\"skill\":{\"description\":\"The name of the skill that owns the resource.\",\"type\":\"string\"}},\"required\":[\"skill\",\"path\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"memory_read":            "{\"function\":{\"name\":\"memory_read\",\"description\":\"Read the current cross-session memory document (MEMORY.md) verbatim. The complete memory is normally already injected into your system prompt, so call this only when you need to re-check the saved content, for example after an earlier write in the same turn.\",\"parameters\":{\"properties\":{},\"required\":[],\"type\":\"object\"}},\"type\":\"function\"}",
	"memory_write":           "{\"function\":{\"name\":\"memory_write\",\"description\":\"Persist durable facts across sessions by writing the complete memory document. The memory is one plain Markdown document (at most 8 KB) injected into every future conversation; the full current content is already in your system prompt. Call it when the user says 'remember', 'forget', or corrects a previously stated preference; also use it for stable preferences, project constraints, and feedback the user confirms. Always pass the FULL updated document built from the current content so existing memories are preserved; pass an empty string to clear all memories. Content is saved verbatim, so never include credentials, API keys, tokens, or passwords. Do NOT store anything derivable from the code or git history, transient debugging state, or one-off task details. Do not call it on every turn.\",\"parameters\":{\"properties\":{\"content\":{\"description\":\"The complete memory document in markdown, at most 8 KB (larger writes are rejected). Include all existing memories you want to keep; pass an empty string to clear.\",\"type\":\"string\"}},\"required\":[\"content\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"send_email":             "{\"function\":{\"name\":\"send_email\",\"description\":\"Send an email through the user's configured SMTP account. Use it only when the user explicitly asks to send email or a scheduled task requires an email result. Provide the recipient address, a subject, and a plain-text body.\",\"parameters\":{\"properties\":{\"body\":{\"description\":\"Plain-text email body.\",\"type\":\"string\"},\"subject\":{\"description\":\"Email subject line.\",\"type\":\"string\"},\"to\":{\"description\":\"Recipient email address.\",\"type\":\"string\"}},\"required\":[\"to\",\"subject\",\"body\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"read_file":              "{\"function\":{\"name\":\"read_file\",\"description\":\"Read file contents.\",\"parameters\":{\"properties\":{\"limit\":{\"description\":\"Maximum number of lines to read. 0 means no limit.\",\"type\":\"integer\"},\"path\":{\"description\":\"File path relative to the workspace directory.\",\"type\":\"string\"}},\"required\":[\"path\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"create_schedule_task":   "{\"function\":{\"name\":\"create_schedule_task\",\"description\":\"Schedule a task to run a prompt in the future. Use kind 'once' with an absolute 'at' time for a single reminder, or kind 'recurring' with a 5-field cron expression for repeated runs. Recurring tasks keep firing until cancelled. The task follows the default model unless the user picks another model on the scheduled tasks page.\",\"parameters\":{\"properties\":{\"at\":{\"description\":\"Required when kind is 'once': absolute local time, e.g. 2026-11-25 22:00.\",\"type\":\"string\"},\"cron\":{\"description\":\"Required when kind is 'recurring': 5-field cron expression (minute hour day month weekday).\",\"type\":\"string\"},\"kind\":{\"description\":\"'once' for a single run at 'at'; 'recurring' for repeated runs defined by 'cron'.\",\"enum\":[\"once\",\"recurring\"],\"type\":\"string\"},\"prompt\":{\"description\":\"Prompt to inject when the task fires.\",\"type\":\"string\"}},\"required\":[\"kind\",\"prompt\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"spawn_subagent":         "{\"function\":{\"name\":\"spawn_subagent\",\"description\":\"Launch a subagent to handle a complex subtask. Returns only the final conclusion. The subagent has a limited toolset. Set subagent_type to use a named subagent configured in the app; omit it for the default subagent.\",\"parameters\":{\"properties\":{\"description\":{\"description\":\"A description of the subtask to delegate to the subagent.\",\"type\":\"string\"},\"subagent_type\":{\"description\":\"Optional named subagent type configured in the app. Omit for the default general-purpose subagent.\",\"type\":\"string\"}},\"required\":[\"description\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"todo_write":             "{\"function\":{\"name\":\"todo_write\",\"description\":\"Create and manage a task list for multi-step work within the current turn. Create the list before starting, mark one item in_progress while working on it, and mark it completed as soon as it is done; do not end your turn with pending or in_progress items. Each call REPLACES the entire list: always pass ALL tasks, including ones already marked completed. Omitting a task deletes it permanently.\",\"parameters\":{\"properties\":{\"todos\":{\"description\":\"The COMPLETE list of todo items, including all previously completed items. Every call replaces the whole list; omitting an item deletes it.\",\"items\":{\"properties\":{\"content\":{\"description\":\"The task description.\",\"type\":\"string\"},\"status\":{\"description\":\"Status: pending, in_progress, or completed.\",\"enum\":[\"pending\",\"in_progress\",\"completed\"],\"type\":\"string\"}},\"required\":[\"content\",\"status\"],\"type\":\"object\"},\"type\":\"array\"}},\"required\":[\"todos\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"web_fetch":              "{\"function\":{\"name\":\"web_fetch\",\"description\":\"Fetch a public web page and return its readable text. Use it to read documentation or a page the user gives you. Only public http/https URLs are accepted; private, loopback and cloud-metadata addresses are rejected. The returned text is capped at about 20000 characters.\",\"parameters\":{\"properties\":{\"url\":{\"description\":\"Absolute http/https URL to fetch, e.g. https://example.com/docs.\",\"type\":\"string\"}},\"required\":[\"url\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"web_search":             "{\"function\":{\"name\":\"web_search\",\"description\":\"Search the public web and return the top results as title, URL and snippet. Use it to find current information or pages when you have no URL yet.\",\"parameters\":{\"properties\":{\"max_results\":{\"description\":\"Optional number of results to return (default 5, max 10).\",\"type\":\"integer\"},\"query\":{\"description\":\"The search query, e.g. \\\"go 1.27 release notes\\\".\",\"type\":\"string\"}},\"required\":[\"query\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"write_file":             "{\"function\":{\"name\":\"write_file\",\"description\":\"Write content to a file, overwriting it if it already exists. Parent directories are created as needed.\",\"parameters\":{\"properties\":{\"content\":{\"description\":\"Content to write to the file.\",\"type\":\"string\"},\"path\":{\"description\":\"File path relative to the workspace directory.\",\"type\":\"string\"}},\"required\":[\"path\",\"content\"],\"type\":\"object\"}},\"type\":\"function\"}",
}

// definitionTools 返回全部内置工具实例，供 schema 基线与描述交叉引用检查共用。
func definitionTools() []Tool {
	return []Tool{
		NewBashTool(workspace.Static("")),
		NewReadFileTool(workspace.Static("")),
		NewWriteFileTool(workspace.Static("")),
		NewEditFileTool(workspace.Static("")),
		NewGlobTool(workspace.Static("")),
		NewGrepTool(workspace.Static("")),
		NewCompactTool(),
		NewTodoWriteToolWithStore(plan.NewStore()),
		NewMemoryWriteTool(nil),
		NewMemoryReadTool(nil),
		NewCreateScheduleTaskTool(nil),
		NewListScheduleTasksTool(nil),
		NewDeleteScheduleTaskTool(nil),
		NewLoadSkillTool(nil),
		NewListSkillsTool(nil),
		NewLoadSkillResourceTool(nil),
		NewSpawnSubagentTool(nil),
		NewWebFetchTool(),
		NewWebSearchTool(WebSearchOptions{}),
		NewGetCurrentTimeTool(),
		NewAskUserTool(nil),
		NewSendEmailTool(nil),
		NewSaveArtifactTool(artifact.NewService(""), nil, nil),
		NewLoadArtifactTool(artifact.NewService(""), nil),
		NewListArtifactsTool(artifact.NewService(""), nil),
		NewListArtifactVersionsTool(artifact.NewService(""), nil),
		NewDeleteArtifactTool(artifact.NewService(""), nil),
	}
}

// toolReferencePattern 匹配「使用类动词 + 某个工具名」的表述。
// 只拦这类指引，避免误伤描述里作为普通英文单词出现的 task 等词。
func toolReferencePattern(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b(?:use|using|call|calling|with|via|then|afterwards)\s+(?:the\s+)?` +
		regexp.QuoteMeta(name) + `\b`)
}

// TestToolDescriptionsDoNotReferenceOtherTools 防止描述出现「再用 X 工具」这类
// 指引：用户可能把 X 关掉，此时指引无法执行。描述只讲本工具能力即可。
func TestToolDescriptionsDoNotReferenceOtherTools(t *testing.T) {
	list := definitionTools()
	for _, tool := range list {
		for _, other := range list {
			if other.Name() == tool.Name() {
				continue
			}
			re := toolReferencePattern(other.Name())
			if re.MatchString(tool.Description()) {
				t.Errorf("工具 %q 的描述点名了另一个工具 %q：%s", tool.Name(), other.Name(), tool.Description())
			}
		}
	}
}

func TestDefinitionsMatchGoldenSchema(t *testing.T) {
	list := definitionTools()
	if len(list) != len(definitionGolden) {
		t.Errorf("工具数=%d, golden 登记数=%d：新增/删除工具要同步更新基线", len(list), len(definitionGolden))
	}
	for _, tool := range list {
		t.Run(tool.Name(), func(t *testing.T) {
			got, err := json.Marshal(tool.Definition())
			if err != nil {
				t.Fatalf("Definition 不可序列化: %v", err)
			}
			want, ok := definitionGolden[tool.Name()]
			if !ok {
				t.Fatalf("工具 %q 未登记 schema golden", tool.Name())
			}
			if string(got) != want {
				t.Errorf("发给模型的 schema 变了\n got: %s\nwant: %s", got, want)
			}
		})
	}
}
