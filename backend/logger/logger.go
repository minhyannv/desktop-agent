package logger

import (
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"desktop-agent/backend/fileutil"
	"gopkg.in/natefinch/lumberjack.v2"
)

const (
	// logFileName 固定的日志文件名（lumberjack 在同一路径上滚动）。
	logFileName = "agent.log"
	// logFileStem 日志文件名词干：lumberjack 滚动产物命名为
	// agent-<时间戳>.log、压缩后 agent-<时间戳>.log.gz。
	// 按词干前缀匹配才能同时覆盖当前文件、滚动文件与压缩产物
	// （按 "agent.log" 前缀匹配会漏掉全部滚动产物）。
	logFileStem = "agent"
)

// logDir 返回数据根下的日志目录（<dataDir>/logs）。
func logDir(dataDir string) string {
	return filepath.Join(dataDir, "logs")
}

// defaultWriter 是全局 slog 底层的 lumberjack writer：Init 登记，Close 释放。
var defaultWriter *lumberjack.Logger

// Init 初始化全局 slog：经 lumberjack 写入日志文件并设为默认
// logger，返回当前日志文件路径。失败时返回空串（slog 保持默认 stderr）。
func Init(dataDir string) string {
	dir := logDir(dataDir)
	// 日志含完整工具参数与回复片段，按应用数据目录收紧到 0700。
	if err := fileutil.MkdirAll(dir); err != nil {
		return ""
	}
	// 重复 Init（测试/热重载）先释放旧句柄，避免 lumberjack 文件句柄泄漏。
	if defaultWriter != nil {
		_ = defaultWriter.Close()
	}
	defaultWriter = &lumberjack.Logger{
		Filename:   filepath.Join(dir, logFileName),
		MaxSize:    10, // 单文件超 10MB 滚动
		MaxBackups: 7,  // 保留最多 7 个滚动文件
		MaxAge:     7,  // 保留 7 天内日志（两条件任一满足即清理）
		Compress:   true,
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(defaultWriter, nil)))
	return filepath.Join(dir, logFileName)
}

// Close 释放日志文件句柄（优雅退出路径的最后一步）。
// lumberjack 直接写文件无缓冲，无需 flush；幂等，未初始化时为空操作。
func Close() {
	if defaultWriter != nil {
		_ = defaultWriter.Close()
		defaultWriter = nil
	}
}

// Files 返回日志目录下全部日志文件（当前文件 + 滚动/压缩产物，按名排序）。
func Files(dataDir string) []string {
	dir := logDir(dataDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), logFileStem) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}
