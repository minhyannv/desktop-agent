package tools

// Definition 的 schema 逐字节基线：15 个内置工具只有名称/描述/参数表不同，
// 骨架原本逐字重复 15 遍。收敛成 functionTool() 后，用这份 golden 锁住
// 发给模型的 JSON 一字未变——包括 map key 的排序与 required 顺序。
// 新增工具时必须同步登记，否则下面的数量断言会失败。

import (
	"encoding/json"
	"testing"

	"desktop-agent/backend/plan"
)

var definitionGolden = map[string]string{
	"ask_user":            "{\"function\":{\"name\":\"ask_user\",\"description\":\"Ask the user to pick one option when you cannot decide safely on your own. Provide 2 to 4 short, mutually exclusive options; the user can only choose one of them or dismiss the question. Do not use this tool for permission requests. If it reports that asking is unavailable (unattended run), continue using the information you already have instead of retrying.\",\"parameters\":{\"properties\":{\"options\":{\"description\":\"2 to 4 short, mutually exclusive choices. The user cannot type a free-form answer.\",\"items\":{\"type\":\"string\"},\"maxItems\":4,\"minItems\":2,\"type\":\"array\"},\"question\":{\"description\":\"The question to show the user. Keep it short and concrete.\",\"type\":\"string\"}},\"required\":[\"question\",\"options\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"bash":                "{\"function\":{\"name\":\"bash\",\"description\":\"Run a shell command.\",\"parameters\":{\"properties\":{\"command\":{\"description\":\"Shell command to execute in the current working directory.\",\"type\":\"string\"}},\"required\":[\"command\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"cancel_cron":         "{\"function\":{\"name\":\"cancel_cron\",\"description\":\"Permanently delete a cron job by ID (definition is removed, not kept; a run in progress is aborted). Pausing without deleting is only available in the UI panel.\",\"parameters\":{\"properties\":{\"job_id\":{\"description\":\"The cron job ID to cancel\",\"type\":\"string\"}},\"required\":[\"job_id\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"compact":             "{\"function\":{\"name\":\"compact\",\"description\":\"Summarize earlier conversation to free context space.\",\"parameters\":{\"properties\":{},\"type\":\"object\"}},\"type\":\"function\"}",
	"edit_file":           "{\"function\":{\"name\":\"edit_file\",\"description\":\"Replace exact text in a file once.\",\"parameters\":{\"properties\":{\"new_text\":{\"description\":\"Replacement text to substitute in place of old_text.\",\"type\":\"string\"},\"old_text\":{\"description\":\"Exact text to find in the file. Must appear exactly once; include enough context to make it unique.\",\"type\":\"string\"},\"path\":{\"description\":\"File path relative to the workspace directory.\",\"type\":\"string\"}},\"required\":[\"path\",\"old_text\",\"new_text\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"glob":                "{\"function\":{\"name\":\"glob\",\"description\":\"Find files matching a glob pattern.\",\"parameters\":{\"properties\":{\"pattern\":{\"description\":\"Glob pattern to match files, e.g. \\\"**/*.go\\\" (recursive) or \\\"src/*.ts\\\".\",\"type\":\"string\"}},\"required\":[\"pattern\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"list_crons":          "{\"function\":{\"name\":\"list_crons\",\"description\":\"List all scheduled cron jobs.\",\"parameters\":{\"properties\":{},\"required\":[],\"type\":\"object\"}},\"type\":\"function\"}",
	"list_skills":         "{\"function\":{\"name\":\"list_skills\",\"description\":\"Lists all available skills with their names and descriptions.\",\"parameters\":{\"properties\":{},\"type\":\"object\"}},\"type\":\"function\"}",
	"load_skill":          "{\"function\":{\"name\":\"load_skill\",\"description\":\"Loads the SKILL.md instructions for a given skill.\",\"parameters\":{\"properties\":{\"name\":{\"description\":\"The name of the skill to load.\",\"type\":\"string\"}},\"required\":[\"name\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"load_skill_resource": "{\"function\":{\"name\":\"load_skill_resource\",\"description\":\"Loads a resource file (references/, assets/, scripts/) within a skill directory.\",\"parameters\":{\"properties\":{\"path\":{\"description\":\"Resource path relative to the skill directory, e.g. references/example.md.\",\"type\":\"string\"},\"skill\":{\"description\":\"The name of the skill that owns the resource.\",\"type\":\"string\"}},\"required\":[\"skill\",\"path\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"memory_write":        "{\"function\":{\"name\":\"memory_write\",\"description\":\"Persist a durable fact across sessions with the memory_write tool. Call it immediately when the user says 'remember', 'forget', or corrects a previously stated preference; also use it for stable preferences, project constraints, and feedback the user confirms. Reuse the SAME name to update an existing memory: it overwrites the file instead of creating a conflicting copy. Use action 'delete' when the user retracts something. Do NOT store what can be derived from the code or git history, transient debugging state, one-off task details, or any credential, API key, token, or password. Do not call it on every turn.\",\"parameters\":{\"properties\":{\"action\":{\"description\":\"'upsert' to create or update, 'delete' to remove. Defaults to upsert when omitted.\",\"enum\":[\"upsert\",\"delete\"],\"type\":\"string\"},\"body\":{\"description\":\"Full detail in markdown. Required for upsert.\",\"type\":\"string\"},\"description\":{\"description\":\"One-line summary shown in the memory index. Required for upsert.\",\"type\":\"string\"},\"filename\":{\"description\":\"Optional existing filename from the index, e.g. 'user-preference-indentation.md'. Pass when renaming a memory, or to delete by exact filename.\",\"type\":\"string\"},\"name\":{\"description\":\"Stable kebab-case id, e.g. 'user-preference-indentation'. Reuse the exact same name when updating so it overwrites in place.\",\"type\":\"string\"}},\"required\":[\"name\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"read_file":           "{\"function\":{\"name\":\"read_file\",\"description\":\"Read file contents.\",\"parameters\":{\"properties\":{\"limit\":{\"description\":\"Maximum number of lines to read. 0 means no limit.\",\"type\":\"integer\"},\"path\":{\"description\":\"File path relative to the workspace directory.\",\"type\":\"string\"}},\"required\":[\"path\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"schedule_cron":       "{\"function\":{\"name\":\"schedule_cron\",\"description\":\"Schedule a cron job that fires a prompt at specified times. All jobs persist across restarts.\",\"parameters\":{\"properties\":{\"cron\":{\"description\":\"5-field cron expression (minute hour day month weekday)\",\"type\":\"string\"},\"notify\":{\"description\":\"Optional, defaults to false. When true, email the run result to notify_email after each run (requires SMTP configured in Settings).\",\"type\":\"boolean\"},\"notify_email\":{\"description\":\"Recipient email address for notifications. Required when notify is true.\",\"type\":\"string\"},\"prompt\":{\"description\":\"Prompt to inject when the job fires\",\"type\":\"string\"},\"recurring\":{\"description\":\"Optional, defaults to true. Set false only for one-shot reminders: the job stops scheduling after firing once and its definition is kept as a record. Recurring jobs must be cancelled explicitly.\",\"type\":\"boolean\"},\"timeout_sec\":{\"description\":\"Optional, per-run timeout in seconds (0 = default 600 seconds).\",\"type\":\"integer\"}},\"required\":[\"cron\",\"prompt\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"task":                "{\"function\":{\"name\":\"task\",\"description\":\"Launch a subagent to handle a complex subtask. Returns only the final conclusion.\",\"parameters\":{\"properties\":{\"description\":{\"description\":\"A description of the subtask to delegate to the subagent.\",\"type\":\"string\"}},\"required\":[\"description\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"todo_write":          "{\"function\":{\"name\":\"todo_write\",\"description\":\"Create and manage a task list for your current coding session. Each call REPLACES the entire list: always pass ALL tasks, including ones already marked completed. Omitting a task deletes it permanently.\",\"parameters\":{\"properties\":{\"todos\":{\"description\":\"The COMPLETE list of todo items, including all previously completed items. Every call replaces the whole list; omitting an item deletes it.\",\"items\":{\"properties\":{\"content\":{\"description\":\"The task description.\",\"type\":\"string\"},\"status\":{\"description\":\"tasks.Task status: pending, in_progress, or completed.\",\"enum\":[\"pending\",\"in_progress\",\"completed\"],\"type\":\"string\"}},\"required\":[\"content\",\"status\"],\"type\":\"object\"},\"type\":\"array\"}},\"required\":[\"todos\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"web_fetch":           "{\"function\":{\"name\":\"web_fetch\",\"description\":\"Fetch a public web page and return its readable text. Use it to read documentation or a page the user gives you. Only absolute http/https URLs on port 80/443 are accepted; private, loopback and cloud-metadata addresses are rejected, redirects are limited to 5 hops, and the response is capped at 512KB.\",\"parameters\":{\"properties\":{\"url\":{\"description\":\"Absolute http/https URL to fetch, e.g. https://example.com/docs.\",\"type\":\"string\"}},\"required\":[\"url\"],\"type\":\"object\"}},\"type\":\"function\"}",
	"write_file":          "{\"function\":{\"name\":\"write_file\",\"description\":\"Write content to a file.\",\"parameters\":{\"properties\":{\"content\":{\"description\":\"Content to write to the file.\",\"type\":\"string\"},\"path\":{\"description\":\"File path relative to the workspace directory.\",\"type\":\"string\"}},\"required\":[\"path\",\"content\"],\"type\":\"object\"}},\"type\":\"function\"}",
}

func TestDefinitionsMatchGoldenSchema(t *testing.T) {
	list := []Tool{
		NewBashTool(),
		NewReadFileTool(""),
		NewWriteFileTool(""),
		NewEditFileTool(""),
		NewGlobTool(""),
		NewCompactTool(),
		NewTodoWriteToolWithStore(plan.NewStore()),
		NewMemoryWriteTool(nil),
		NewScheduleCronTool(nil),
		NewListCronsTool(nil),
		NewCancelCronTool(nil),
		NewLoadSkillTool(nil),
		NewListSkillsTool(nil),
		NewLoadSkillResourceTool(nil),
		NewTaskTool(nil),
		NewWebFetchTool(),
		NewAskUserTool(nil),
	}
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
