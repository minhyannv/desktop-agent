package memory

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/textutil"
)

const (
	// FileName 是记忆文件名，存放于用户数据根的 .memory 目录。
	FileName = "MEMORY.md"
	// MaxBytes 是记忆的字节上限：记忆每轮都会注入系统提示，保持精简。
	MaxBytes = 8 * 1024
)

// 降级与总开关错误。
var (
	// ErrStoreUnavailable 记忆库不可用（打开失败降级）时写操作的统一错误。
	ErrStoreUnavailable = errors.New("memory store unavailable")
	// ErrDisabled 记忆功能被总开关关闭时写操作统一返回的错误。
	ErrDisabled = errors.New("memory is disabled in Settings")
)

// MemorySystem 管理单份纯文本 MEMORY.md 记忆的读写与每轮注入。
// 与 soul.Store 对称：整份文件即权威数据，可直接用文本编辑器查看或修改，
// 不维护数据库、索引、分节或元数据；空内容保存会删除文件。
// mu 保护 disabled 与在途读写，Close 与 SetEnabled 持写锁，
// 关闭/停用会等在途读写结束后生效。
type MemorySystem struct {
	mu        sync.RWMutex
	path      string
	disabled  bool // 总开关关闭标记（零值 = 启用）
	available bool // 目录/文件检查是否通过；false 时读写降级（空读 / ErrStoreUnavailable）
	log       *slog.Logger
}

// NewMemorySystem 打开单文件记忆库（memoryDir/MEMORY.md）。
// 目录不存在时创建；目录或既有 MEMORY.md 非法时降级为空库，不阻塞对话。
func NewMemorySystem(memoryDir string, loggers ...*slog.Logger) *MemorySystem {
	log := logkit.Or(loggers...)
	if err := fileutil.MkdirAll(memoryDir); err != nil {
		log.Error("memory: create dir failed, memory disabled", "dir", memoryDir, "error", err)
		return &MemorySystem{log: log}
	}
	info, err := os.Stat(memoryDir)
	if err != nil || !info.IsDir() {
		log.Error("memory: invalid dir, memory disabled", "dir", memoryDir, "error", err)
		return &MemorySystem{log: log}
	}
	path := filepath.Join(memoryDir, FileName)
	if fi, err := os.Lstat(path); err == nil {
		if !fi.Mode().IsRegular() {
			log.Error("memory: file is not regular, memory disabled", "path", path)
			return &MemorySystem{log: log}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		log.Error("memory: stat file failed, memory disabled", "path", path, "error", err)
		return &MemorySystem{log: log}
	}
	log.Info("memory: store opened", "path", path)
	return &MemorySystem{path: path, available: true, log: log}
}

// Path 返回 MEMORY.md 的完整路径；降级实例返回空串。
func (ms *MemorySystem) Path() string { return ms.path }

// SetEnabled 设置记忆功能总开关。关闭后写操作返回 ErrDisabled、读取返回空串。
func (ms *MemorySystem) SetEnabled(enabled bool) {
	ms.mu.Lock()
	ms.disabled = !enabled
	ms.mu.Unlock()
}

// Enabled 报告记忆功能总开关是否开启。
func (ms *MemorySystem) Enabled() bool {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	return !ms.disabled
}

// logger 返回注入的日志器；未注入回退默认日志器。
func (ms *MemorySystem) logger() *slog.Logger { return logkit.Or(ms.log) }

// Close 关闭记忆存储（进程退出时由 Shutdown 调用，测试用它统一释放生命周期）。
// 等待在途读写结束后置为不可用，关闭后写返回 ErrStoreUnavailable、读取返回空串。幂等。
func (ms *MemorySystem) Close() {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	ms.available = false
}

// Read 返回整份记忆文本；文件不存在、总开关关闭或降级时返回空串。
// 符号链接或目录一律拒绝读取并记警告；超过 MaxBytes 时在 UTF-8 边界截断，
// 防止外部编辑写入超大文件后撑爆系统提示。
func (ms *MemorySystem) Read() string {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	if ms.disabled || !ms.available || ms.path == "" {
		return ""
	}
	data, truncated, err := readFile(ms.path, MaxBytes)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			ms.logger().Warn("memory: read failed", "path", ms.path, "error", err)
		}
		return ""
	}
	if truncated {
		ms.logger().Warn("memory: file exceeds limit, truncated", "path", ms.path, "max_bytes", MaxBytes)
	}
	return string(data)
}

// Save 保存整份记忆：超过 MaxBytes 拒绝写入；
// 空内容（仅空白）删除 MEMORY.md，使下一回合不再注入记忆段。
// 文件为符号链接、目录等非普通文件时拒绝写入，避免跟随链接写到别处。
func (ms *MemorySystem) Save(content string) error {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.disabled {
		return ErrDisabled
	}
	if !ms.available || ms.path == "" {
		return ErrStoreUnavailable
	}
	if len(content) > MaxBytes {
		return errcode.Errorf(errcode.ErrMemoryExceedsKbCurrentlyKbShortenItBeforeSaving, MaxBytes/1024, (len(content)+1023)/1024)
	}
	if info, err := os.Lstat(ms.path); err == nil {
		if !info.Mode().IsRegular() {
			return errcode.Errorf(errcode.ErrMemoryFileIsNotARegularFile, ms.path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errcode.Errorf(errcode.ErrFailedToCheckMemoryFile, err)
	}
	if strings.TrimSpace(content) == "" {
		if err := os.Remove(ms.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errcode.Errorf(errcode.ErrFailedToRemoveMemoryFile, err)
		}
		return nil
	}
	return fileutil.WriteFile(ms.path, []byte(content))
}

// readFile 读取普通文件；符号链接/目录等非普通文件返回错误。
// 读取上限为 maxBytes（多读 1 字节判断是否超限），超限时在 UTF-8 边界截断。
func readFile(path string, maxBytes int) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, errcode.Errorf(errcode.ErrMemoryFileIsNotARegularFile, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxBytes {
		return textutil.TruncateBytesUTF8(data, maxBytes), true, nil
	}
	return data, false, nil
}
