package agent

import (
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"
)

// Attachment 是用户随消息提交的一份附件：
// 图片以 data URL 形式交给支持视觉的模型，音频以 base64 交给支持音频输入的模型，
// 文本（含 Word 提取正文）以内嵌文本块加入消息。
type Attachment struct {
	Name         string
	ImageDataURL string
	AudioData    string // base64 编码的音频数据
	AudioFormat  string // "mp3" / "wav"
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
			if strings.TrimSpace(display) != "" {
				display += "\n"
			}
			display += "[附件: " + strings.Join(names, ", ") + "]"
		}
	}
	return display
}

func buildUserMessage(input string, atts []Attachment, vision, audio bool) (openai.ChatCompletionMessageParamUnion, string) {
	display := attachmentDisplay(input, atts)
	var text strings.Builder
	text.WriteString(display)
	var images, audios []Attachment
	for _, a := range atts {
		switch {
		case a.ImageDataURL != "":
			images = append(images, a)
		case a.AudioData != "":
			audios = append(audios, a)
		case a.Text != "":
			fmt.Fprintf(&text, "\n\n<attachment name=%q>\n%s\n</attachment>", a.Name, a.Text)
		}
	}
	if len(images) > 0 && !vision {
		text.WriteString("\n\n[图片附件未发送：当前模型未启用视觉输入，可在设置页模型高级参数中开启]")
		images = nil
	}
	if len(audios) > 0 && !audio {
		text.WriteString("\n\n[音频附件未发送：当前模型未启用音频输入，可在设置页模型高级参数中开启]")
		audios = nil
	}
	if len(images) == 0 && len(audios) == 0 {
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
	for _, a := range audios {
		parts = append(parts, openai.InputAudioContentPart(openai.ChatCompletionContentPartInputAudioInputAudioParam{
			Data: a.AudioData, Format: a.AudioFormat,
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
