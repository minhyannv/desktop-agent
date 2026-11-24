package backend

// 日志导出：把日志文件夹（logs/ 下全部 slog 运行日志）打包为 zip。
// 仅包含 slog 落盘日志，不含其他内容。

import (
	"archive/zip"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// ExportLogs 把日志文件夹打包为 logs-<时间戳>.zip 写入工作目录，返回文件路径。
// 压缩包内容仅为 logs/ 目录（slog 运行日志）。
func (s *System) ExportLogs() string {
	name := fmt.Sprintf("logs-%s.zip", time.Now().Format("20060102-150405"))
	path := filepath.Join(s.WorkDir, name)
	zf, err := os.Create(path)
	if err != nil {
		slog.Warn("export logs: create zip failed", "path", path, "error", err)
		return ""
	}
	defer zf.Close()
	w := zip.NewWriter(zf)

	// 只打包日志文件夹（zip 本身已压缩）
	files := logFiles()
	written := 0
	for _, lp := range files {
		data, err := os.ReadFile(lp)
		if err != nil {
			slog.Warn("export logs: read log file failed", "file", lp, "error", err)
			continue
		}
		f, err := w.Create("logs/" + filepath.Base(lp))
		if err != nil {
			slog.Warn("export logs: create zip entry failed", "file", lp, "error", err)
			continue
		}
		if _, err := f.Write(data); err != nil {
			// 该文件视为失败可跳过，但必须留痕，导出残缺可核对
			slog.Warn("export logs: write zip entry failed", "file", lp, "error", err)
			continue
		}
		written++
	}

	if err := w.Close(); err != nil {
		slog.Warn("export logs: close zip writer failed", "path", path, "error", err)
		_ = os.Remove(path)
		return ""
	}
	slog.Info("logs exported", "path", path, "files", written, "total", len(files))
	return path
}
