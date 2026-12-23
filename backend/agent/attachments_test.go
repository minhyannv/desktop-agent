package agent

import (
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
)

func TestBuildUserMessageTextAndImages(t *testing.T) {
	atts := []Attachment{
		{Name: "notes.txt", Text: "hello file"},
		{Name: "pic.png", ImageDataURL: "data:image/png;base64,AAAA"},
	}
	msg, display := buildUserMessage("explain this", atts, true, false)
	if !strings.Contains(display, "notes.txt") || !strings.Contains(display, "pic.png") {
		t.Errorf("display missing attachment names: %q", display)
	}
	if msg.OfUser == nil {
		t.Fatal("expected user message")
	}
	if len(msg.OfUser.Content.OfArrayOfContentParts) != 2 {
		t.Fatalf("vision model should get text + image parts, got %d", len(msg.OfUser.Content.OfArrayOfContentParts))
	}
	if msg.OfUser.Content.OfArrayOfContentParts[1].OfImageURL == nil ||
		!strings.HasPrefix(msg.OfUser.Content.OfArrayOfContentParts[1].OfImageURL.ImageURL.URL, "data:image/png") {
		t.Errorf("image part missing data URL")
	}
	// 文本附件应内嵌到文本部分。
	textPart := msg.OfUser.Content.OfArrayOfContentParts[0].OfText.Text
	if !strings.Contains(textPart, "hello file") || !strings.Contains(textPart, "<attachment") {
		t.Errorf("text attachment not embedded: %q", textPart)
	}

	// 非视觉模型：退化为纯文本并提示未发送图片。
	plain, _ := buildUserMessage("explain this", atts, false, false)
	if plain.OfUser == nil || !plain.OfUser.Content.OfString.Valid() {
		t.Fatal("non-vision model should receive a plain string message")
	}
	if !strings.Contains(plain.OfUser.Content.OfString.Value, "未启用视觉") {
		t.Errorf("non-vision message should explain omitted image: %q", plain.OfUser.Content.OfString.Value)
	}
}

func TestPromptMatchesUserMessage(t *testing.T) {
	if !promptMatchesUserMessage("hi", "hi") {
		t.Error("exact match failed")
	}
	if !promptMatchesUserMessage("hi\n[附件: a.txt]", "hi\n[附件: a.txt]\n\n<attachment name=\"a.txt\">x</attachment>") {
		t.Error("attachment prefix match failed")
	}
	if promptMatchesUserMessage("hi", "bye") {
		t.Error("unrelated messages should not match")
	}
}

func TestBuildUserMessageAttachmentOnlyAndAudio(t *testing.T) {
	atts := []Attachment{
		{Name: "clip.wav", AudioData: "QUJD", AudioFormat: "wav"},
	}
	msg, display := buildUserMessage("", atts, true, true)
	if display != "[附件: clip.wav]" {
		t.Fatalf("attachment-only display = %q", display)
	}
	if msg.OfUser == nil || len(msg.OfUser.Content.OfArrayOfContentParts) != 2 {
		t.Fatalf("expected text + audio parts, got %+v", msg.OfUser)
	}
	audio := msg.OfUser.Content.OfArrayOfContentParts[1].OfInputAudio
	if audio == nil || audio.InputAudio.Data != "QUJD" || audio.InputAudio.Format != "wav" {
		t.Fatalf("audio part = %+v", audio)
	}
}

// 未启用音频输入的模型：音频附件降级为提示文本，不发送 input_audio 分片。
func TestBuildUserMessageAudioNotSupportedFallsBackToText(t *testing.T) {
	atts := []Attachment{
		{Name: "clip.wav", AudioData: "QUJD", AudioFormat: "wav"},
	}
	msg, display := buildUserMessage("听一下", atts, true, false)
	if display != "听一下\n[附件: clip.wav]" {
		t.Fatalf("display = %q", display)
	}
	if msg.OfUser == nil || !msg.OfUser.Content.OfString.Valid() {
		t.Fatal("非音频模型应降级为纯文本消息")
	}
	text := msg.OfUser.Content.OfString.Value
	if !strings.Contains(text, "未启用音频") || strings.Contains(text, "__audio__") {
		t.Errorf("降级文本应说明未发送音频: %q", text)
	}
}

// 带图片/音频附件的回合，记忆与 hook 附加上下文必须注入到最后一条多模态 user 消息，
// 而不是向前回退到更早的纯文本 user 消息；原消息的 parts 不被就地改写。
func TestBuildRequestMessagesWithContextInjectsIntoMultimodalUser(t *testing.T) {
	multimodal, _ := buildUserMessage("看看这张图", []Attachment{
		{Name: "pic.png", ImageDataURL: "data:image/png;base64,AAAA"},
	}, true, false)
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("更早的纯文本问题"),
		openai.AssistantMessage("更早的回答"),
		multimodal,
	}
	got := buildRequestMessagesWithContext(msgs, "<relevant_memories>\n旧偏好\n</relevant_memories>", "hook context")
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
	if !strings.HasPrefix(textPart.Text, "<relevant_memories>") ||
		!strings.Contains(textPart.Text, "hook context") ||
		!strings.Contains(textPart.Text, "看看这张图") {
		t.Errorf("注入内容未正确拼接: %q", textPart.Text)
	}
	if last.OfUser.Content.OfArrayOfContentParts[1].OfImageURL == nil {
		t.Error("图片部分不应丢失")
	}
	orig := multimodal.OfUser.Content.OfArrayOfContentParts[0].OfText.Text
	if strings.Contains(orig, "relevant_memories") {
		t.Errorf("不应修改原消息的 parts 数组: %q", orig)
	}
}
