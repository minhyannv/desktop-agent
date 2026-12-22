package plugin

import (
	"fmt"
	"io"
	"os"
)

// maxPluginDocSize 是插件内单个声明/文档文件（manifest、市场清单、MCP/hooks JSON、
// Markdown 与 SKILL.md）的读取上限。
const maxPluginDocSize = 1 << 20 // 1MB

// readFileLimited 以不超过 limit 的有界读取打开文件内容；超限时不把全部内容读入内存。
// label 用于拼出错误信息（如 "manifest"、"xxx.md"）。
func readFileLimited(path string, limit int64, label string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s 超过 %dMB 上限", label, limit>>20)
	}
	return data, nil
}

// ReadPluginDoc 以插件文档上限有界读取插件内文件，供组装根同步技能等跨包消费者复用。
func ReadPluginDoc(path, label string) ([]byte, error) {
	return readFileLimited(path, maxPluginDocSize, label)
}
