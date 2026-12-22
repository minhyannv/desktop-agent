package backend

import (
	"encoding/base64"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/textutil"
)

// 附件限制：最多 8 个，单张图片 10MB，文本附件读取上限 256KB。
const (
	maxAttachments = 8
	maxImageBytes  = 10 << 20
	maxTextAttach  = 256 << 10
)

var imageExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true, ".bmp": true,
}

// loadAttachments 读取用户选择的本地附件：图片转 base64 data URL，其余按文本内嵌。
func loadAttachments(paths []string) ([]agent.Attachment, error) {
	if len(paths) > maxAttachments {
		return nil, fmt.Errorf("附件最多 %d 个", maxAttachments)
	}
	out := make([]agent.Attachment, 0, len(paths))
	for _, raw := range paths {
		path := strings.TrimSpace(raw)
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("附件不可读取：%s", filepath.Base(path))
		}
		if info.IsDir() {
			return nil, fmt.Errorf("附件不能是目录：%s", filepath.Base(path))
		}
		ext := strings.ToLower(filepath.Ext(path))
		if imageExts[ext] {
			if info.Size() > maxImageBytes {
				return nil, fmt.Errorf("图片 %s 超过 %d MB", filepath.Base(path), maxImageBytes>>20)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			mimeType := mime.TypeByExtension(ext)
			if mimeType == "" {
				mimeType = "image/png"
			}
			out = append(out, agent.Attachment{
				Name:         filepath.Base(path),
				ImageDataURL: "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data),
			})
			continue
		}
		if info.Size() > maxTextAttach {
			return nil, fmt.Errorf("文本附件 %s 超过 %d KB", filepath.Base(path), maxTextAttach>>10)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(data) {
			return nil, fmt.Errorf("附件 %s 不是图片或 UTF-8 文本", filepath.Base(path))
		}
		text := textutil.DecodeText(data, "")
		out = append(out, agent.Attachment{Name: filepath.Base(path), Text: text})
	}
	return out, nil
}
