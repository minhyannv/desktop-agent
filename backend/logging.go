package backend

// slog 运行日志：经 lumberjack 滚动写入 ~/.desktop-agent/logs/agent.log。
// 滚动策略：单文件超 10MB 滚动；保留最近 7 个滚动文件与 7 天内日志；
// 旧文件 gzip 压缩。文件名固定（agent.log），滚动产物自动加时间戳后缀。

import (
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"desktop-agent/backend/fileutil"
	"gopkg.in/natefinch/lumberjack.v2"
)

// logDir 返回日志目录（~/.desktop-agent/logs）。
func logDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".desktop-agent", "logs")
}

const (
	// logFileName 固定的日志文件名（lumberjack 在同一路径上滚动）。
	logFileName = "agent.log"
	// logFileStem 日志文件名词干：lumberjack 滚动产物命名为
	// agent-<时间戳>.log、压缩后 agent-<时间戳>.log.gz，
	// 按词干前缀匹配才能同时覆盖当前文件、滚动文件与压缩产物
	// （按 "agent.log" 前缀匹配会漏掉全部滚动产物）。
	logFileStem = "agent"
)

// CloseLogging 空操作：InitLogging 未保存 lumberjack 写入器引用，
// 且 slog 直写 lumberjack（无用户态缓冲，无需刷出），滚动文件由
// lumberjack 自行管理；保留该函数仅为 Shutdown 提供统一退出钩子。
func CloseLogging() {}

// InitLogging 初始化全局 slog：经 lumberjack 写入日志文件并设为默认
// logger，返回当前日志文件路径。失败时返回空串（slog 保持默认 stderr）。
func InitLogging() string {
	dir := logDir()
	// 日志含完整工具参数与回复片段，按应用数据目录收紧到 0700。
	if err := fileutil.MkdirAll(dir); err != nil {
		return ""
	}
	writer := &lumberjack.Logger{
		Filename:   filepath.Join(dir, logFileName),
		MaxSize:    10, // 单文件 10MB 滚动
		MaxBackups: 7,  // 保留最近 7 个滚动文件
		MaxAge:     7,  // 保留 7 天内日志（两条件任一满足即清理）
		Compress:   true,
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(writer, nil)))
	return filepath.Join(dir, logFileName)
}

// logFiles 返回日志目录下全部日志文件（当前文件 + 滚动/压缩产物，按名排序）。
func logFiles() []string {
	dir := logDir()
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
