package tools

import (
	"fmt"
	"log/slog"

	"desktop-agent/backend/plan"

	logkit "desktop-agent/backend/logger"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// TodoWriteTool 实现待办事项管理工具。
type TodoWriteTool struct {
	store   *plan.Store  // 外部可读存储（跨回合留存）
	log     *slog.Logger // 注入日志器
	onWrite func()       // 写入成功后的回调（如重置调用方的 todo 提醒计数）
}

// logger 返回注入的日志器；未注入时回退默认日志器。
func (t *TodoWriteTool) logger() *slog.Logger { return logkit.Or(t.log) }

// todoWriteParams 定义 todo_write 工具接收的参数。
// Todos 用指针区分「键缺失」与「显式空数组」：schema 声明 todos 必填，
// 漏传若被当作空表会静默清空整个待办列表，必须报错。
// 显式空数组（清空全部）仍是描述允许的整表替换。
type todoWriteParams struct {
	Todos *[]plan.Todo `json:"todos"` // 待办事项列表
}

// NewTodoWriteToolWithStore 创建使用共享存储的 TodoWriteTool（UI 可读取）。
func NewTodoWriteToolWithStore(store *plan.Store, loggers ...*slog.Logger) *TodoWriteTool {
	return &TodoWriteTool{store: store, log: logkit.Or(loggers...)}
}

// SetOnWrite 注册写入成功后的回调（在存储更新后触发）。
func (t *TodoWriteTool) SetOnWrite(fn func()) { t.onWrite = fn }

// todoWriteToolDescription 是 todo_write 工具的人类可读描述，Definition 与 Description 共用。
// 讲清使用时机、回合内完成约束与整表替换语义：模型常在下一轮只传未完成的项，
// 导致已完成项被静默删除。
const todoWriteToolDescription = "Create and manage a task list for multi-step work within the current turn. " +
	"Create the list before starting, mark one item in_progress while working on it, and mark it completed as soon as it is done; " +
	"do not end your turn with pending or in_progress items. " +
	"Each call REPLACES the entire list: always pass ALL tasks, including ones already marked completed. " +
	"Omitting a task deletes it permanently."

// todoTodosParamDescription 是 todos 参数说明，与工具描述同样强调整表替换。
const todoTodosParamDescription = "The COMPLETE list of todo items, including all previously completed items. " +
	"Every call replaces the whole list; omitting an item deletes it."

// Name 返回工具名称。
func (t *TodoWriteTool) Name() string {
	return "todo_write"
}

// Description 返回工具的人类可读描述。
func (t *TodoWriteTool) Description() string {
	return todoWriteToolDescription
}

// Definition 返回 OpenAI function tool 定义。
func (t *TodoWriteTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("todo_write", todoWriteToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"todos": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"content": map[string]any{
							"type":        "string",
							"description": "The task description.",
						},
						"status": map[string]any{
							"type":        "string",
							"enum":        []string{"pending", "in_progress", "completed"},
							"description": "Status: pending, in_progress, or completed.",
						},
					},
					"required": []string{"content", "status"},
				},
				"description": todoTodosParamDescription,
			},
		},
		"required": []string{"todos"},
	})
}

// Execute 解析参数并更新待办列表，返回结果字符串与执行状态。
func (t *TodoWriteTool) Execute(args string) (string, ToolStatus) {
	// 参数解析为局部变量：工具单例被并发调用，实例字段会造成数据竞争。
	params, err := parseToolArgs[todoWriteParams](args)
	if err != nil {
		return toolError(err)
	}
	// schema 声明 todos 必填：漏传若被当作空表，整表替换语义会把
	// 已完成项全部静默删除，必须与「显式传空数组清空」区分开。
	if params.Todos == nil {
		return "Error: 'todos' is required", ToolStatusError
	}
	todos := *params.Todos

	// 校验每个待办项。
	if errMsg := validateTodos(todos); errMsg != "" {
		return errMsg, ToolStatusError
	}

	// 存储端口缺失时直接报错，避免对 nil Store 调用 Set 触发 panic。
	if t.store == nil {
		return "Error: todo store unavailable", ToolStatusError
	}

	// 写入外部可读存储（跨回合留存，UI 计划面板在工具完成事件后刷新）
	t.store.Set(append([]plan.Todo(nil), todos...))
	if t.onWrite != nil {
		t.onWrite()
	}

	// 通过 slog 记录待办列表。
	t.logger().Info("todo: current tasks")
	for _, todo := range todos {
		t.logger().Info("todo: item", "content", todo.Content, "status", todo.Status)
	}

	return fmt.Sprintf("Updated %d tasks", len(todos)), ToolStatusSuccess
}

// validateTodos 校验每个待办项的 content/status 非空且状态合法。
func validateTodos(todos []plan.Todo) string {
	for i, t := range todos {
		if t.Content == "" || t.Status == "" {
			return fmt.Sprintf("Error: todos[%d] missing 'content' or 'status'", i)
		}
		switch t.Status {
		case "pending", "in_progress", "completed":
		default:
			return fmt.Sprintf("Error: todos[%d] has invalid status '%s'", i, t.Status)
		}
	}
	return ""
}
