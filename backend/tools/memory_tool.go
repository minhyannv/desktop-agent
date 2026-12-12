package tools

// 记忆工具，一写一读，都只挂主 Agent：
//   - memory_write：把「值不值得记、什么时候记」的判断权交还主模型。模型当场落盘，
//     程序只负责存储与检索；没有后台提取/合并流水线。
//   - memory_read：按标题读取一条记忆的完整正文。自动注入只放行高相关结果且
//     正文会截断，模型看到索引里的标题却没拿到正文时，靠它补齐。
//
// 存储骨架完全由程序持有（标题归一、凭据遮蔽、单事务写入），
// 模型只决定内容与时机。
//
// 读写能力经 MemoryWriter / MemoryReader 端口注入，tools 包不反向依赖 memory 包，
// 与 cron 域的端口注入保持同一套依赖方向。
// 标题即标识：存储主键如何归一属于 memory 包的内部细节，本工具只原样传递标题。

import (
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// MemoryWriter 是记忆写入端口。*memory.MemorySystem 的 SaveMemory /
// DeleteMemory 天然满足此接口，组装根无需额外适配器。
type MemoryWriter interface {
	// SaveMemory 新建或覆盖一条记忆；标题即标识，同标题原地覆盖。
	SaveMemory(title, body string) error
	// DeleteMemory 按标题删除一条记忆；标题不存在时返回错误。
	DeleteMemory(title string) error
}

// MemoryWriteTool 实现 cross-session 记忆的显式写入工具。
type MemoryWriteTool struct {
	mem MemoryWriter
}

// memoryWriteParams 定义 memory_write 接收的参数。
type memoryWriteParams struct {
	Action string `json:"action"` // upsert / delete
	Title  string `json:"title"`  // 标题，兼作记忆标识：同标题覆盖，按标题删除
	Body   string `json:"body"`   // 完整正文
}

// NewMemoryWriteTool 创建绑定记忆系统的 memory_write 工具。
func NewMemoryWriteTool(mem MemoryWriter) *MemoryWriteTool {
	return &MemoryWriteTool{mem: mem}
}

// memoryWriteToolDescription 与 Definition 共用，必须讲清「何时写、何时不写」
// 以及同名覆盖语义，否则模型会在每回合都写、或纠正偏好时留下两条矛盾记忆。
// 描述里不复述自身工具名，也不点名其他工具。
const memoryWriteToolDescription = "Persist a durable fact across sessions. " +
	"Call it immediately when the user says 'remember', 'forget', or corrects a previously stated preference; " +
	"also use it for stable preferences, project constraints, and feedback the user confirms. " +
	"Reuse the SAME title to update an existing memory. " +
	"Use action 'delete' with the exact title when the user retracts something. " +
	"Do NOT store what can be derived from the code or git history, transient debugging state, " +
	"one-off task details, or any credential, API key, token, or password. " +
	"Do not call it on every turn."

// Name 返回工具名称。
func (t *MemoryWriteTool) Name() string {
	return "memory_write"
}

// Description 返回工具的人类可读描述。
func (t *MemoryWriteTool) Description() string {
	return memoryWriteToolDescription
}

// Definition 返回 OpenAI function tool 定义。
func (t *MemoryWriteTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("memory_write", memoryWriteToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"upsert", "delete"},
				"description": "'upsert' to create or update, 'delete' to remove.",
			},
			"title": map[string]any{
				"type":        "string",
				"description": "One-line title of the memory, at most 100 characters. It is also the identity: reusing an existing title updates that memory in place, so keep titles short and stable.",
			},
			"body": map[string]any{
				"type":        "string",
				"description": "Full detail in markdown, at most 32 KB. Required for upsert.",
			},
		},
		// action 与 title 恒必填（两个分支都需要）；body 仅 upsert 需要，
		// 条件式必填由 Execute 运行时校验（JSON Schema 无法表达 if/then）。
		"required": []string{"action", "title"},
	})
}

