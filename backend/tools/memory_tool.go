package tools

// memory_write 工具：把「值不值得记、什么时候记」的判断权交还主模型。
//
// 后台提取流水线（memory.ExtractMemories）保留为兜底：用户明确说
// 「记住 / 忘掉 / 改成…」时模型当场落盘，不必等固定的 3 回合门控；本回合
// 显式写入成功后，Agent 会跳过回合末的后台提取与合并，避免压缩前旧快照
// 覆盖权威内容或复活刚删除的记忆（见 agent.maybeExtractMemories）。
// 存储骨架完全由程序持有（slug 白名单、0600 原子写、索引重建），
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
	// SaveMemory 新建或覆盖一条记忆；filename 为空表示按 name 生成文件名，
	// 非空表示编辑既有文件（改名时删除旧文件）。返回落盘文件名。
	SaveMemory(filename, name, description, body string) (string, error)
	// DeleteMemory 按文件名删除一条记忆。
	DeleteMemory(filename string) error
}

// MemoryWriteTool 实现 cross-session 记忆的显式写入工具。
type MemoryWriteTool struct {
	mem MemoryWriter
}

// memoryWriteParams 定义 memory_write 接收的参数。
type memoryWriteParams struct {
	Action      string `json:"action"`      // upsert / delete
	Name        string `json:"name"`        // 稳定的 kebab-case 标识
	Description string `json:"description"` // 一行摘要（进索引）
	Body        string `json:"body"`        // 完整正文
	Filename    string `json:"filename"`    // 可选：既有文件名（改名/删除时用）
}

// NewMemoryWriteTool 创建绑定记忆系统的 memory_write 工具。
func NewMemoryWriteTool(mem MemoryWriter) *MemoryWriteTool {
	return &MemoryWriteTool{mem: mem}
}

// memoryWriteToolDescription 与 Definition 共用，必须讲清「何时写、何时不写」
// 以及同名覆盖语义，否则模型会在每回合都写、或纠正偏好时留下两条矛盾记忆。
const memoryWriteToolDescription = "Persist a durable fact across sessions with the memory_write tool. " +
	"Call it immediately when the user says 'remember', 'forget', or corrects a previously stated preference; " +
	"also use it for stable preferences, project constraints, and feedback the user confirms. " +
	"Reuse the SAME name to update an existing memory: it overwrites the file instead of creating a conflicting copy. " +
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
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        "memory_write",
		Description: openai.String(memoryWriteToolDescription),
		Parameters: shared.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"upsert", "delete"},
					"description": "'upsert' to create or update, 'delete' to remove. Defaults to upsert when omitted.",
				},
				"name": map[string]any{
					"type":        "string",
					"description": "Stable kebab-case id, e.g. 'user-preference-indentation'. Reuse the exact same name when updating so it overwrites in place.",
				},
				"description": map[string]any{
					"type":        "string",
					"description": "One-line summary shown in the memory index. Required for upsert.",
				},
				"body": map[string]any{
					"type":        "string",
					"description": "Full detail in markdown. Required for upsert.",
				},
				"filename": map[string]any{
					"type":        "string",
					"description": "Optional existing filename from the index, e.g. 'user-preference-indentation.md'. Pass when renaming a memory, or to delete by exact filename.",
				},
			},
			"required": []string{"name"},
		},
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
	filename := strings.TrimSpace(params.Filename)

	switch action {
	// 空 action 视为 upsert：模型漏传时不会误删，是最安全的默认值。
	case "", "upsert", "create", "update", "save":
		if name == "" {
			return "Error: 'name' is required for upsert", ToolStatusError
		}
		if description == "" || body == "" {
			return "Error: 'description' and 'body' are required for upsert", ToolStatusError
		}
		// 显式写入与后台提取走同一套凭据遮蔽：对话里出现过的 API Key、
		// token 不得被永久保存在 ~/.desktop-agent/.memory/ 下。
		description = textutil.RedactSecretPatterns(description)
		body = textutil.RedactSecretPatterns(body)
		saved, err := t.mem.SaveMemory(filename, name, description, body)
		if err != nil {
			return fmt.Sprintf("Error: %v", err), ToolStatusError
		}
		return fmt.Sprintf("Saved memory %q as %s", name, saved), ToolStatusSuccess

	case "delete", "remove", "forget":
		target := filename
		if target == "" {
			if name == "" {
				return "Error: 'name' or 'filename' is required for delete", ToolStatusError
			}
			// 与 memory.slugify 同一套白名单规则，避免按 name 定位时
			// 造出含路径分隔符的文件名。
			target = textutil.Slugify(name, "memory", 80) + ".md"
		}
		if err := t.mem.DeleteMemory(target); err != nil {
			return fmt.Sprintf("Error: %v", err), ToolStatusError
		}
		return fmt.Sprintf("Deleted memory %s", target), ToolStatusSuccess

	default:
		return fmt.Sprintf("Error: unknown action %q (use upsert or delete)", action), ToolStatusError
	}
}
