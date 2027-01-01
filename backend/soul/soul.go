package soul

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
	// FileName 是人格设定文件名，存放于用户级数据根。
	FileName = "SOUL.md"
	// MaxBytes 是人格设定的字节上限：SOUL 每轮都会注入系统提示，保持简短。
	MaxBytes = 4 * 1024
)

// Store 管理用户级 SOUL.md 人格文件的读写。
// 文件按纯文本保存（0600 原子写）；空内容删除文件。
type Store struct {
	mu   sync.RWMutex
	path string
	log  *slog.Logger
}

// NewStore 创建人格存储，文件位于 dataDir/SOUL.md。
// 不主动创建文件：未设置人格时文件不存在，读取视为空串。
func NewStore(dataDir string, loggers ...*slog.Logger) *Store {
	return &Store{
		path: filepath.Join(dataDir, FileName),
		log:  logkit.Or(loggers...),
	}
}

// Path 返回 SOUL.md 的完整路径。
func (s *Store) Path() string { return s.path }

// Read 返回当前人格设定；文件不存在或不可读时返回空串（不可读记警告，不阻塞对话）。
// 符号链接或目录一律拒绝读取，避免越界读取。
func (s *Store) Read() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	data, truncated, err := readFile(s.path, MaxBytes)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			logkit.Or(s.log).Warn("soul: read failed", "path", s.path, "error", err)
		}
		return ""
	}
	if truncated {
		logkit.Or(s.log).Warn("soul: file exceeds limit, truncated", "path", s.path, "max_bytes", MaxBytes)
	}
	return string(data)
}

// Save 保存人格设定：超过 MaxBytes 拒绝写入。
// 空内容（仅空白）删除 SOUL.md，使下一回合不再注入人格段。
// 文件为符号链接、目录等非普通文件时拒绝写入，避免跟随链接写到别处。
func (s *Store) Save(content string) error {
	if s == nil {
		return errcode.New(errcode.ErrPersonaSettingsAreNotInitialized)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(content) > MaxBytes {
		return errcode.Errorf(errcode.ErrPersonaExceedsKbCurrentlyKbShortenItBeforeSaving, MaxBytes/1024, (len(content)+1023)/1024)
	}
	if info, err := os.Lstat(s.path); err == nil {
		if !info.Mode().IsRegular() {
			return errcode.Errorf(errcode.ErrPersonaFileIsNotARegularFile, s.path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errcode.Errorf(errcode.ErrFailedToCheckPersonaFile, err)
	}
	if strings.TrimSpace(content) == "" {
		if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errcode.Errorf(errcode.ErrFailedToRemovePersonaFile, err)
		}
		return nil
	}
	return fileutil.WriteFile(s.path, []byte(content))
}

// readFile 读取普通文件；符号链接/目录等非普通文件返回错误。
// 读取上限为 maxBytes（多读 1 字节判断是否超限），超限时在 UTF-8 边界截断，
// 防止外部编辑写入超大文件后撑爆系统提示。
func readFile(path string, maxBytes int) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, errcode.Errorf(errcode.ErrPersonaFileIsNotARegularFile, path)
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
