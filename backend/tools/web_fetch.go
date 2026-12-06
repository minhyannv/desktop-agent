package tools

// web_fetch 工具：把公开网页抓成可读文本，零配置、不需要搜索服务或 API Key。

import (
	"errors"
	"net/http"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// webFetchToolDescription 是工具的人类可读描述，Definition 与 Description 共用。
const webFetchToolDescription = "Fetch a public web page and return its readable text. Use it to read documentation or a page the user gives you. Only absolute http/https URLs on port 80/443 are accepted; private, loopback and cloud-metadata addresses are rejected, redirects are limited to 5 hops, and the response is capped at 512KB."

type webFetchParams struct {
	URL string `json:"url"`
}

// WebFetchTool 抓取公开网页。client 单独持有，便于测试替换传输层；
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
	params, errMsg, errSt := parseToolArgs[webFetchParams](args)
	if errSt == ToolStatusError {
		return errMsg, errSt
	}
	if params.URL == "" {
		return toolError(errors.New("web_fetch: url 不能为空"))
	}
	out, err := fetchWebPage(t.client, params.URL)
	if err != nil {
		return toolError(err)
	}
	return out, ToolStatusSuccess
}
