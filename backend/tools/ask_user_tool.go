package tools

import (
	"context"
	"strings"

	"desktop-agent/backend/errcode"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

const askUserToolDescription = "Ask the user a question when you cannot decide safely on your own. You may provide 0 to 4 short options as quick picks; without options the user gets a free-text box. The user can pick an option, type a free-form answer, or dismiss without answering. Do not use this tool for permission requests. If it reports that asking is unavailable (unattended run), continue using the information you already have instead of retrying."

const (
	askUserMaxOptions   = 4
	askUserMaxQuestion  = 500 // 字符
	askUserMaxOptionLen = 80  // 字符
)

const (
	askUserUnavailableText = "用户询问不可用（当前无人值守或未接入界面）：请基于已有信息继续，不要重复调用 ask_user。"
	askUserCancelledText   = "用户未作答：请基于已有信息继续。"
)

type askUserParams struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

// AskUserFunc 是工具层依赖的询问端口：由组装根把 hooks.HookSystem.AskUser
// 适配后注入，tools 包不反向依赖 hooks。
// 返回值依次为：已经拼好前缀的答复文本（"用户选择：X" 或 "用户答复：X"）、
// 是否未作答、通道是否可用。文案前缀由适配层决定，工具层只做透传。
type AskUserFunc func(ctx context.Context, question string, options []string) (string, bool, bool)

// AskUserTool 提供 ask_user 工具。
type AskUserTool struct {
	ask AskUserFunc
}

// NewAskUserTool 创建工具；ask 为 nil 时所有调用都明确降级为「无法询问」。
func NewAskUserTool(ask AskUserFunc) *AskUserTool {
	return &AskUserTool{ask: ask}
}

// Name 返回工具名称。
func (t *AskUserTool) Name() string { return "ask_user" }

// Description 返回工具的人类可读描述。
func (t *AskUserTool) Description() string { return askUserToolDescription }

// Definition 返回 OpenAI function tool 定义。
func (t *AskUserTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("ask_user", askUserToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"question": map[string]any{
				"type":        "string",
				"description": "The question to show the user. Keep it short and concrete.",
			},
			"options": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"maxItems":    askUserMaxOptions,
				"description": "Optional 0 to 4 short options as quick picks. Omit to let the user answer in free text; even with options the user may type their own answer.",
			},
		},
		"required": []string{"question"},
	})
}

// Execute 是绕过 ExecuteTool 的调用路径上的兜底；正常回合经 ExecuteTool
// 走 ExecuteWithContext，才有可取消的回合 ctx。
func (t *AskUserTool) Execute(args string) (string, ToolStatus) {
	return t.ExecuteWithContext(context.Background(), args)
}

// ExecuteWithContext 校验参数后等待用户点选。所有降级路径都返回可继续的
// tool result（ToolStatusSuccess）：工具没坏，只是这次问不到人，模型应继续。
func (t *AskUserTool) ExecuteWithContext(ctx context.Context, args string) (string, ToolStatus) {
	params, err := parseToolArgs[askUserParams](args)
	if err != nil {
		return toolError(err)
	}
	if err := validateAskUserParams(&params); err != nil {
		return toolError(err)
	}
	if t.ask == nil {
		return askUserUnavailableText, ToolStatusSuccess
	}

	answer, cancelled, ok := t.ask(ctx, params.Question, params.Options)
	if ctx.Err() != nil {
		return askUserCancelledText, ToolStatusSuccess
	}
	if !ok {
		return askUserUnavailableText, ToolStatusSuccess
	}
	if cancelled {
		return askUserCancelledText, ToolStatusSuccess
	}
	// answer 由适配层拼好前缀（选项 → "用户选择：X"，自由文本 → "用户答复：X"），
	// 长度上限也在适配层收敛；工具层只透传。
	return answer, ToolStatusSuccess
}

// validateAskUserParams 就地规范化并校验；options 可为空（纯自由文本模式），
// 非空时最多 4 个且去重，避免用户看到两个文案相同、语义无法区分的按钮。
func validateAskUserParams(p *askUserParams) error {
	p.Question = strings.TrimSpace(p.Question)
	if p.Question == "" {
		return errcode.New(errcode.ErrAskUserQuestionIsRequired)
	}
	if len([]rune(p.Question)) > askUserMaxQuestion {
		return errcode.Errorf(errcode.ErrAskUserQuestionCannotExceedCharacters, askUserMaxQuestion)
	}
	if len(p.Options) > askUserMaxOptions {
		return errcode.Errorf(errcode.ErrAskUserAtMostOptions, askUserMaxOptions)
	}
	seen := make(map[string]bool, len(p.Options))
	for i, opt := range p.Options {
		p.Options[i] = strings.TrimSpace(opt)
		if p.Options[i] == "" {
			return errcode.New(errcode.ErrAskUserOptionsCannotBeEmpty)
		}
		if len([]rune(p.Options[i])) > askUserMaxOptionLen {
			return errcode.Errorf(errcode.ErrAskUserOptionExceedsCharacters, p.Options[i], askUserMaxOptionLen)
		}
		if seen[p.Options[i]] {
			return errcode.Errorf(errcode.ErrAskUserDuplicateOption, p.Options[i])
		}
		seen[p.Options[i]] = true
	}
	return nil
}
