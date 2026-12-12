package tools

// memory_write 工具：把「值不值得记、什么时候记」的判断权交还主模型。
// 模型当场落盘，程序只负责存储与检索；没有后台提取/合并流水线。
// 存储骨架完全由程序持有（slug 白名单、凭据遮蔽、单事务写入），
// 模型只决定内容与时机。
//
// 写入能力经 MemoryWriter 端口注入，tools 包不反向依赖 memory 包，
// 与 cron 域的端口注入保持同一套依赖方向。

import (
	"fmt"
	"strings"

	"desktop-agent/backend/textutil"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// MemoryWriter 是记忆写入端口。*memory.MemorySystem 的 SaveMemory /
// DeleteMemory 天然满足此接口，组装根无需额外适配器。
type MemoryWriter interface {
	// SaveMemory 新建或覆盖一条记忆；filename 为空表示按 name 生成 id，
	// 非空表示编辑既有记忆（改名时删除旧条目）。返回落盘 id。
	SaveMemory(filename, name, title, body string) (string, error)
	// DeleteMemory 按 id 删除一条记忆。
	DeleteMemory(id string) error
}

// MemoryWriteTool 实现 cross-session 记忆的显式写入工具。
type MemoryWriteTool struct {
	mem MemoryWriter
}

// memoryWriteParams 定义 memory_write 接收的参数。
type memoryWriteParams struct {
	Action      string `json:"action"`      // upsert / delete
	Name        string `json:"name"`        // 稳定的 kebab-case 名称
	Description string `json:"description"` // 一行简介（进索引）
	Body        string `json:"body"`        // 完整正文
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
	"Reuse the SAME name to update an existing memory. " +
	"Use action 'delete' when the user retracts something. " +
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
			"name": map[string]any{
				"type":        "string",
				"description": "Stable short name of the memory, e.g. 'user-preference-indentation'. Required. Reuse the exact same name when updating so it overwrites in place.",
			},
			"description": map[string]any{
				"type":        "string",
				"description": "One-line description shown in the memory index. Required for upsert.",
			},
			"body": map[string]any{
				"type":        "string",
				"description": "Full detail in markdown. Required for upsert.",
			},
		},
		// action 与 name 恒必填（两个分支都需要）；description/body 仅 upsert 需要，
		// 条件式必填由 Execute 运行时校验（JSON Schema 无法表达 if/then）。
		"required": []string{"action", "name"},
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
	name := strings.TrimSpace(params.Name)
	description := strings.TrimSpace(params.Description)
	body := strings.TrimSpace(params.Body)

	switch action {
	// 只认 schema 声明的值：action 必填且限 upsert/delete，
	// 漏传或传未声明别名一律走 default 报错，实现与 Definition 声明严格一致。
	case "upsert":
		if name == "" {
			return "Error: 'name' is required for upsert", ToolStatusError
		}
		if description == "" || body == "" {
			return "Error: 'description' and 'body' are required for upsert", ToolStatusError
		}
		// 凭据遮蔽收口在 memory 包的 SaveMemory 单点：无论从哪条链路
		// 写入，对话里出现过的 API Key、token 都不会被永久保存。
		// filename 传空串：同名即同一记忆，由 SaveMemory 按 name 覆盖。
		saved, err := t.mem.SaveMemory("", name, description, body)
		if err != nil {
			return toolError(err)
		}
		return fmt.Sprintf("Saved memory %q as %s", name, saved), ToolStatusSuccess

	case "delete":
		if name == "" {
			return "Error: 'name' is required for delete", ToolStatusError
		}
		// 与 memory.slugify 同一套白名单规则，避免按 name 定位时
		// 造出含路径分隔符的标识。
		target := textutil.Slugify(name, "memory", 80)
		if err := t.mem.DeleteMemory(target); err != nil {
			return toolError(err)
		}
		return fmt.Sprintf("Deleted memory %s", target), ToolStatusSuccess

	default:
		return fmt.Sprintf("Error: unknown action %q (use upsert or delete)", action), ToolStatusError
	}
}
