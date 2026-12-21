package plugin

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// markdownDoc 是带可选 frontmatter 的插件 Markdown 文档（commands/*.md 与 agents/*.md 共用）。
type markdownDoc struct {
	frontmatter map[string]string
	body        string
}

// readMarkdownDoc 读取插件内 Markdown 文件并解析简易 YAML frontmatter。
// 只支持单行 `key: value`（值为字符串，可带成对引号）；frontmatter 可省略。
func readMarkdownDoc(path string) (markdownDoc, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return markdownDoc{}, err
	}
	if len(data) > 1<<20 {
		return markdownDoc{}, fmt.Errorf("%s 超过 1MB 上限", filepath.Base(path))
	}
	return parseMarkdownDoc(string(data)), nil
}

// parseMarkdownDoc 解析 markdown 文本的 frontmatter 与正文。
func parseMarkdownDoc(content string) markdownDoc {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	doc := markdownDoc{frontmatter: map[string]string{}}
	if !strings.HasPrefix(content, "---\n") {
		doc.body = strings.TrimSpace(content)
		return doc
	}
	rest := content[len("---\n"):]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		doc.body = strings.TrimSpace(content)
		return doc
	}
	header := rest[:end]
	body := rest[end+len("\n---"):]
	// 闭合行之后可能紧跟换行或文件结束；若闭合行后还有内容（同行），视为正文起点。
	body = strings.TrimPrefix(body, "\n")
	doc.body = strings.TrimSpace(body)

	for _, line := range strings.Split(header, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		colon := strings.Index(line, ":")
		if colon <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		val := strings.TrimSpace(line[colon+1:])
		if len(val) >= 2 {
			if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
				val = val[1 : len(val)-1]
			}
		}
		if key != "" {
			doc.frontmatter[key] = val
		}
	}
	return doc
}
