package tools

import (
	"encoding/json"
	"regexp"
	"testing"

	"desktop-agent/backend/plan"
	"desktop-agent/backend/workspace"
)

var definitionGolden = map[string]string{
	"ask_user":             "{\"function\":{\"name\":\"ask_user\",\"description\":\"Ask the user a question when you cannot decide safely on your own. You may provide 0 to 4 short options as quick picks; without options the user gets a free-text box. The user can pick an option, type a free-form answer, or dismiss without answering. Do not use this tool for permission requests. If it reports that asking is unavailable (unattended run), continue using the information you already have instead of retrying.\",\"parameters\":{\"properties\":{\"options\":{\"description\":\"Optional 0 to 4 short options as quick picks. Omit to let the user answer in free text; even with options the user may type their own answer.\",\"items\":{\"type\":\"string\"},\"maxItems\":4,\"type\":\"array\"},\"question\":{\"description\":\"The question to show the user. Keep it short and concrete.\",\"type\":\"string\"}},\"required\":[\"question\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"bash":                 "{\"function\":{\"name\":\"bash\",\"description\":\"Run a shell command in the workspace. Commands time out after 120 seconds; for very large output only the tail is kept.\",\"parameters\":{\"properties\":{\"command\":{\"description\":\"Shell command to execute in the current working directory.\",\"type\":\"string\"}},\"required\":[\"command\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"delete_schedule_task": "{\"function\":{\"name\":\"delete_schedule_task\",\"description\":\"Permanently delete a scheduled task by its ID; a run in progress is aborted. If you do not know the ID, look it up in the scheduled task list first.\",\"parameters\":{\"properties\":{\"job_id\":{\"description\":\"The scheduled task ID to delete\",\"type\":\"string\"}},\"required\":[\"job_id\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"git_status":           "{\"function\":{\"name\":\"git_status\",\"description\":\"Show the git status of the current workspace: branch and changed files.\",\"parameters\":{\"properties\":{},\"type\":\"object\"}},\"type\":\"function\"}",
	"git_diff":             "{\"function\":{\"name\":\"git_diff\",\"description\":\"Show the git diff of uncommitted changes in the workspace. Optionally limit to one path or show staged changes.\",\"parameters\":{\"properties\":{\"path\":{\"description\":\"Optional file path relative to the workspace to limit the diff.\",\"type\":\"string\"},\"staged\":{\"description\":\"Show staged changes instead of unstaged changes.\",\"type\":\"boolean\"}},\"type\":\"object\"}},\"type\":\"function\"}",
	"git_log":              "{\"function\":{\"name\":\"git_log\",\"description\":\"Show recent git commits in the current workspace with hash, date and subject.\",\"parameters\":{\"properties\":{\"limit\":{\"description\":\"Number of recent commits to show (default 20, max 100).\",\"type\":\"integer\"}},\"type\":\"object\"}},\"type\":\"function\"}",
	"compact":              "{\"function\":{\"name\":\"compact\",\"description\":\"Summarize earlier conversation to free context space.\",\"parameters\":{\"properties\":{},\"type\":\"object\"}},\"type\":\"function\"}",
	"edit_file":            "{\"function\":{\"name\":\"edit_file\",\"description\":\"Replace exact text in a file once.\",\"parameters\":{\"properties\":{\"new_text\":{\"description\":\"Replacement text to substitute in place of old_text.\",\"type\":\"string\"},\"old_text\":{\"description\":\"Exact text to find in the file. Must appear exactly once; include enough context to make it unique.\",\"type\":\"string\"},\"path\":{\"description\":\"File path relative to the workspace directory.\",\"type\":\"string\"}},\"required\":[\"path\",\"old_text\",\"new_text\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"glob":                 "{\"function\":{\"name\":\"glob\",\"description\":\"Find files matching a glob pattern. Patterns are relative to the workspace root; at most 2000 matches are returned.\",\"parameters\":{\"properties\":{\"pattern\":{\"description\":\"Glob pattern to match files, e.g. \\\"**/*.go\\\" (recursive) or \\\"src/*.ts\\\".\",\"type\":\"string\"}},\"required\":[\"pattern\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"grep":                 "{\"function\":{\"name\":\"grep\",\"description\":\"Search file contents with a regular expression and return matching lines as path:line:text. Symlinks, binary files and VCS directories are skipped; large files and results are bounded.\",\"parameters\":{\"properties\":{\"case_insensitive\":{\"description\":\"Match case-insensitively. Defaults to false.\",\"type\":\"boolean\"},\"include\":{\"description\":\"Optional glob filter for files: matched against the file name (e.g. \\\"*.go\\\"), or against the workspace-relative slash path when it contains \\\"/\\\" (e.g. \\\"src/**/*.ts\\\").\",\"type\":\"string\"},\"max_results\":{\"description\":\"Maximum matching lines to return (default 100, max 500). 0 uses the default.\",\"type\":\"integer\"},\"path\":{\"description\":\"Directory or file to search, relative to the workspace root. Omit to search the whole workspace.\",\"type\":\"string\"},\"pattern\":{\"description\":\"Regular expression to match line by line (Go RE2 syntax).\",\"type\":\"string\"}},\"required\":[\"pattern\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"get_current_time":     "{\"function\":{\"name\":\"get_current_time\",\"description\":\"Get the current date, time and weekday in the user's timezone. Returns local time, ISO 8601 timestamp, weekday, timezone name, UTC time and Unix timestamp.\",\"parameters\":{\"properties\":{},\"type\":\"object\"}},\"type\":\"function\"}",
	"list_schedule_tasks":  "{\"function\":{\"name\":\"list_schedule_tasks\",\"description\":\"List all scheduled tasks with their kind and state, including paused, completed and missed tasks.\",\"parameters\":{\"properties\":{},\"required\":[],\"type\":\"object\"}},\"type\":\"function\"}",
	"list_skills":          "{\"function\":{\"name\":\"list_skills\",\"description\":\"Lists all available skills with their names and descriptions.\",\"parameters\":{\"properties\":{},\"type\":\"object\"}},\"type\":\"function\"}",
	"load_skill":           "{\"function\":{\"name\":\"load_skill\",\"description\":\"Loads the SKILL.md instructions for a given skill, including its frontmatter.\",\"parameters\":{\"properties\":{\"name\":{\"description\":\"The name of the skill to load.\",\"type\":\"string\"}},\"required\":[\"name\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"load_skill_resource":  "{\"function\":{\"name\":\"load_skill_resource\",\"description\":\"Loads a resource file (references/, assets/, scripts/) within a skill directory.\",\"parameters\":{\"properties\":{\"path\":{\"description\":\"Resource path relative to the skill directory, e.g. references/example.md.\",\"type\":\"string\"},\"skill\":{\"description\":\"The name of the skill that owns the resource.\",\"type\":\"string\"}},\"required\":[\"skill\",\"path\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"memory_read":          "{\"function\":{\"name\":\"memory_read\",\"description\":\"Read the full content of one stored memory by its title. Use it when a title in the memory index looks relevant but its content was not provided, or when a provided memory is marked as truncated. Titles are matched ignoring case and surrounding whitespace.\",\"parameters\":{\"properties\":{\"title\":{\"description\":\"Exact title of the memory, as listed in the memory index.\",\"type\":\"string\"}},\"required\":[\"title\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"memory_search":        "{\"function\":{\"name\":\"memory_search\",\"description\":\"Search stored memories by keyword across titles and bodies. Results include matching titles, short previews and update times. Use it when the memory index does not show the memory you need, or when you only remember roughly what topic it covered; then read the full content by title when needed.\",\"parameters\":{\"properties\":{\"limit\":{\"description\":\"Maximum number of results to return (default 10, max 20).\",\"type\":\"integer\"},\"query\":{\"description\":\"Keywords or phrase to search for in memory titles and content.\",\"type\":\"string\"}},\"required\":[\"query\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"memory_write":         "{\"function\":{\"name\":\"memory_write\",\"description\":\"Persist a durable fact across sessions. Call it immediately when the user says 'remember', 'forget', or corrects a previously stated preference; also use it for stable preferences, project constraints, and feedback the user confirms. Reuse the SAME title to update an existing memory. Use action 'delete' with the exact title when the user retracts something. Do NOT store what can be derived from the code or git history, transient debugging state, one-off task details, or any credential, API key, token, or password. Do not call it on every turn.\",\"parameters\":{\"properties\":{\"action\":{\"description\":\"'upsert' to create or update, 'delete' to remove.\",\"enum\":[\"upsert\",\"delete\"],\"type\":\"string\"},\"body\":{\"description\":\"Full detail in markdown, at most 32 KB. Required for upsert.\",\"type\":\"string\"},\"title\":{\"description\":\"One-line title of the memory, at most 100 characters. It is also the identity: reusing an existing title updates that memory in place, so keep titles short and stable.\",\"type\":\"string\"}},\"required\":[\"action\",\"title\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"send_email":           "{\"function\":{\"name\":\"send_email\",\"description\":\"Send an email through the user's configured SMTP account. Use it only when the user explicitly asks to send email or a scheduled task requires an email result. Provide the recipient address, a subject, and a plain-text body.\",\"parameters\":{\"properties\":{\"body\":{\"description\":\"Plain-text email body.\",\"type\":\"string\"},\"subject\":{\"description\":\"Email subject line.\",\"type\":\"string\"},\"to\":{\"description\":\"Recipient email address.\",\"type\":\"string\"}},\"required\":[\"to\",\"subject\",\"body\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"read_file":            "{\"function\":{\"name\":\"read_file\",\"description\":\"Read file contents.\",\"parameters\":{\"properties\":{\"limit\":{\"description\":\"Maximum number of lines to read. 0 means no limit.\",\"type\":\"integer\"},\"path\":{\"description\":\"File path relative to the workspace directory.\",\"type\":\"string\"}},\"required\":[\"path\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"create_schedule_task": "{\"function\":{\"name\":\"create_schedule_task\",\"description\":\"Schedule a task to run a prompt in the future. Use kind 'once' with an absolute 'at' time for a single reminder, or kind 'recurring' with a 5-field cron expression for repeated runs. Recurring tasks keep firing until cancelled.\",\"parameters\":{\"properties\":{\"at\":{\"description\":\"Required when kind is 'once': absolute local time, e.g. 2026-11-25 22:00.\",\"type\":\"string\"},\"cron\":{\"description\":\"Required when kind is 'recurring': 5-field cron expression (minute hour day month weekday).\",\"type\":\"string\"},\"kind\":{\"description\":\"'once' for a single run at 'at'; 'recurring' for repeated runs defined by 'cron'.\",\"enum\":[\"once\",\"recurring\"],\"type\":\"string\"},\"model\":{\"description\":\"Optional configured model name to run this task with; omit to use the current model.\",\"type\":\"string\"},\"prompt\":{\"description\":\"Prompt to inject when the task fires.\",\"type\":\"string\"}},\"required\":[\"kind\",\"prompt\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"spawn_subagent":       "{\"function\":{\"name\":\"spawn_subagent\",\"description\":\"Launch a subagent to handle a complex subtask. Returns only the final conclusion. The subagent has a limited toolset and runs for at most 30 turns by default (a named subagent may configure a different limit). Set subagent_type to use a named subagent supplied by an enabled plugin or configured in the app.\",\"parameters\":{\"properties\":{\"description\":{\"description\":\"A description of the subtask to delegate to the subagent.\",\"type\":\"string\"},\"subagent_type\":{\"description\":\"Optional named subagent type: a plugin-qualified name (for example \\\"plugin-name:agent-name\\\") or the name of a subagent configured in the app. Omit for the default general-purpose subagent.\",\"type\":\"string\"}},\"required\":[\"description\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"todo_write":           "{\"function\":{\"name\":\"todo_write\",\"description\":\"Create and manage a task list for your current coding session. Each call REPLACES the entire list: always pass ALL tasks, including ones already marked completed. Omitting a task deletes it permanently.\",\"parameters\":{\"properties\":{\"todos\":{\"description\":\"The COMPLETE list of todo items, including all previously completed items. Every call replaces the whole list; omitting an item deletes it.\",\"items\":{\"properties\":{\"content\":{\"description\":\"The task description.\",\"type\":\"string\"},\"status\":{\"description\":\"Status: pending, in_progress, or completed.\",\"enum\":[\"pending\",\"in_progress\",\"completed\"],\"type\":\"string\"}},\"required\":[\"content\",\"status\"],\"type\":\"object\"},\"type\":\"array\"}},\"required\":[\"todos\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"web_fetch":            "{\"function\":{\"name\":\"web_fetch\",\"description\":\"Fetch a public web page and return its readable text. Use it to read documentation or a page the user gives you. Only public http/https URLs are accepted; private, loopback and cloud-metadata addresses are rejected. The returned text is capped at about 20000 characters.\",\"parameters\":{\"properties\":{\"url\":{\"description\":\"Absolute http/https URL to fetch, e.g. https://example.com/docs.\",\"type\":\"string\"}},\"required\":[\"url\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"web_search":           "{\"function\":{\"name\":\"web_search\",\"description\":\"Search the public web and return the top results as title, URL and snippet. Use it to find current information or pages when you have no URL yet.\",\"parameters\":{\"properties\":{\"max_results\":{\"description\":\"Optional number of results to return (default 5, max 10).\",\"type\":\"integer\"},\"query\":{\"description\":\"The search query, e.g. \\\"go 1.27 release notes\\\".\",\"type\":\"string\"}},\"required\":[\"query\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"write_file":           "{\"function\":{\"name\":\"write_file\",\"description\":\"Write content to a file, overwriting it if it already exists. Parent directories are created as needed.\",\"parameters\":{\"properties\":{\"content\":{\"description\":\"Content to write to the file.\",\"type\":\"string\"},\"path\":{\"description\":\"File path relative to the workspace directory.\",\"type\":\"string\"}},\"required\":[\"path\",\"content\"],\"type\":\"object\"}},\"type\":\"function\"}",
}

// definitionTools 返回全部内置工具实例，供 schema 基线与描述交叉引用检查共用。
func definitionTools() []Tool {
	return []Tool{
		NewBashTool(workspace.NewRoot("", workspace.Options{})),
		NewReadFileTool(workspace.NewRoot("", workspace.Options{})),
		NewWriteFileTool(workspace.NewRoot("", workspace.Options{})),
		NewEditFileTool(workspace.NewRoot("", workspace.Options{})),
		NewGlobTool(workspace.NewRoot("", workspace.Options{})),
		NewGrepTool(workspace.NewRoot("", workspace.Options{})),
		NewGitStatusTool(workspace.NewRoot("", workspace.Options{})),
		NewGitDiffTool(workspace.NewRoot("", workspace.Options{})),
		NewGitLogTool(workspace.NewRoot("", workspace.Options{})),
		NewCompactTool(),
		NewTodoWriteToolWithStore(plan.NewStore()),
		NewMemoryWriteTool(nil),
		NewMemoryReadTool(nil),
		NewMemorySearchTool(nil),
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
