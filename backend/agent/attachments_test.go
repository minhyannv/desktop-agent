package agent

import (
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
)

func TestBuildUserMessageImageOnly(t *testing.T) {
	atts := []Attachment{
		{Name: "pic.png", ImageDataURL: "data:image/png;base64,AAAA"},
	}
	msg, display, err := buildUserMessage("explain this", atts, true)
	if err != nil {
		t.Fatalf("vision model buildUserMessage: %v", err)
	}
	if !strings.Contains(display, "pic.png") {
		t.Errorf("display missing attachment name: %q", display)
	}
	if msg.OfUser == nil {
		t.Fatal("expected user message")
	}
	if len(msg.OfUser.Content.OfArrayOfContentParts) != 2 {
		t.Fatalf("vision model should get text + image parts, got %d", len(msg.OfUser.Content.OfArrayOfContentParts))
	}
	textPart := msg.OfUser.Content.OfArrayOfContentParts[0].OfText.Text
	if !strings.Contains(textPart, "explain this") || !strings.Contains(textPart, "pic.png") {
		t.Errorf("text part mismatch: %q", textPart)
	}
	if msg.OfUser.Content.OfArrayOfContentParts[1].OfImageURL == nil ||
		!strings.HasPrefix(msg.OfUser.Content.OfArrayOfContentParts[1].OfImageURL.ImageURL.URL, "data:image/png") {
		t.Errorf("image part missing data URL")
	}

	// 非视觉模型：明确拒绝携带图片，不静默退化为纯文本。
	if _, _, err := buildUserMessage("explain this", atts, false); err == nil ||
		!strings.Contains(err.Error(), "不支持图片输入") {
		t.Fatalf("non-vision model should reject images, got %v", err)
	}

	// 仅带图片不填文字也可发送。
	empty, display, err := buildUserMessage("", atts, true)
	if err != nil {
		t.Fatalf("image-only buildUserMessage: %v", err)
	}
	if display != "[附件: pic.png]" {
		t.Fatalf("image-only display = %q", display)
	}
	if empty.OfUser == nil || len(empty.OfUser.Content.OfArrayOfContentParts) != 2 {
		t.Fatalf("expected text + image parts, got %+v", empty.OfUser)
	}
}

// 带图片附件的回合，记忆与 hook 附加上下文必须注入到最后一条多模态 user 消息，
// 而不是向前回退到更早的纯文本 user 消息；原消息的 parts 不被就地改写。
func TestBuildRequestMessagesWithContextInjectsIntoMultimodalUser(t *testing.T) {
	multimodal, _, err := buildUserMessage("看看这张图", []Attachment{
		{Name: "pic.png", ImageDataURL: "data:image/png;base64,AAAA"},
	}, true)
	if err != nil {
		t.Fatalf("buildUserMessage: %v", err)
	}
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("更早的纯文本问题"),
		openai.AssistantMessage("更早的回答"),
		multimodal,
	}
	got := buildRequestMessagesWithContext(msgs, "hook context")
	if len(got) != len(msgs) {
		t.Fatalf("消息条数变化: %d -> %d", len(msgs), len(got))
	}
	if got[0].OfUser.Content.OfString.Value != "更早的纯文本问题" {
		t.Errorf("不应把上下文注入到更早的 user 消息: %q", got[0].OfUser.Content.OfString.Value)
	}
	last := got[2]
	if last.OfUser == nil || len(last.OfUser.Content.OfArrayOfContentParts) != 2 {
		t.Fatalf("多模态消息应保留 text + image parts: %+v", last.OfUser)
	}
	textPart := last.OfUser.Content.OfArrayOfContentParts[0].OfText
	if textPart == nil {
		t.Fatal("文本部分不应丢失")
	}
	if !strings.Contains(textPart.Text, "hook context") ||
		!strings.Contains(textPart.Text, "看看这张图") {
		t.Errorf("注入内容未正确拼接: %q", textPart.Text)
	}
	if last.OfUser.Content.OfArrayOfContentParts[1].OfImageURL == nil {
		t.Error("图片部分不应丢失")
	}
	orig := multimodal.OfUser.Content.OfArrayOfContentParts[0].OfText.Text
	if strings.Contains(orig, "hook context") {
		t.Errorf("不应修改原消息的 parts 数组: %q", orig)
	}
}
