package backend

import (
	"bytes"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/errcode"
)

// 图片附件限制：最多 8 个，单项 10MB，同轮全部图片原始大小合计不超过 20MB。
const (
	maxAttachments          = 8
	maxImageBytes           = 10 << 20
	maxTotalAttachmentBytes = 20 << 20
)

// isImageExt 判断扩展名是否属于支持的图片格式。
func isImageExt(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
		return true
	}
	return false
}

// imageMIMEByMagic 校验图片魔数并返回真实 MIME 类型；扩展名必须与内容一致。
func imageMIMEByMagic(ext string, data []byte) (string, bool) {
	switch ext {
	case ".png":
		if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
			return "image/png", true
		}
	case ".jpg", ".jpeg":
		if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
			return "image/jpeg", true
		}
	case ".gif":
		if len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a") {
			return "image/gif", true
		}
	case ".webp":
		if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
			return "image/webp", true
		}
	case ".bmp":
		if len(data) >= 2 && data[0] == 'B' && data[1] == 'M' {
			return "image/bmp", true
		}
	}
	return "", false
}

// readLimitedFile 读取单个图片附件内容，限制读取上限防止 Stat 后文件继续增长造成 OOM。
// 返回 oversized=true 表示文件（含读取到的流）超过 limit。
func readLimitedFile(path string, limit int64) (data []byte, oversized bool, isDir bool, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, false, false, err
	}
	if info.IsDir() {
		return nil, false, true, nil
	}
	if info.Size() > limit {
		return nil, true, false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, false, err
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, false, err
	}
	if int64(len(data)) > limit {
		return nil, true, false, nil
	}
	return data, false, false, nil
}

// loadAttachments 读取用户选择的本地图片附件并转为 data URL；仅支持图片。
func loadAttachments(paths []string) ([]agent.Attachment, error) {
	cleaned := make([]string, 0, len(paths))
	for _, raw := range paths {
		if path := strings.TrimSpace(raw); path != "" {
			cleaned = append(cleaned, path)
		}
	}
	if len(cleaned) > maxAttachments {
		return nil, errcode.Errorf(errcode.ErrAtMostImageAttachments, maxAttachments)
	}
	out := make([]agent.Attachment, 0, len(cleaned))
	totalBytes := 0
	for _, path := range cleaned {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		name := filepath.Base(path)
		ext := strings.ToLower(filepath.Ext(path))
		if !isImageExt(ext) {
			return nil, errcode.Errorf(errcode.ErrOnlyImageAttachmentsAreSupported, name)
		}
		data, oversized, isDir, err := readLimitedFile(path, maxImageBytes)
		if err != nil {
			return nil, errcode.Errorf(errcode.ErrImageCannotBeRead, name)
		}
		if isDir {
			return nil, errcode.Errorf(errcode.ErrImageAttachmentCannotBeADirectory, name)
		}
		if oversized {
			return nil, errcode.Errorf(errcode.ErrImageExceedsMb, name, maxImageBytes>>20)
		}
		totalBytes += len(data)
		if totalBytes > maxTotalAttachmentBytes {
			return nil, errcode.Errorf(errcode.ErrTotalImageAttachmentSizeExceedsMb, maxTotalAttachmentBytes>>20)
		}
		mimeType, ok := imageMIMEByMagic(ext, data)
		if !ok {
			return nil, errcode.Errorf(errcode.ErrImageDoesNotMatchItsExtensionOrIsCorrupted, name)
		}
		out = append(out, agent.Attachment{
			Name:         name,
			ImageDataURL: "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data),
			Path:         path,
		})
	}
	return out, nil
}
