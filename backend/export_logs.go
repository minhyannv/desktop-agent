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

	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/logger"
)

// ExportLogs 把日志文件夹打包为 logs-<时间戳>.zip 写入数据根 exports/，
// 返回文件路径。日志含完整工具参数与回复片段，压缩包按 0600 落盘，
// 且不写进用户工作区（避免被源码管理/项目清理误带）。
func (s *System) ExportLogs() string {
	dir := filepath.Join(s.dataDir, "exports")
	if err := fileutil.MkdirAll(dir); err != nil {
		slog.Warn("export logs: create export dir failed", "dir", dir, "error", err)
		return ""
	}
	name := fmt.Sprintf("logs-%s.zip", time.Now().Format("20060102-150405"))
	path := filepath.Join(dir, name)
	tmp, err := os.CreateTemp(dir, ".logs-*.zip")
	if err != nil {
		slog.Warn("export logs: create temp zip failed", "dir", dir, "error", err)
		return ""
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(fileutil.FilePerm); err != nil {
		_ = tmp.Close()
		slog.Warn("export logs: chmod temp zip failed", "path", tmpPath, "error", err)
		return ""
	}
	zf := tmp
	w := zip.NewWriter(zf)

	// 只打包日志文件夹（zip 本身已压缩）
	files := logger.Files(s.dataDir)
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
		_ = zf.Close()
		slog.Warn("export logs: close zip writer failed", "path", tmpPath, "error", err)
		return ""
	}
	if err := zf.Sync(); err != nil {
		_ = zf.Close()
		slog.Warn("export logs: sync zip failed", "path", tmpPath, "error", err)
		return ""
	}
	if err := zf.Close(); err != nil {
		slog.Warn("export logs: close zip failed", "path", tmpPath, "error", err)
		return ""
	}
	if err := os.Rename(tmpPath, path); err != nil {
		slog.Warn("export logs: rename zip failed", "path", path, "error", err)
		return ""
	}
	slog.Info("logs exported", "path", path, "files", written, "total", len(files))
	return path
}