// Execute 解析参数并执行记忆写入 / 删除，返回结果字符串与执行状态。
func (t *MemoryWriteTool) Execute(args string) (string, ToolStatus) {
	// 参数解析为局部变量：工具是注册表中的单例，实例字段会被
	// 主回合与子代理并发读写造成数据竞争。
	params, errMsg, errSt := parseToolArgs[memoryWriteParams](args)
	if errSt == ToolStatusError {
		return errMsg, errSt
	}
	if t.mem == nil {
		return "Error: memory system unavailable", ToolStatusError
	}

	action := strings.ToLower(strings.TrimSpace(params.Action))
	title := strings.TrimSpace(params.Title)
	body := strings.TrimSpace(params.Body)

	switch action {
	// 只认 schema 声明的值：action 必填且限 upsert/delete，
	// 漏传或传未声明别名一律走 default 报错，实现与 Definition 声明严格一致。
	case "upsert":
		if title == "" {
			return "Error: 'title' is required for upsert", ToolStatusError
		}
		if body == "" {
			return "Error: 'body' is required for upsert", ToolStatusError
		}
		// 凭据遮蔽收口在 memory 包的 SaveMemory 单点：无论从哪条链路
		// 写入，对话里出现过的 API Key、token 都不会被永久保存。
		if err := t.mem.SaveMemory(title, body); err != nil {
			return toolError(err)
		}
		return fmt.Sprintf("Saved memory %q", title), ToolStatusSuccess

	case "delete":
		if title == "" {
			return "Error: 'title' is required for delete", ToolStatusError
		}
		if err := t.mem.DeleteMemory(title); err != nil {
			return toolError(err)
		}
		return fmt.Sprintf("Deleted memory %q", title), ToolStatusSuccess

	default:
		return fmt.Sprintf("Error: unknown action %q (use upsert or delete)", action), ToolStatusError
	}
}

// MemoryReader 是记忆读取端口。*memory.MemorySystem 的 LookupMemory 天然满足此接口。
type MemoryReader interface {
	// LookupMemory 按标题返回记忆正文；标题不存在时返回 false。
	LookupMemory(title string) (string, bool)
}

// MemoryReadTool 实现 cross-session 记忆的按标题读取工具。
type MemoryReadTool struct {
	mem MemoryReader
}

// memoryReadParams 定义 memory_read 接收的参数。
type memoryReadParams struct {
	Title string `json:"title"` // 标题，兼作记忆标识
}

// NewMemoryReadTool 创建绑定记忆系统的 memory_read 工具。
func NewMemoryReadTool(mem MemoryReader) *MemoryReadTool {
	return &MemoryReadTool{mem: mem}
}

// memoryReadToolDescription 与 Definition 共用：说明何时该读——
// 索引里有标题但正文没给到，或给到的正文被截断。
const memoryReadToolDescription = "Read the full content of one stored memory by its title. " +
	"Use it when a title in the memory index looks relevant but its content was not provided, " +
	"or when a provided memory is marked as truncated. " +
	"Titles are matched ignoring case and surrounding whitespace."

// Name 返回工具名称。
func (t *MemoryReadTool) Name() string {
	return "memory_read"
}

// Description 返回工具的人类可读描述。
func (t *MemoryReadTool) Description() string {
	return memoryReadToolDescription
}

// Definition 返回 OpenAI function tool 定义。
func (t *MemoryReadTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("memory_read", memoryReadToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"title": map[string]any{
				"type":        "string",
				"description": "Exact title of the memory, as listed in the memory index.",
			},
		},
		"required": []string{"title"},
	})
}

// Execute 解析参数并按标题读取记忆，返回记忆正文与执行状态。
func (t *MemoryReadTool) Execute(args string) (string, ToolStatus) {
	// 参数解析为局部变量：工具是注册表中的单例，实例字段会被
	// 主回合与子代理并发读写造成数据竞争。
	params, errMsg, errSt := parseToolArgs[memoryReadParams](args)
	if errSt == ToolStatusError {
		return errMsg, errSt
	}
	if t.mem == nil {
		return "Error: memory system unavailable", ToolStatusError
	}
	title := strings.TrimSpace(params.Title)
	if title == "" {
		return "Error: 'title' is required", ToolStatusError
	}
	body, ok := t.mem.LookupMemory(title)
	if !ok {
		return fmt.Sprintf("Error: memory %q not found", title), ToolStatusError
	}
	return body, ToolStatusSuccess
}
