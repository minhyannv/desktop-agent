package backend

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/logger"
)

// ExportLogs 把日志文件夹打包为 zip 写入用户选定路径。
// 日志含完整工具参数与回复片段，压缩包按 0600 原子落盘，不受数据根限制。
// 目标路径由保存对话框决定；没有可导出的日志时返回明确错误。
func (s *System) ExportLogs(path string) error {
	if path == "" {
		return fmt.Errorf("未指定导出路径")
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)

	// 只打包日志文件夹（zip 本身已压缩）。
	files := logger.Files(s.dataDir)
	written := 0
	for _, lp := range files {
		data, err := os.ReadFile(lp)
		if err != nil {
			s.logger().Warn("export logs: read log file failed", "file", lp, "error", err)
			continue
		}
		f, err := w.Create("logs/" + filepath.Base(lp))
		if err != nil {
			s.logger().Warn("export logs: create zip entry failed", "file", lp, "error", err)
			continue
		}
		if _, err := f.Write(data); err != nil {
			// 该文件视为失败可跳过，但必须留痕，导出残缺可核对。
			s.logger().Warn("export logs: write zip entry failed", "file", lp, "error", err)
			continue
		}
		written++
	}
	if len(files) > 0 && written == 0 {
		_ = w.Close()
		s.logger().Warn("export logs: no log file exported", "files", len(files))
		return fmt.Errorf("没有可导出的日志文件（共发现 %d 个，读取或写入均失败）", len(files))
	}
	if err := w.Close(); err != nil {
		s.logger().Warn("export logs: close zip writer failed", "error", err)
		return fmt.Errorf("生成压缩包失败：%w", err)
	}
	if err := fileutil.WriteFile(path, buf.Bytes()); err != nil {
		s.logger().Warn("export logs: write zip failed", "path", path, "error", err)
		return fmt.Errorf("保存压缩包失败：%w", err)
	}
	s.logger().Info("logs exported", "path", path, "files", written, "total", len(files), "bytes", buf.Len())
	return nil
}
