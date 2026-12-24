package backend

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAttachmentsIgnoresBlankPathsInLimit(t *testing.T) {
	dir := t.TempDir()
	pngData := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, []byte("rest")...)
	png := filepath.Join(dir, "f.png")
	if err := os.WriteFile(png, pngData, 0o600); err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, maxAttachments+2)
	for i := 0; i < maxAttachments; i++ {
		paths = append(paths, png)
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
	paths = append(paths[:maxAttachments], png)
	if _, err := loadAttachments(paths); err == nil {
		t.Error("超过图片附件上限应报错")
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
	renamed := filepath.Join(dir, "renamed.jpg")
	if err := os.WriteFile(renamed, pngData, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAttachments([]string{renamed}); err == nil {
		t.Fatal("PNG 内容配 jpg 扩展名应拒绝")
	}
}

// 仅支持图片；文本、Word、音频等非图片文件直接拒绝。
func TestLoadAttachmentsRejectsNonImages(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"notes.txt", "report.docx", "clip.wav", "clip.mp3"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("content"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadAttachments([]string{p})
		if err == nil || !strings.Contains(err.Error(), "仅支持图片") {
			t.Errorf("%s 应被拒绝并提示仅支持图片: %v", name, err)
		}
	}
}

func TestLoadAttachmentsImageSizeAndTotalLimits(t *testing.T) {
	dir := t.TempDir()
	header := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	large := filepath.Join(dir, "large.png")
	if err := os.WriteFile(large, bytes.Repeat(header, maxImageBytes/len(header)+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAttachments([]string{large}); err == nil || !strings.Contains(err.Error(), "超过") {
		t.Fatalf("单张超限应拒绝, got %v", err)
	}
	// 三张 8MB 图片合计超过 20MB 总上限。
	big := filepath.Join(dir, "big.png")
	data := make([]byte, 8<<20)
	copy(data, header)
	if err := os.WriteFile(big, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAttachments([]string{big, big, big}); err == nil || !strings.Contains(err.Error(), "总大小") {
		t.Fatalf("总大小超限应拒绝, got %v", err)
	}
}
