package agent

import (
	"strings"

	"github.com/openai/openai-go/v3"
)

// Attachment 是用户随消息提交的一份图片附件：以 data URL 形式交给支持视觉的模型。
type Attachment struct {
	Name         string
	ImageDataURL string
	Path         string // 可选：原始文件绝对路径，落档到 TurnSummary 供重试/编辑恢复
}

// attachmentPaths 提取附件原始路径列表（忽略无来源路径的合成附件）。
func attachmentPaths(atts []Attachment) []string {
	var out []string
	for _, a := range atts {
		if strings.TrimSpace(a.Path) != "" {
			out = append(out, a.Path)
		}
	}
	return out
}

// attachmentDisplay 把附件文件名拼成展示给用户/落档的 prompt 标记。
func attachmentDisplay(input string, atts []Attachment) string {
	display := input
	if len(atts) > 0 {
		names := make([]string, 0, len(atts))
		for _, a := range atts {
			if a.Name != "" {
				names = append(names, a.Name)
			}
		}
		if len(names) > 0 {
			if strings.TrimSpace(display) != "" {
				display += "\n"
			}
			display += "[附件: " + strings.Join(names, ", ") + "]"
		}
	}
	return display
}

// buildUserMessage 把用户输入与图片附件组装成 LLM user 消息。
// 返回消息与带附件标记的文本前缀（供 LLM 文本部分使用）；落档展示文本取纯用户输入。
func buildUserMessage(input string, atts []Attachment, vision bool) (openai.ChatCompletionMessageParamUnion, string) {
	display := attachmentDisplay(input, atts)
	images := make([]Attachment, 0, len(atts))
	for _, a := range atts {
		if a.ImageDataURL != "" {
			images = append(images, a)
		}
	}
	text := display
	if len(images) > 0 && !vision {
		text += "\n\n[图片附件未发送：当前模型未启用视觉输入，可在设置页模型高级参数中开启]"
		images = nil
	}
	if len(images) == 0 {
		return openai.UserMessage(text), display
	}
	parts := []openai.ChatCompletionContentPartUnionParam{
		openai.TextContentPart(text),
	}
	for _, a := range images {
		parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
			URL: a.ImageDataURL,
		}))
	}
	return openai.UserMessage(parts), display
}

// recordUsageFor 把一次成功的 LLM 响应 token 用量计入统计。
func (a *Agent) recordUsageFor(model string, resp *openai.ChatCompletion) {
	if a == nil || a.usage == nil || resp == nil {
		return
	}
	u := resp.Usage
	cached := u.PromptTokensDetails.CachedTokens
	if cached > u.PromptTokens {
		cached = u.PromptTokens
	}
	a.usage.Record(a.currentSessionID(), model, u.PromptTokens, u.CompletionTokens, cached)
}
