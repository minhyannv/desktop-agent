package agent

import (
	"strings"

	"github.com/openai/openai-go/v3"

	"desktop-agent/backend/errcode"
)

// Attachment 是用户随消息提交的一份图片附件：以 data URL 形式交给支持视觉的模型。
type Attachment struct {
	Name         string
	ImageDataURL string
	Path         string // 可选：原始文件绝对路径，落档到 TurnSummary 供重试恢复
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
// 非视觉模型携带图片时明确报错，绝不静默丢弃附件。
func buildUserMessage(input string, atts []Attachment, vision bool) (openai.ChatCompletionMessageParamUnion, string, error) {
	display := attachmentDisplay(input, atts)
	images := make([]Attachment, 0, len(atts))
	for _, a := range atts {
		if a.ImageDataURL != "" {
			images = append(images, a)
		}
	}
	if len(images) > 0 && !vision {
		return openai.ChatCompletionMessageParamUnion{}, display, errcode.New(errcode.ErrModelDoesNotSupportImages)
	}
	text := display
	if len(images) == 0 {
		return openai.UserMessage(text), display, nil
	}
	parts := []openai.ChatCompletionContentPartUnionParam{
		openai.TextContentPart(text),
	}
	for _, a := range images {
		parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
			URL: a.ImageDataURL,
		}))
	}
	return openai.UserMessage(parts), display, nil
}
