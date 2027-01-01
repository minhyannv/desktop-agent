package tools

import (
	"context"
	"fmt"
	"net/http"

	"desktop-agent/backend/errcode"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// webFetchToolDescription 是工具的人类可读描述，Definition 与 Description 共用。
var webFetchToolDescription = fmt.Sprintf("Fetch a public web page and return its readable text. Use it to read documentation or a page the user gives you. Only public http/https URLs are accepted; private, loopback and cloud-metadata addresses are rejected. The returned text is capped at about %d characters.", webFetchMaxText)

type webFetchParams struct {
	URL string `json:"url"`
}

// WebFetchTool 抓取公开网页。client 单独持有，便于测试替换传输层。
// 校验规则始终在 web_http.go，不随 client 变化。
type WebFetchTool struct {
	client *http.Client
}

// NewWebFetchTool 创建带公网访问约束的 web_fetch 工具。
func NewWebFetchTool() *WebFetchTool {
	return &WebFetchTool{client: newWebFetchClient()}
}

// Name 返回工具名称。
func (t *WebFetchTool) Name() string { return "web_fetch" }

// Description 返回工具的人类可读描述。
func (t *WebFetchTool) Description() string { return webFetchToolDescription }

// Definition 返回 OpenAI function tool 定义。
func (t *WebFetchTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("web_fetch", webFetchToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"url": map[string]any{
				"type":        "string",
				"description": "Absolute http/https URL to fetch, e.g. https://example.com/docs.",
			},
		},
		"required": []string{"url"},
	})
}

// Execute 抓取网页；任何失败都作为可重试的错误文本回给模型，回合不中断。
func (t *WebFetchTool) Execute(args string) (string, ToolStatus) {
	return t.ExecuteWithContext(context.Background(), args)
}

// ExecuteWithContext 实现 ContextTool：用户 Stop / Shutdown 取消回合 ctx 时立即中止在途 HTTP 请求。
func (t *WebFetchTool) ExecuteWithContext(ctx context.Context, args string) (string, ToolStatus) {
	params, err := parseToolArgs[webFetchParams](args)
	if err != nil {
		return toolError(err)
	}
	if params.URL == "" {
		return toolError(errcode.New(errcode.ErrWebFetchUrlIsRequired))
	}
	out, err := fetchWebPageWithContext(ctx, t.client, params.URL)
	if err != nil {
		return toolError(err)
	}
	return out, ToolStatusSuccess
}
