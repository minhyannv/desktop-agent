package backend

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
// 返回文件路径与错误。日志含完整工具参数与回复片段，压缩包按 0600 落盘，
// 且不写进用户工作区（避免被源码管理/项目清理误带）。
func (s *System) ExportLogs() (string, error) {
	dir := filepath.Join(s.dataDir, "exports")
	if err := fileutil.MkdirAll(dir); err != nil {
		slog.Warn("export logs: create export dir failed", "dir", dir, "error", err)
		return "", fmt.Errorf("创建导出目录失败：%w", err)
	}
	name := fmt.Sprintf("logs-%s.zip", time.Now().Format("20060102-150405"))
	path := filepath.Join(dir, name)
	tmp, err := os.CreateTemp(dir, ".logs-*.zip")
	if err != nil {
		slog.Warn("export logs: create temp zip failed", "dir", dir, "error", err)
		return "", fmt.Errorf("创建临时压缩包失败：%w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(fileutil.FilePerm); err != nil {
		_ = tmp.Close()
		slog.Warn("export logs: chmod temp zip failed", "path", tmpPath, "error", err)
		return "", fmt.Errorf("设置压缩包权限失败：%w", err)
	}
	w := zip.NewWriter(tmp)

	// 只打包日志文件夹（zip 本身已压缩）。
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
			// 该文件视为失败可跳过，但必须留痕，导出残缺可核对。
			slog.Warn("export logs: write zip entry failed", "file", lp, "error", err)
			continue
		}
		written++
	}
	if len(files) > 0 && written == 0 {
		_ = w.Close()
		_ = tmp.Close()
		slog.Warn("export logs: no log file exported", "dir", dir, "files", len(files))
		return "", fmt.Errorf("没有可导出的日志文件（共发现 %d 个，读取或写入均失败）", len(files))
	}

	if err := w.Close(); err != nil {
		_ = tmp.Close()
		slog.Warn("export logs: close zip writer failed", "path", tmpPath, "error", err)
		return "", fmt.Errorf("写入压缩包目录失败：%w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		slog.Warn("export logs: sync zip failed", "path", tmpPath, "error", err)
		return "", fmt.Errorf("同步压缩包失败：%w", err)
	}
	if err := tmp.Close(); err != nil {
		slog.Warn("export logs: close zip failed", "path", tmpPath, "error", err)
		return "", fmt.Errorf("关闭压缩包失败：%w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		slog.Warn("export logs: rename zip failed", "path", path, "error", err)
		return "", fmt.Errorf("保存压缩包失败：%w", err)
	}
	slog.Info("logs exported", "path", path, "files", written, "total", len(files))
	return path, nil
}
