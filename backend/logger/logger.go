package logger

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/textutil"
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

// gatedWriter 包装 lumberjack：Close 后丢弃后续写入。
// lumberjack 在 Closed 后再次 Write 会重新打开文件，必须由这层闸门保证
// 「日志关闭后不再产出文件」的退出语义。
type gatedWriter struct {
	mu     sync.Mutex
	inner  *lumberjack.Logger
	closed bool
}

func (w *gatedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return len(p), nil
	}
	return w.inner.Write(p)
}

func (w *gatedWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	return w.inner.Close()
}

// defaultWriter 是全局 slog 底层的 lumberjack writer：Init 登记，Close 释放。
var defaultWriter *gatedWriter

// Or 取第一个非 nil 的日志器；全部为空时回退进程默认日志器（slog.Default）。
// 各协作方用它在构造器里接收可选日志注入，未注入即沿用全局日志配置。
func Or(candidates ...*slog.Logger) *slog.Logger {
	for _, l := range candidates {
		if l != nil {
			return l
		}
	}
	return slog.Default()
}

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
	defaultWriter = &gatedWriter{inner: &lumberjack.Logger{
		Filename:   filepath.Join(dir, logFileName),
		MaxSize:    10, // 单文件超 10MB 滚动
		MaxBackups: 7,  // 保留最多 7 个滚动文件
		MaxAge:     7,  // 保留 7 天内日志（两条件任一满足即清理）
		Compress:   true,
	}}
	// 全局兜底脱敏：任何 slog 记录（含工具输出预览、第三方包日志）在落盘前
	// 都过一遍凭据遮蔽。调用点各自脱敏容易漏，且「导出日志」会把整个
	// logs/ 打包外发，边界必须收在唯一写入口。
	slog.SetDefault(slog.New(newRedactingHandler(slog.NewTextHandler(defaultWriter, nil))))
	return filepath.Join(dir, logFileName)
}

// redactingHandler 包装 slog.Handler：遮蔽 Message 与全部字符串属性里的凭据。
// 只做形态遮蔽、不截断文本，长度预算仍由各调用点自己控制。
type redactingHandler struct{ slog.Handler }

func newRedactingHandler(h slog.Handler) slog.Handler { return redactingHandler{Handler: h} }

func (h redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.Handler.Enabled(ctx, level)
}

func (h redactingHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, textutil.RedactSecretPatterns(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(redactAttr(a))
		return true
	})
	return h.Handler.Handle(ctx, out)
}

func (h redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	cleaned := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		cleaned[i] = redactAttr(a)
	}
	return redactingHandler{Handler: h.Handler.WithAttrs(cleaned)}
}

func (h redactingHandler) WithGroup(name string) slog.Handler {
	return redactingHandler{Handler: h.Handler.WithGroup(name)}
}

// redactAttr 递归遮蔽 slog 属性中的字符串值（含 group 内的嵌套属性）。
// Any/LogValuer（如 slog.Any("err", err)）先 Resolve 再按渲染文本脱敏，
// 避免错误文本里携带的凭据绕过全局脱敏。
func redactAttr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(textutil.RedactSecretPatterns(v.String()))
	case slog.KindGroup:
		attrs := v.Group()
		out := make([]slog.Attr, len(attrs))
		for i, g := range attrs {
			out[i] = redactAttr(g)
		}
		a.Value = slog.GroupValue(out...)
	case slog.KindAny:
		a.Value = slog.StringValue(textutil.RedactSecretPatterns(fmt.Sprint(v.Any())))
	}
	return a
}

// Close 释放日志文件句柄（优雅退出路径的最后一步）。
// lumberjack 直接写文件无缓冲，无需 flush，幂等，未初始化时为空操作。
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
