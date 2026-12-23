package backend

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/textutil"
)

// 附件限制：最多 8 个，单项图片/音频 10MB，单文件文本读取上限 256KB；
// 同轮全部附件原始大小合计不超过 20MB；模型上下文窗口决定文本附件总预算。
const (
	maxAttachments          = 8
	maxImageBytes           = 10 << 20
	maxAudioBytes           = 10 << 20
	maxDocxBytes            = 10 << 20
	maxTextAttach           = 256 << 10
	maxTotalAttachmentBytes = 20 << 20

	defaultContextWindow        = 8192
	minAttachmentTextBudget     = 4 << 10
	maxAttachmentTextBudget     = 128 << 10
	attachmentTextBudgetPercent = 20
)

// isImageExt 判断扩展名是否属于支持的图片格式。
func isImageExt(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
		return true
	}
	return false
}

// isAudioExt 判断扩展名是否属于支持的音频格式（OpenAI 兼容接口支持 mp3/wav）。
func isAudioExt(ext string) bool {
	return ext == ".mp3" || ext == ".wav"
}

// audioFormatByMagic 校验音频魔数并返回协议格式（mp3/wav）。
func audioFormatByMagic(ext string, data []byte) (string, bool) {
	switch ext {
	case ".wav":
		if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
			return "wav", true
		}
	case ".mp3":
		if len(data) >= 3 && string(data[:3]) == "ID3" {
			return "mp3", true
		}
		if len(data) >= 2 && data[0] == 0xFF && data[1]&0xE0 == 0xE0 {
			return "mp3", true
		}
	}
	return "", false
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

// readLimitedFile 读取单个附件内容，限制读取上限防止 Stat 后文件继续增长造成 OOM。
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

// loadAttachments 读取用户选择的本地附件（无模型上下文窗口信息时按保守默认窗口限制文本预算）。
func loadAttachments(paths []string) ([]agent.Attachment, error) {
	return loadAttachmentsWithContext(paths, 0)
}

// attachmentTextBudget 按模型上下文窗口估算本轮附件可占用的文本字节预算：
// 约保留上下文窗口的 20%（按 4 字节/token 粗估），并限制在 4KB~128KB 之间。
func attachmentTextBudget(contextWindow int) int {
	if contextWindow <= 0 {
		contextWindow = defaultContextWindow
	}
	budget := contextWindow * 4 * attachmentTextBudgetPercent / 100
	if budget < minAttachmentTextBudget {
		budget = minAttachmentTextBudget
	}
	if budget > maxAttachmentTextBudget {
		budget = maxAttachmentTextBudget
	}
	return budget
}

// truncateAttachmentText 把单份文本截到 limit 字节内（UTF-8 安全），并附带
// 明确的截断说明，让模型知道内容不完整。
func truncateAttachmentText(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(text) <= limit {
		return text
	}
	const reserve = 128
	kept := limit - reserve
	if kept < 0 {
		kept = 0
	}
	data := textutil.TruncateBytesUTF8([]byte(text), kept)
	suffix := fmt.Sprintf("\n\n[附件内容已截断：原始 %d 字节，仅保留前 %d 字节以适配上下文限制]", len(text), len(data))
	if over := len(data) + len(suffix) - limit; over > 0 {
		target := len(data) - over
		if target < 0 {
			target = 0
		}
		data = textutil.TruncateBytesUTF8([]byte(text), target)
		suffix = fmt.Sprintf("\n\n[附件内容已截断：原始 %d 字节，仅保留前 %d 字节以适配上下文限制]", len(text), len(data))
	}
	if len(suffix) > limit {
		return string(textutil.TruncateBytesUTF8([]byte(suffix), limit))
	}
	return string(data) + suffix
}

// applyAttachmentTextBudget 按上下文预算公平分配文本附件额度：每个文件先拿
// 剩余额度/剩余文件数，短文件未用完的额度留给后续文件；超出部分截断并标注。
func applyAttachmentTextBudget(atts []agent.Attachment, contextWindow int) {
	var textIdx []int
	for i := range atts {
		if atts[i].Text != "" {
			textIdx = append(textIdx, i)
		}
	}
	if len(textIdx) == 0 {
		return
	}
	remaining := attachmentTextBudget(contextWindow)
	for n, idx := range textIdx {
		active := len(textIdx) - n
		capBytes := remaining / active
		if capBytes < 256 {
			capBytes = 256
		}
		text := atts[idx].Text
		if len(text) > capBytes {
			text = truncateAttachmentText(text, capBytes)
		}
		atts[idx].Text = text
		remaining -= len(text)
		if remaining < 0 {
			remaining = 0
		}
	}
}

