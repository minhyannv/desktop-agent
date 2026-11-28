package tools

// todo_write 工具

import (
	"fmt"
	"log/slog"

	"desktop-agent/backend/plan"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// TodoWriteTool 实现待办事项管理工具。
type TodoWriteTool struct {
	store *plan.Store // 外部可读存储（跨回合留存）
}

// todoWriteParams 定义 todo_write 工具接收的参数。
type todoWriteParams struct {
	Todos []plan.Todo `json:"todos"` // 待办事项列表
}

// NewTodoWriteToolWithStore 创建使用共享存储的 TodoWriteTool（UI 可读取）。
func NewTodoWriteToolWithStore(store *plan.Store) *TodoWriteTool {
	return &TodoWriteTool{store: store}
}

// todoWriteToolDescription 是 todo_write 工具的人类可读描述，Definition 与 Description 共用。
// 必须讲清整表替换语义：模型常在下一轮只传未完成的项，导致已完成项被静默删除。
const todoWriteToolDescription = "Create and manage a task list for your current coding session. " +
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
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "todo_write",
		Description: openai.String(todoWriteToolDescription),
		Parameters: shared.FunctionParameters{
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
								"description": "tasks.Task status: pending, in_progress, or completed.",
							},
						},
						"required": []string{"content", "status"},
					},
					"description": todoTodosParamDescription,
				},
			},
			"required": []string{"todos"},
		},
	})
}

// Execute 解析参数并更新待办列表，返回结果字符串与执行状态。
func (t *TodoWriteTool) Execute(args string) (string, ToolStatus) {
	// 参数解析为局部变量：工具单例被并发调用，实例字段会造成数据竞争
	params, errMsg, errSt := parseToolArgs[todoWriteParams](args)
	if errSt == ToolStatusError {
		return errMsg, errSt
	}

	// 验证
	if errMsg := validateTodos(params.Todos); errMsg != "" {
		return errMsg, ToolStatusError
	}

	// 写入外部可读存储（跨回合留存，UI 计划面板轮询读取）
	t.store.Set(append([]plan.Todo(nil), params.Todos...))

	// 记录待办列表（终端 UI 残留输出改走 slog 落盘）
	slog.Info("todo: current tasks")
	for _, todo := range params.Todos {
		slog.Info("todo: item", "content", todo.Content, "status", todo.Status)
	}

	return fmt.Sprintf("Updated %d tasks", len(params.Todos)), ToolStatusSuccess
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
