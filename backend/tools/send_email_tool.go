package tools

import (
	"errors"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// EmailSender 是发信端口：组装根注入真实 SMTP 发信器，
// 工具层不反向依赖配置域或 mailer 包，便于测试注入桩。
type EmailSender interface {
	Send(to, subject, body string) error
}

// EmailSenderFunc 把函数适配为 EmailSender（测试与轻量注入用）。
type EmailSenderFunc func(to, subject, body string) error

func (f EmailSenderFunc) Send(to, subject, body string) error { return f(to, subject, body) }

// sendEmailToolDescription 是工具的人类可读描述，Definition 与 Description 共用。
const sendEmailToolDescription = "Send an email through the user's configured SMTP account. " +
	"Use it only when the user explicitly asks to send email or a scheduled task requires an email result. " +
	"Provide the recipient address, a subject, and a plain-text body."

type sendEmailParams struct {
	To      string `json:"to"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// SendEmailTool 通过用户配置的 SMTP 发送邮件。
type SendEmailTool struct {
	send EmailSender
}

// NewSendEmailTool 创建 send_email 工具。
func NewSendEmailTool(send EmailSender) *SendEmailTool {
	return &SendEmailTool{send: send}
}

// Name 返回工具名称。
func (t *SendEmailTool) Name() string { return "send_email" }

// Description 返回工具的人类可读描述。
func (t *SendEmailTool) Description() string { return sendEmailToolDescription }

// Definition 返回 OpenAI function tool 定义。
func (t *SendEmailTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("send_email", sendEmailToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"to": map[string]any{
				"type":        "string",
				"description": "Recipient email address.",
			},
			"subject": map[string]any{
				"type":        "string",
				"description": "Email subject line.",
			},
			"body": map[string]any{
				"type":        "string",
				"description": "Plain-text email body.",
			},
		},
		"required": []string{"to", "subject", "body"},
	})
}

// Execute 解析参数并发送邮件；发送失败作为可重试错误文本回给模型。
func (t *SendEmailTool) Execute(args string) (string, ToolStatus) {
	params, errMsg, errSt := parseToolArgs[sendEmailParams](args)
	if errSt == ToolStatusError {
		return errMsg, errSt
	}
	to := strings.TrimSpace(params.To)
	subject := strings.TrimSpace(params.Subject)
	body := strings.TrimSpace(params.Body)
	if to == "" {
		return toolError(errors.New("send_email: 'to' is required"))
	}
	if subject == "" {
		return toolError(errors.New("send_email: 'subject' is required"))
	}
	if body == "" {
		return toolError(errors.New("send_email: 'body' is required"))
	}
	if t.send == nil {
		return toolError(errors.New("send_email: email sender unavailable"))
	}
	if err := t.send.Send(to, subject, body); err != nil {
		return toolError(fmt.Errorf("send_email: %w", err))
	}
	return fmt.Sprintf("Email sent to %s (subject: %s)", to, subject), ToolStatusSuccess
}
