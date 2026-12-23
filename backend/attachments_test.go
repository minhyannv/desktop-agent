package backend

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAttachmentsIgnoresBlankPathsInLimit(t *testing.T) {
	dir := t.TempDir()
	paths := make([]string, 0, maxAttachments+2)
	for i := 0; i < maxAttachments; i++ {
		p := filepath.Join(dir, "f.txt")
		if err := os.WriteFile(p, []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	paths = append(paths, "", "   ")
	atts, err := loadAttachments(paths)
	if err != nil {
		t.Fatalf("空白路径不应计入数量上限: %v", err)
	}
	if len(atts) != maxAttachments {
		t.Fatalf("attachments = %d, want %d", len(atts), maxAttachments)
	}
	// 超过上限（真实路径）仍应拒绝。
	paths = append(paths[:maxAttachments], paths[0])
	if _, err := loadAttachments(paths); err == nil {
		t.Error("超过附件上限应报错")
	}
}

func TestLoadAttachmentsValidatesImageMagic(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "ok.png")
	pngData := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, []byte("rest")...)
	if err := os.WriteFile(png, pngData, 0o600); err != nil {
		t.Fatal(err)
	}
	atts, err := loadAttachments([]string{png})
	if err != nil {
		t.Fatalf("合法 PNG 应通过: %v", err)
	}
	if len(atts) != 1 || !strings.HasPrefix(atts[0].ImageDataURL, "data:image/png;base64,") {
		t.Fatalf("attachment = %+v", atts)
	}

	fake := filepath.Join(dir, "fake.jpg")
	if err := os.WriteFile(fake, []byte("not a jpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAttachments([]string{fake}); err == nil || !strings.Contains(err.Error(), "扩展名") {
		t.Fatalf("伪造扩展名应报错, got %v", err)
	}
	mismatch := filepath.Join(dir, "mismatch.png")
	if err := os.WriteFile(mismatch, pngData, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAttachments([]string{mismatch}); err != nil {
		t.Fatalf("png 内容配 png 扩展名应通过: %v", err)
	}
	renamed := filepath.Join(dir, "renamed.jpg")
	if err := os.WriteFile(renamed, pngData, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAttachments([]string{renamed}); err == nil {
		t.Fatal("PNG 内容配 jpg 扩展名应拒绝")
	}
}

func TestLoadAttachmentsTextValidationAndLimits(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(bad, []byte{0xff, 0xfe, 0x00}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAttachments([]string{bad}); err == nil {
		t.Error("非法 UTF-8 / NUL 文本应拒绝")
	}
	nul := filepath.Join(dir, "nul.txt")
	if err := os.WriteFile(nul, []byte("abc\x00def"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAttachments([]string{nul}); err == nil {
		t.Error("含 NUL 的文本应拒绝")
	}
	large := filepath.Join(dir, "large.txt")
	if err := os.WriteFile(large, bytes.Repeat([]byte("a"), maxTextAttach+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAttachments([]string{large}); err == nil || !strings.Contains(err.Error(), "超过") {
		t.Fatalf("超限文本应拒绝, got %v", err)
	}
	ok := filepath.Join(dir, "ok.txt")
	if err := os.WriteFile(ok, []byte("你好\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	atts, err := loadAttachments([]string{ok})
	if err != nil || len(atts) != 1 || atts[0].Text != "你好\n" {
		t.Fatalf("附件 = %+v err=%v", atts, err)
	}
	// 确保附件结构可序列化（data URL 字段完整）。
	if _, err := json.Marshal(atts); err != nil {
		t.Fatal(err)
	}
}

func makeTestDocx(t *testing.T, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body + `</w:body></w:document>`)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLoadAttachmentsDocxAndAudio(t *testing.T) {
	dir := t.TempDir()
	docx := filepath.Join(dir, "report.docx")
	if err := os.WriteFile(docx, makeTestDocx(t, `<w:p><w:r><w:t>Hello</w:t></w:r></w:p><w:p><w:r><w:t>World</w:t></w:r></w:p>`), 0o600); err != nil {
		t.Fatal(err)
	}
	wav := filepath.Join(dir, "clip.wav")
	wavData := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), bytes.Repeat([]byte{0}, 32)...)
	if err := os.WriteFile(wav, wavData, 0o600); err != nil {
		t.Fatal(err)
	}
	atts, err := loadAttachments([]string{docx, wav})
	if err != nil {
		t.Fatalf("load docx/wav: %v", err)
	}
	if len(atts) != 2 || atts[0].Text != "Hello\nWorld" {
		t.Fatalf("docx attachment = %+v", atts)
	}
	if atts[1].AudioFormat != "wav" || atts[1].AudioData != base64.StdEncoding.EncodeToString(wavData) {
		t.Fatalf("audio attachment = %+v", atts[1])
	}
	// 旧版 .doc 与伪造音频应给出明确错误。
	oldDoc := filepath.Join(dir, "old.doc")
	if err := os.WriteFile(oldDoc, []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAttachments([]string{oldDoc}); err == nil || !strings.Contains(err.Error(), ".docx") {
		t.Fatalf("legacy .doc error = %v", err)
	}
	fakeAudio := filepath.Join(dir, "fake.mp3")
	if err := os.WriteFile(fakeAudio, []byte("not audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAttachments([]string{fakeAudio}); err == nil {
		t.Fatal("invalid mp3 should be rejected")
	}
}

func TestAttachmentTextBudgetTruncatesByContextWindow(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(big, bytes.Repeat([]byte("a"), 16<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	small := filepath.Join(dir, "small.txt")
	if err := os.WriteFile(small, []byte("tiny"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 4096 tokens 的窗口：文本总预算 = 4096*4*20% = 3276 字节。
	atts, err := loadAttachmentsWithContext([]string{big, small}, 4096)
	if err != nil {
		t.Fatal(err)
	}
	budget := attachmentTextBudget(4096)
	if len(atts[0].Text) > budget {
		t.Fatalf("big text len = %d, budget = %d", len(atts[0].Text), budget)
	}
	if !strings.Contains(atts[0].Text, "附件内容已截断") {
		t.Fatalf("truncated text missing marker: %q", atts[0].Text[len(atts[0].Text)-120:])
	}
	if atts[1].Text != "tiny" {
		t.Fatalf("short file should keep full text: %q", atts[1].Text)
	}
	if total := len(atts[0].Text) + len(atts[1].Text); total > budget {
		t.Fatalf("total text = %d exceeds budget %d", total, budget)
	}
}
