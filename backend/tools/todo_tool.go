package tools

// todo_write 工具

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// Todo 表示一个待办事项。
type Todo struct {
	Content string `json:"content"` // 待办内容
	Status  string `json:"status"`  // 状态：pending / in_progress / completed
}

// TodoWriteTool 实现待办事项管理工具。
type TodoWriteTool struct {
	store *TodoStore // 外部可读存储（跨回合留存）
}

// todoWriteParams 定义 todo_write 工具接收的参数。
type todoWriteParams struct {
	Todos []Todo `json:"todos"` // 待办事项列表
}

// NewTodoWriteToolWithStore 创建使用共享存储的 TodoWriteTool（UI 可读取）。
func NewTodoWriteToolWithStore(store *TodoStore) *TodoWriteTool {
	return &TodoWriteTool{store: store}
}

// TodoStore 是 todo 列表的外部可读存储（跨回合留存）：
// todo_write 工具写入，UI 计划面板轮询读取快照。
type TodoStore struct {
	mu    sync.Mutex
	todos []Todo
}

// NewTodoStore 创建共享 todo 存储。
func NewTodoStore() *TodoStore { return &TodoStore{} }

// Set 覆盖整个 todo 列表。
func (s *TodoStore) Set(todos []Todo) {
	s.mu.Lock()
	s.todos = todos
	s.mu.Unlock()
}

// Snapshot 返回 todo 列表的只读快照。
func (s *TodoStore) Snapshot() []Todo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Todo, len(s.todos))
	copy(out, s.todos)
	return out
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
		// 回退：参数无法直接解出 todos 数组时，从 map 中提取 todos 字段
		var rawMap map[string]any
		if err2 := json.Unmarshal([]byte(args), &rawMap); err2 != nil {
			return errMsg, errSt
		}
		todos, msg := normalizeTodos(rawMap["todos"])
		if msg != "" {
			return msg, ToolStatusError
		}
		params.Todos = todos
	}

	// 验证
	if errMsg := validateTodos(params.Todos); errMsg != "" {
		return errMsg, ToolStatusError
	}

	// 写入外部可读存储（跨回合留存，UI 计划面板轮询读取）
	t.store.Set(append([]Todo(nil), params.Todos...))

	// 记录待办列表（终端 UI 残留输出改走 slog 落盘）
	slog.Info("todo: current tasks")
	for _, todo := range params.Todos {
		slog.Info("todo: item", "content", todo.Content, "status", todo.Status)
	}

	return fmt.Sprintf("Updated %d tasks", len(params.Todos)), ToolStatusSuccess
}

// normalizeTodos 接受任意形态的 todos 输入（数组 / JSON 字符串）。
// 两条解析路径共用同一套项级校验，防止 JSON 字符串路径绕过必填检查。
func normalizeTodos(raw any) ([]Todo, string) {
	// 如果模型偶尔传了 JSON 字符串，先解一层
	if s, ok := raw.(string); ok {
		var parsed []Todo
		if err := json.Unmarshal([]byte(s), &parsed); err != nil {
			return nil, "Error: todos must be a list or JSON array string"
		}
		if msg := validateTodoItems(parsed); msg != "" {
			return nil, msg
		}
		return parsed, ""
	}

	arr, ok := raw.([]any)
	if !ok {
		return nil, "Error: todos must be a list"
	}

	todos := make([]Todo, 0, len(arr))
	for i, item := range arr {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Sprintf("Error: todos[%d] must be an object", i)
		}
		content, _ := obj["content"].(string)
		status, _ := obj["status"].(string)
		todos = append(todos, Todo{Content: content, Status: status})
	}
	if msg := validateTodoItems(todos); msg != "" {
		return nil, msg
	}
	return todos, ""
}

// validateTodoItems 校验每个待办项的 content/status 非空。
func validateTodoItems(todos []Todo) string {
	for i, t := range todos {
		if t.Content == "" || t.Status == "" {
			return fmt.Sprintf("Error: todos[%d] missing 'content' or 'status'", i)
		}
	}
	return ""
}

// validateTodos 验证待办列表中每个项的状态是否合法。
func validateTodos(todos []Todo) string {
	for i, t := range todos {
		switch t.Status {
		case "pending", "in_progress", "completed":
		default:
			return fmt.Sprintf("Error: todos[%d] has invalid status '%s'", i, t.Status)
		}
	}
	return ""
}
