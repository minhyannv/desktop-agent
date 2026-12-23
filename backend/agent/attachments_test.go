package agent

import (
	"strings"
	"testing"
)

func TestBuildUserMessageTextAndImages(t *testing.T) {
	atts := []Attachment{
		{Name: "notes.txt", Text: "hello file"},
		{Name: "pic.png", ImageDataURL: "data:image/png;base64,AAAA"},
	}
	msg, display := buildUserMessage("explain this", atts, true)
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
	plain, _ := buildUserMessage("explain this", atts, false)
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
	msg, display := buildUserMessage("", atts, true)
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