// loadAttachmentsWithContext 读取用户选择的本地附件：图片转 base64 data URL，
// 音频转 base64 + 格式，Word(.docx) 提取正文，其余按 UTF-8 文本内嵌；
// 同轮总大小与文本总预算均受限制，避免绕过模型上下文窗口或产生超大请求。
func loadAttachmentsWithContext(paths []string, contextWindow int) ([]agent.Attachment, error) {
	cleaned := make([]string, 0, len(paths))
	for _, raw := range paths {
		if path := strings.TrimSpace(raw); path != "" {
			cleaned = append(cleaned, path)
		}
	}
	if len(cleaned) > maxAttachments {
		return nil, fmt.Errorf("附件最多 %d 个", maxAttachments)
	}
	out := make([]agent.Attachment, 0, len(cleaned))
	totalBytes := 0
	for _, path := range cleaned {
		name := filepath.Base(path)
		ext := strings.ToLower(filepath.Ext(path))
		isImage := isImageExt(ext)
		isAudio := isAudioExt(ext)
		isDocx := ext == ".docx"
		limit := int64(maxTextAttach)
		switch {
		case isImage:
			limit = maxImageBytes
		case isAudio:
			limit = maxAudioBytes
		case isDocx:
			limit = maxDocxBytes
		}
		data, oversized, isDir, err := readLimitedFile(path, limit)
		if err != nil {
			return nil, fmt.Errorf("附件不可读取：%s", name)
		}
		if isDir {
			return nil, fmt.Errorf("附件不能是目录：%s", name)
		}
		if oversized {
			switch {
			case isImage:
				return nil, fmt.Errorf("图片 %s 超过 %d MB", name, maxImageBytes>>20)
			case isAudio:
				return nil, fmt.Errorf("音频 %s 超过 %d MB", name, maxAudioBytes>>20)
			case isDocx:
				return nil, fmt.Errorf("Word 文档 %s 超过 %d MB", name, maxDocxBytes>>20)
			default:
				return nil, fmt.Errorf("文本附件 %s 超过 %d KB", name, maxTextAttach>>10)
			}
		}
		totalBytes += len(data)
		if totalBytes > maxTotalAttachmentBytes {
			return nil, fmt.Errorf("附件总大小超过 %d MB", maxTotalAttachmentBytes>>20)
		}
		if isImage {
			mimeType, ok := imageMIMEByMagic(ext, data)
			if !ok {
				return nil, fmt.Errorf("图片 %s 内容与扩展名不符或已损坏", name)
			}
			out = append(out, agent.Attachment{
				Name:         name,
				ImageDataURL: "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data),
			})
			continue
		}
		if isAudio {
			format, ok := audioFormatByMagic(ext, data)
			if !ok {
				return nil, fmt.Errorf("音频 %s 内容与扩展名不符或已损坏", name)
			}
			out = append(out, agent.Attachment{
				Name:        name,
				AudioData:   base64.StdEncoding.EncodeToString(data),
				AudioFormat: format,
			})
			continue
		}
		if isDocx {
			text, err := extractDocxText(data)
			if err != nil {
				return nil, fmt.Errorf("Word 文档 %s：%w", name, err)
			}
			out = append(out, agent.Attachment{Name: name, Text: text})
			continue
		}
		if ext == ".doc" {
			return nil, fmt.Errorf("不支持旧版 .doc 附件 %s，请另存为 .docx 或文本文件", name)
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return nil, fmt.Errorf("附件 %s 不是图片、音频、Word 或 UTF-8 文本", name)
		}
		text := textutil.DecodeText(data, "")
		out = append(out, agent.Attachment{Name: name, Text: text})
	}
	applyAttachmentTextBudget(out, contextWindow)
	return out, nil
}
