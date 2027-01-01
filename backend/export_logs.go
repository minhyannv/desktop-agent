package backend

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/logger"
)

// ExportLogs 把日志文件夹打包为 zip 写入用户选定路径。
// 日志含完整工具参数与回复片段，压缩包按 0600 原子落盘，不受数据根限制。
// 目标路径由保存对话框决定；没有可导出的日志时返回明确错误。
func (s *System) ExportLogs(path string) error {
	if path == "" {
		return errcode.Errorf(errcode.ErrNoExportPathSpecified)
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)

	// 只打包日志文件夹（zip 本身已压缩）。
	files := logger.Files(s.dataDir)
	if len(files) == 0 {
		s.logger().Warn("export logs: no log files found", "dir", s.dataDir)
		return errcode.Errorf(errcode.ErrNoLogFilesAvailableToExport)
	}
	written, failed := 0, 0
	var firstErr error
	fail := func(lp string, err error) {
		failed++
		if firstErr == nil {
			firstErr = err
		}
		s.logger().Warn("export logs: include log file failed", "file", lp, "error", err)
	}
	for _, lp := range files {
		data, err := os.ReadFile(lp)
		if err != nil {
			fail(lp, err)
			continue
		}
		f, err := w.Create("logs/" + filepath.Base(lp))
		if err != nil {
			fail(lp, err)
			continue
		}
		if _, err := f.Write(data); err != nil {
			// 该文件视为失败可跳过，但必须留痕，导出残缺可核对。
			fail(lp, err)
			continue
		}
		written++
	}
	if written == 0 {
		_ = w.Close()
		s.logger().Warn("export logs: no log file exported", "files", len(files))
		return errcode.Errorf(errcode.ErrNoLogFilesCouldBeExportedFoundAllReadsWritesFailedFirstError, len(files), firstErr)
	}
	if err := w.Close(); err != nil {
		s.logger().Warn("export logs: close zip writer failed", "error", err)
		return errcode.Errorf(errcode.ErrFailedToCreateArchive, err)
	}
	if err := fileutil.WriteFile(path, buf.Bytes()); err != nil {
		s.logger().Warn("export logs: write zip failed", "path", path, "error", err)
		return errcode.Errorf(errcode.ErrFailedToSaveArchive, err)
	}
	s.logger().Info("logs exported", "path", path, "files", written,
		"total", len(files), "failed", failed, "bytes", buf.Len())
	return nil
}
