package tools

import (
	"context"
	"sort"

	"github.com/openai/openai-go/v3"
)

// ToolStatus 表示工具执行结果状态。
// 调用方据此上报 tool_end 事件与回合摘要，不再从输出文本猜结果。
type ToolStatus string

const (
	ToolStatusSuccess ToolStatus = "success" // 成功（输出可能为空或提示性文本）
	ToolStatusError   ToolStatus = "error"   // 失败（输出为错误原因，模型可据此重试）
)

// Tool 是所有工具的抽象接口。
// 每个工具同时提供 OpenAI function schema 定义和执行逻辑，
// 实现定义与执行的内聚。
type Tool interface {
	// Name 返回工具名称（对应 function name）。
	Name() string
	// Description 返回工具的人类可读描述，与 Definition 中声明的一致。
	Description() string
	// Definition 返回 OpenAI function tool 定义。
	Definition() openai.ChatCompletionToolUnionParam
	// Execute 根据 JSON 参数字符串执行工具，返回结果字符串与执行状态。
	Execute(args string) (string, ToolStatus)
}

// WorkspacePathTool 由按路径访问文件系统的工作区工具实现（read/write/edit）。
// allowOutside 是本次调用的「工作区外访问已获用户批准」许可：由权限 hook 写入
// 调用上下文、经 Agent 按次传入（见 ExecuteTool），不存放在工具单例上 ——
// 工具被并发共享。未获许可时按 SafePath 硬性拒绝越界路径。
type WorkspacePathTool interface {
	Tool
	ExecuteWithOutside(args string, allowOutside bool) (string, ToolStatus)
}

// ContextTool 是可选接口：需要回合 ctx 的工具（如等待用户点选的 ask_user）
// 实现它，ExecuteTool 改走带 ctx 的分支。其余工具不必改动接口签名。
// 没有 ctx 就无法在 Stop / Shutdown 时解除阻塞等待，所以这条分支不能省。
type ContextTool interface {
	Tool
	ExecuteWithContext(ctx context.Context, args string) (string, ToolStatus)
}

// ExecuteTool 执行一次工具调用：
//   - ContextTool 带回合 ctx（等待用户点选的工具据此在取消时立即返回）；
//   - 路径类工具带上本次调用的工作区外访问许可；
//   - 其余工具走原来的 Execute。
func ExecuteTool(ctx context.Context, tool Tool, args string, allowOutside bool) (string, ToolStatus) {
	if ct, ok := tool.(ContextTool); ok {
		return ct.ExecuteWithContext(ctx, args)
	}
	if pt, ok := tool.(WorkspacePathTool); ok {
		return pt.ExecuteWithOutside(args, allowOutside)
	}
	return tool.Execute(args)
}

// ToolRegistry 管理已注册的工具，提供按名称查找和批量导出定义的能力。
type ToolRegistry struct {
	tools map[string]Tool // 已注册工具的名称到实例映射
}

// NewToolRegistry 创建空注册表。
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{tools: make(map[string]Tool)}
}

// Register 注册一个工具。
func (r *ToolRegistry) Register(t Tool) {
	r.tools[t.Name()] = t
}

// Clone 返回注册表的浅拷贝：工具实例共享，名称映射独立。
// 供每个 Agent 在共享工具集上覆盖自己的 todo_write 等有状态工具，
// 避免主对话与 cron 子代理互相写入对方的计划存储。
func (r *ToolRegistry) Clone() *ToolRegistry {
	out := NewToolRegistry()
	if r == nil {
		return out
	}
	for name, t := range r.tools {
		out.tools[name] = t
	}
	return out
}

// Get 按名称查找工具，找不到返回 nil。
func (r *ToolRegistry) Get(name string) Tool {
	return r.tools[name]
}

// Definitions 返回所有工具的 OpenAI 定义列表，用于传入 API 请求。
func (r *ToolRegistry) Definitions() []openai.ChatCompletionToolUnionParam {
	defs := make([]openai.ChatCompletionToolUnionParam, 0, len(r.tools))
	for _, t := range r.tools {
		defs = append(defs, t.Definition())
	}
	return defs
}

// Names 返回所有已注册工具的名称列表（无序）。
func (r *ToolRegistry) Names() []string {
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	return names
}

// ToolInfo 是工具的只读快照（UI 展示用）。
type ToolInfo struct {
	Name        string
	Description string
	Enabled     bool // 是否启用（由 facade 按配置填充）
}

// Snapshot 返回已注册工具的名称与描述（按名称排序）。
func (r *ToolRegistry) Snapshot() []ToolInfo {
	infos := make([]ToolInfo, 0, len(r.tools))
	for _, t := range r.tools {
		infos = append(infos, ToolInfo{Name: t.Name(), Description: t.Description()})
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })
	return infos
}
