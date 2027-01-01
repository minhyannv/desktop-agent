package hooks // 用户可配置脚本 hook：从配置读取外部命令，在固定事件点同步执行。
// 内置安全 hook（权限审批、硬拒绝、敏感词拦截）始终先于脚本运行且不可被脚本绕过；
// 脚本只作为追加层：阻塞事件返回非空原因时短路，观察事件只记录结果。
import (
	"regexp"
	"strings"

	"desktop-agent/backend/errcode"
)

// 脚本 hook 支持的事件名（与 HookSystem 的 Trigger 事件一一对应）。
const (
	ScriptEventUserPromptSubmit = "UserPromptSubmit"
	ScriptEventPreToolUse       = "PreToolUse"
	ScriptEventPostToolUse      = "PostToolUse"
	ScriptEventStop             = "Stop"
	ScriptEventSessionStart     = "SessionStart"
	ScriptEventSessionEnd       = "SessionEnd"
	ScriptEventPreCompact       = "PreCompact"
	ScriptEventSubagentStop     = "SubagentStop"
)

// 脚本失败处理策略：默认 fail-closed，可配置 allow 对齐主流默认 fail-open。
const (
	ScriptFailureBlock = "block"
	ScriptFailureAllow = "allow"
)

// 脚本超时边界：未配置/非法时取默认值，过大值收敛到上限，避免卡死回合。
const (
	DefaultScriptTimeoutSeconds = 10
	MaxScriptTimeoutSeconds     = 300
)

// 脚本输入输出缓冲上限：外部脚本不可信任，避免无限输出占满内存。
const (
	maxScriptCaptureBytes = 64 << 10 // 单路输出最多保留尾部 64KB
	maxScriptOutputBytes  = 1 << 20  // 传给 PostToolUse 脚本的 output 上限 1MB
)

// ScriptHookConfig 是一条用户脚本 hook 配置（持久化于 config.json 的 hooks 段）。
// 默认直接经 exec 启动（不经过 shell）；Shell=true 时按主流产品习惯交给系统 shell 执行。
type ScriptHookConfig struct {
	Event          string   `json:"event"`                    // UserPromptSubmit / PreToolUse / PostToolUse / Stop / SessionStart / SessionEnd / PreCompact / SubagentStop
	Command        string   `json:"command"`                  // 可执行文件路径或命令；Shell=true 时为 shell 命令字符串
	Args           []string `json:"args,omitempty"`           // 传给可执行文件的参数（Shell=true 时追加到命令后）
	Matcher        string   `json:"matcher,omitempty"`        // 匹配过滤：纯工具名列表（支持 Claude 别名与 , | 分隔）或正则；空或 * 匹配全部
	Shell          bool     `json:"shell,omitempty"`          // 是否经系统 shell 执行 command
	OnFailure      string   `json:"onFailure,omitempty"`      // 失败策略：block（默认，fail-closed）/ allow（fail-open；退出码 2 仍拦截）
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"` // 超时秒数（留空/<=0 默认 10，最大 300）
}

// NormalizeScriptFailurePolicy 规范化失败策略；空值取默认 block，未知值返回空串。
func NormalizeScriptFailurePolicy(policy string) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "", ScriptFailureBlock:
		return ScriptFailureBlock
	case ScriptFailureAllow:
		return ScriptFailureAllow
	default:
		return ""
	}
}

// hookOutputFields 是顶层输出与 hookSpecificOutput 共用的决策字段，
// 两个结构按各自的 JSON 契约内嵌它（避免公共字段重复声明与手工对齐）。
type hookOutputFields struct {
	AdditionalContext      string         `json:"additionalContext,omitempty"`
	AdditionalContextSnake string         `json:"additional_context,omitempty"` // Agent Plugins / Codex 下划线别名
	UpdatedInput           map[string]any `json:"updatedInput,omitempty"`
	UpdatedToolOutput      any            `json:"updatedToolOutput,omitempty"`
	UpdatedOutput          any            `json:"updatedOutput,omitempty"`
	UpdatedMCPToolOutput   any            `json:"updatedMCPToolOutput,omitempty"`
}

// ScriptHookOutput 是脚本 stdout 可选返回的 JSON 决策结构，
// 兼容常见 agent hooks 约定（decision=block/approve、hookSpecificOutput.permissionDecision 等）。
type ScriptHookOutput struct {
	Decision           string                 `json:"decision,omitempty"`
	Reason             string                 `json:"reason,omitempty"`
	Continue           *bool                  `json:"continue,omitempty"`
	StopReason         string                 `json:"stopReason,omitempty"`
	HookSpecificOutput *ScriptHookSpecificOut `json:"hookSpecificOutput,omitempty"`
	hookOutputFields
}

// ScriptHookSpecificOut 是 hookSpecificOutput 字段的结构化决策。
type ScriptHookSpecificOut struct {
	HookEventName            string `json:"hookEventName,omitempty"`
	PermissionDecision       string `json:"permissionDecision,omitempty"`
	PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
	hookOutputFields
}

// NormalizeScriptEvent 把事件名规范为约定大小写；未知事件返回空串。
// 容忍大小写、连字符和下划线差异（例如 pre_tool_use / PreToolUse）。
func NormalizeScriptEvent(event string) string {
	key := strings.ToLower(strings.TrimSpace(event))
	key = strings.NewReplacer("_", "", "-", "").Replace(key)
	switch key {
	case "userpromptsubmit":
		return ScriptEventUserPromptSubmit
	case "pretooluse":
		return ScriptEventPreToolUse
	case "posttooluse":
		return ScriptEventPostToolUse
	case "stop":
		return ScriptEventStop
	case "sessionstart":
		return ScriptEventSessionStart
	case "sessionend":
		return ScriptEventSessionEnd
	case "precompact":
		return ScriptEventPreCompact
	case "subagentstop":
		return ScriptEventSubagentStop
	default:
		return ""
	}
}

