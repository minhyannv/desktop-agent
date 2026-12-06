package tools

// ask_user 工具：模型拿不准时给用户出一道选择题（2~4 个选项，无自由文本）。
// 这是唯一需要等待人回复的内置工具，因此实现 ContextTool 拿回合 ctx：
// Stop / Shutdown / 关窗时必须立即解除阻塞，不能把回合 goroutine 挂死。

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

const askUserToolDescription = "Ask the user to pick one option when you cannot decide safely on your own. Provide 2 to 4 short, mutually exclusive options; the user can only choose one of them or dismiss the question. Do not use this tool for permission requests. If it reports that asking is unavailable (unattended run), continue using the information you already have instead of retrying."

const (
	askUserMinOptions   = 2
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
// 返回值依次为：用户选中的选项、是否未作答、通道是否可用。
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
				"minItems":    askUserMinOptions,
				"maxItems":    askUserMaxOptions,
				"description": "2 to 4 short, mutually exclusive choices. The user cannot type a free-form answer.",
			},
		},
		"required": []string{"question", "options"},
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
	params, errMsg, errSt := parseToolArgs[askUserParams](args)
	if errSt == ToolStatusError {
		return errMsg, errSt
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
	return fmt.Sprintf("用户选择：%s", answer), ToolStatusSuccess
}

// validateAskUserParams 就地规范化并校验；选项去重，避免用户看到两个
// 文案相同、语义却无法区分的按钮。
func validateAskUserParams(p *askUserParams) error {
	p.Question = strings.TrimSpace(p.Question)
	if p.Question == "" {
		return errors.New("ask_user: question 不能为空")
	}
	if len([]rune(p.Question)) > askUserMaxQuestion {
		return fmt.Errorf("ask_user: question 不能超过 %d 字符", askUserMaxQuestion)
	}
	if len(p.Options) < askUserMinOptions || len(p.Options) > askUserMaxOptions {
		return fmt.Errorf("ask_user: options 必须是 %d~%d 个", askUserMinOptions, askUserMaxOptions)
	}
	seen := make(map[string]bool, len(p.Options))
	for i, opt := range p.Options {
		p.Options[i] = strings.TrimSpace(opt)
		if p.Options[i] == "" {
			return errors.New("ask_user: 选项不能为空")
		}
		if len([]rune(p.Options[i])) > askUserMaxOptionLen {
			return fmt.Errorf("ask_user: 选项 %q 超过 %d 字符", p.Options[i], askUserMaxOptionLen)
		}
		if seen[p.Options[i]] {
			return fmt.Errorf("ask_user: 选项 %q 重复", p.Options[i])
		}
		seen[p.Options[i]] = true
	}
	return nil
}
