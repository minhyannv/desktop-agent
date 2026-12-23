package agent

import (
	"fmt"
	"strings"

	"desktop-agent/backend/config"

	"github.com/openai/openai-go/v3"
)

// Attachment 是用户随消息提交的一份附件：
// 图片以 data URL 形式交给支持视觉的模型，文本文件以内嵌文本块加入消息。
type Attachment struct {
	Name         string
	ImageDataURL string
	Text         string
}

// buildUserMessage 把用户输入与附件组装成 LLM user 消息。
// 返回消息与展示给用户/落档的 prompt 文本。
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
			display += "\n[附件: " + strings.Join(names, ", ") + "]"
		}
	}
	return display
}

func buildUserMessage(input string, atts []Attachment, vision bool) (openai.ChatCompletionMessageParamUnion, string) {
	display := attachmentDisplay(input, atts)
	var text strings.Builder
	text.WriteString(display)
	var images []Attachment
	for _, a := range atts {
		if a.ImageDataURL != "" {
			images = append(images, a)
			continue
		}
		if a.Text != "" {
			fmt.Fprintf(&text, "\n\n<attachment name=%q>\n%s\n</attachment>", a.Name, a.Text)
		}
	}
	if len(images) == 0 {
		return openai.UserMessage(text.String()), display
	}
	if !vision {
		text.WriteString("\n\n[图片附件未发送：当前模型未启用视觉输入，可在设置页模型高级参数中开启]")
		return openai.UserMessage(text.String()), display
	}
	parts := []openai.ChatCompletionContentPartUnionParam{
		openai.TextContentPart(text.String()),
	}
	for _, a := range images {
		parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
			URL: a.ImageDataURL,
		}))
	}
	return openai.UserMessage(parts), display
}

// recordUsageFor 把一次成功的 LLM 响应计入统计（模型未配置单价时成本为 0）。
func (a *Agent) recordUsageFor(model string, cfg *config.ModelConfig, resp *openai.ChatCompletion) {
	if a == nil || a.usage == nil || resp == nil {
		return
	}
	u := resp.Usage
	var mc config.ModelConfig
	if cfg != nil {
		mc = *cfg
	} else if a.cfg != nil {
		mc = a.currentLLMInfo().Active
	}
	cached := u.PromptTokensDetails.CachedTokens
	if cached > u.PromptTokens {
		cached = u.PromptTokens
	}
	uncached := u.PromptTokens - cached
	cachePrice := mc.CacheInputPrice
	if cachePrice <= 0 {
		cachePrice = mc.InputPrice
	}
	cost := (float64(uncached)*mc.InputPrice + float64(cached)*cachePrice +
		float64(u.CompletionTokens)*mc.OutputPrice) / 1_000_000
	a.usage.Record(a.currentSessionID(), model, u.PromptTokens, u.CompletionTokens, cached, cost)
}

// recordUsage 是主循环的统计入口：模型配置取本回合绑定快照。
func (a *Agent) recordUsage(st *turnState, resp *openai.ChatCompletion) {
	if st == nil {
		return
	}
	a.recordUsageFor(st.model, &st.modelConfig, resp)
}