// NormalizeScriptHookConfig 校验并规范化单条脚本 hook 配置（配置保存/加载共用）：
// 事件名归一、命令非空、matcher 语法合法（纯工具名列表或正则）、失败策略合法、超时取默认/上限；
// Shell=true 时额外执行平台相关的命令/参数安全校验（Windows cmd.exe 转义边界）。
func NormalizeScriptHookConfig(cfg ScriptHookConfig) (ScriptHookConfig, error) {
	rawEvent := cfg.Event
	cfg.Event = NormalizeScriptEvent(cfg.Event)
	if cfg.Event == "" {
		return cfg, errcode.Errorf(errcode.ErrUnknownEventSupportedUserpromptsubmitPretoolusePosttooluseStopSessionstartSessionendPrecompactSubagentstop, rawEvent)
	}
	cfg.Command = strings.TrimSpace(cfg.Command)
	if cfg.Command == "" {
		return cfg, errcode.Errorf(errcode.ErrCommandIsRequired)
	}
	cfg.Matcher = strings.TrimSpace(cfg.Matcher)
	if cfg.Matcher != "" && cfg.Matcher != "*" {
		if _, err := regexp.Compile(cfg.Matcher); err != nil {
			return cfg, errcode.Errorf(errcode.ErrInvalidMatcherRegex, err)
		}
	}
	rawFailure := cfg.OnFailure
	cfg.OnFailure = NormalizeScriptFailurePolicy(cfg.OnFailure)
	if cfg.OnFailure == "" {
		return cfg, errcode.Errorf(errcode.ErrUnknownFailurePolicySupportedBlockAllow, rawFailure)
	}
	if cfg.TimeoutSeconds < 0 {
		return cfg, errcode.Errorf(errcode.ErrTimeoutSecondsCannotBeNegative)
	}
	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = DefaultScriptTimeoutSeconds
	}
	if cfg.TimeoutSeconds > MaxScriptTimeoutSeconds {
		cfg.TimeoutSeconds = MaxScriptTimeoutSeconds
	}
	cfg.Args = append([]string(nil), cfg.Args...)
	if cfg.Shell {
		if err := ValidateShellHook(cfg.Command, cfg.Args); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

// ScriptHookProvider 返回当前生效的脚本 hook 配置快照（调用方可在保存配置后热更新）。
type ScriptHookProvider func() []ScriptHookConfig

// scriptHookInput 是传给脚本 stdin 的 JSON 载荷。
// 同时输出本项目字段与主流产品的常用字段别名（hook_event_name / tool_name / tool_input / tool_use_id / tool_response）。
type scriptHookInput struct {
	Event                string         `json:"event"`
	HookEventName        string         `json:"hook_event_name,omitempty"`
	SessionID            string         `json:"session_id,omitempty"`
	Prompt               string         `json:"prompt,omitempty"`
	Tool                 string         `json:"tool,omitempty"`
	ToolName             string         `json:"tool_name,omitempty"`
	ToolCallID           string         `json:"toolCallId,omitempty"`
	ToolUseID            string         `json:"tool_use_id,omitempty"`
	Input                map[string]any `json:"input,omitempty"`
	ToolInput            map[string]any `json:"tool_input,omitempty"`
	Cwd                  string         `json:"cwd,omitempty"`
	Output               string         `json:"output,omitempty"`
	ToolResponse         string         `json:"tool_response,omitempty"`
	OutputTruncated      bool           `json:"outputTruncated,omitempty"`
	LastAssistantMessage string         `json:"last_assistant_message,omitempty"`
	Source               string         `json:"source,omitempty"`
	Reason               string         `json:"reason,omitempty"`
	Model                string         `json:"model,omitempty"`
	Trigger              string         `json:"trigger,omitempty"`
	CustomInstructions   string         `json:"custom_instructions,omitempty"`
	AgentID              string         `json:"agent_id,omitempty"`
	AgentType            string         `json:"agent_type,omitempty"`
	StopHookActive       bool           `json:"stop_hook_active,omitempty"`
}

// scriptHookPayload 补齐公共字段与主流别名。
func scriptHookPayload(h *HookSystem, event string) scriptHookInput {
	return scriptHookInput{
		Event:         event,
		HookEventName: event,
		SessionID:     h.CurrentSessionID(),
	}
}

// scriptToolPayload 填充一次工具调用的公共字段与主流产品字段别名。
func scriptToolPayload(base scriptHookInput, tc *ToolCallCtx, cwd string) scriptHookInput {
	base.Tool = tc.Name
	base.ToolName = tc.Name
	base.ToolCallID = tc.ID
	base.ToolUseID = tc.ID
	base.Input = tc.Input
	base.ToolInput = tc.Input
	base.Cwd = cwd
	return base
}

// normalizeScriptHookRuntime 兜底规范化运行时拿到的手工构造配置。
func normalizeScriptHookRuntime(cfg ScriptHookConfig) ScriptHookConfig {
	cfg.Event = NormalizeScriptEvent(cfg.Event)
	cfg.Command = strings.TrimSpace(cfg.Command)
	cfg.Matcher = strings.TrimSpace(cfg.Matcher)
	cfg.OnFailure = NormalizeScriptFailurePolicy(cfg.OnFailure)
	cfg.Args = append([]string(nil), cfg.Args...)
	if cfg.TimeoutSeconds <= 0 {
		cfg.TimeoutSeconds = DefaultScriptTimeoutSeconds
	}
	if cfg.TimeoutSeconds > MaxScriptTimeoutSeconds {
		cfg.TimeoutSeconds = MaxScriptTimeoutSeconds
	}
	return cfg
}
