// Package artifact 提供按会话作用域、按文件名自动分版本的产物存储。
// 每个会话的产物落在独立目录下，同名文件每次保存生成一个新版本（从 0 开始递增），
// 历史版本保留不覆盖，供模型或用户按版本号回读。
package artifact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
)

const (
	// MaxArtifactBytes 是单个产物版本的字节上限。
	MaxArtifactBytes = 10 << 20
	// maxFilenameBytes 是产物文件名的字节上限（同时保证作为目录名不超过常见文件系统限制）。
	maxFilenameBytes = 200

	dataSuffix = ".data"
	metaSuffix = ".meta.json"
)

// 产物错误：调用方可用 errors.Is 判定具体类别。
var (
	ErrNotFound     = errors.New("artifact not found")
	ErrInvalidName  = errors.New("invalid artifact filename")
	ErrInvalidScope = errors.New("invalid artifact session")
	ErrTooLarge     = errors.New("artifact too large")
	ErrInvalidInput = errors.New("invalid artifact input")
)

// Artifact 是产物的一个版本：原文数据与展示元数据。
// Data 为原始字节，文本与二进制产物都走同一结构。
type Artifact struct {
	Data     []byte
	MimeType string
	Name     string
	// Version 是版本号：保存时忽略，加载时由 LoadArtifact 填入。
	Version int
}

// Info 标识产物所属的会话作用域。
type Info struct {
	SessionID string
}

// artifactMeta 是每个版本落盘的元数据（与数据文件分文件保存，避免二进制数据耦合 JSON）。
type artifactMeta struct {
	Name      string `json:"name"`
	MimeType  string `json:"mimeType"`
	CreatedAt int64  `json:"createdAt"`
}

// Service 是落盘的版本化产物存储，按会话目录隔离。
// mu 串行化版本分配与写入，并为读取提供一致视图；服务实例被主代理与定时任务共享。
type Service struct {
	root string
	mu   sync.RWMutex
	log  *slog.Logger
}

// NewService 创建以 root 为数据根的产物服务（目录懒创建）。
func NewService(root string, loggers ...*slog.Logger) *Service {
	return &Service{root: root, log: logkit.Or(loggers...)}
}

// SaveArtifact 保存一个产物新版本并返回版本号（首版为 0，同名文件每次 +1）。
// artifact 的 MimeType/Name 为空时分别按扩展名推断与回退文件名。
func (s *Service) SaveArtifact(ctx context.Context, info Info, filename string, a *Artifact) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if s == nil {
		return 0, fmt.Errorf("%w: artifacts service unavailable", ErrInvalidInput)
	}
	if !validSessionID(info.SessionID) {
		return 0, fmt.Errorf("%w: %q", ErrInvalidScope, info.SessionID)
	}
	if !validFilename(filename) {
		return 0, fmt.Errorf("%w: %q", ErrInvalidName, filename)
	}
	if a == nil {
		return 0, fmt.Errorf("%w: artifact is nil", ErrInvalidInput)
	}
	if len(a.Data) > MaxArtifactBytes {
		return 0, fmt.Errorf("%w: %d bytes exceeds %d", ErrTooLarge, len(a.Data), MaxArtifactBytes)
	}

	name := strings.TrimSpace(a.Name)
	if name == "" {
		name = filename
	}
	mimeType := strings.TrimSpace(a.MimeType)
	if mimeType == "" {
		mimeType = mimeTypeFor(filename, a.Data)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	dir := s.keyDir(info.SessionID, filename)
	if err := fileutil.MkdirAll(dir); err != nil {
		return 0, err
	}
	versions := listVersionNumbers(dir)
	next := 0
	if len(versions) > 0 {
		next = versions[len(versions)-1] + 1
	}

	dataPath := filepath.Join(dir, strconv.Itoa(next)+dataSuffix)
	if err := fileutil.WriteFile(dataPath, a.Data); err != nil {
		return 0, err
	}
	metaBytes, err := json.Marshal(artifactMeta{Name: name, MimeType: mimeType, CreatedAt: time.Now().Unix()})
	if err != nil {
		_ = os.Remove(dataPath)
		return 0, err
	}
	if err := fileutil.WriteFile(filepath.Join(dir, strconv.Itoa(next)+metaSuffix), metaBytes); err != nil {
		_ = os.Remove(dataPath)
		return 0, err
	}
	return next, nil
}

// LoadArtifact 读取产物内容：version 为 nil 时取最新版本，否则读取指定版本。
// 返回的 Artifact.Version 填入实际读取的版本号。
func (s *Service) LoadArtifact(ctx context.Context, info Info, filename string, version *int) (*Artifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil {
		return nil, fmt.Errorf("%w: artifacts service unavailable", ErrInvalidInput)
	}
	if !validSessionID(info.SessionID) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidScope, info.SessionID)
	}
	if !validFilename(filename) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidName, filename)
	}
	if version != nil && *version < 0 {
		return nil, fmt.Errorf("%w: negative version %d", ErrInvalidInput, *version)
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	dir := s.keyDir(info.SessionID, filename)
	versions := listVersionNumbers(dir)
	if len(versions) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, filename)
	}
	chosen := versions[len(versions)-1]
	if version != nil {
		if !containsVersion(versions, *version) {
			return nil, fmt.Errorf("%w: %s version %d", ErrNotFound, filename, *version)
		}
		chosen = *version
	}

	data, err := os.ReadFile(filepath.Join(dir, strconv.Itoa(chosen)+dataSuffix))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s version %d", ErrNotFound, filename, chosen)
		}
		return nil, err
	}
	meta := artifactMeta{Name: filename, MimeType: mimeTypeFor(filename, data)}
	if raw, merr := os.ReadFile(filepath.Join(dir, strconv.Itoa(chosen)+metaSuffix)); merr == nil {
		var parsed artifactMeta
		if json.Unmarshal(raw, &parsed) == nil {
			if strings.TrimSpace(parsed.Name) != "" {
				meta.Name = parsed.Name
			}
			if strings.TrimSpace(parsed.MimeType) != "" {
				meta.MimeType = parsed.MimeType
			}
		}
	}
	return &Artifact{Data: data, MimeType: meta.MimeType, Name: meta.Name, Version: chosen}, nil
}

// ListArtifactKeys 返回会话下全部产物文件名（按字典序排序）。
func (s *Service) ListArtifactKeys(ctx context.Context, info Info) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil {
		return nil, fmt.Errorf("%w: artifacts service unavailable", ErrInvalidInput)
	}
	if !validSessionID(info.SessionID) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidScope, info.SessionID)
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.sessionDir(info.SessionID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || !validFilename(e.Name()) {
			continue
		}
		if len(listVersionNumbers(filepath.Join(s.sessionDir(info.SessionID), e.Name()))) == 0 {
			continue
		}
		keys = append(keys, e.Name())
	}
	sort.Strings(keys)
	return keys, nil
}

// ListVersions 返回指定产物的全部版本号（升序）。
func (s *Service) ListVersions(ctx context.Context, info Info, filename string) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil {
		return nil, fmt.Errorf("%w: artifacts service unavailable", ErrInvalidInput)
	}
	if !validSessionID(info.SessionID) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidScope, info.SessionID)
	}
	if !validFilename(filename) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidName, filename)
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	versions := listVersionNumbers(s.keyDir(info.SessionID, filename))
	if len(versions) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, filename)
	}
	return versions, nil
}

// DeleteArtifact 删除指定产物的全部版本；不存在时返回 nil。
func (s *Service) DeleteArtifact(ctx context.Context, info Info, filename string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil {
		return fmt.Errorf("%w: artifacts service unavailable", ErrInvalidInput)
	}
	if !validSessionID(info.SessionID) {
		return fmt.Errorf("%w: %q", ErrInvalidScope, info.SessionID)
	}
	if !validFilename(filename) {
		return fmt.Errorf("%w: %q", ErrInvalidName, filename)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.RemoveAll(s.keyDir(info.SessionID, filename)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// DeleteSessionArtifacts 删除一个会话的全部产物（删除会话时清理，不存在时返回 nil）。
func (s *Service) DeleteSessionArtifacts(ctx context.Context, info Info) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil {
		return fmt.Errorf("%w: artifacts service unavailable", ErrInvalidInput)
	}
	if !validSessionID(info.SessionID) {
		return fmt.Errorf("%w: %q", ErrInvalidScope, info.SessionID)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.RemoveAll(s.sessionDir(info.SessionID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// sessionDir 返回会话产物目录。
func (s *Service) sessionDir(sessionID string) string {
	return filepath.Join(s.root, sessionID)
}

// keyDir 返回单个产物的目录（目录名即校验通过的原始文件名）。
func (s *Service) keyDir(sessionID, filename string) string {
	return filepath.Join(s.root, sessionID, filename)
}

// listVersionNumbers 扫描产物目录中的版本数据文件并返回升序版本号。
// 只认「非负十进制整数.data」命名，非法文件名与元数据文件忽略。
func listVersionNumbers(dir string) []int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	versions := make([]int, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if v, ok := parseVersionFile(e.Name()); ok {
			versions = append(versions, v)
		}
	}
	sort.Ints(versions)
	return versions
}

// parseVersionFile 从数据文件名解析版本号；要求规范十进制（拒绝 01、+1 等写法）。
func parseVersionFile(name string) (int, bool) {
	if !strings.HasSuffix(name, dataSuffix) {
		return 0, false
	}
	stem := strings.TrimSuffix(name, dataSuffix)
	v, err := strconv.Atoi(stem)
	if err != nil || v < 0 || strconv.Itoa(v) != stem {
		return 0, false
	}
	return v, true
}

// containsVersion 报告版本号是否在已排序列表中。
func containsVersion(versions []int, target int) bool {
	i := sort.SearchInts(versions, target)
	return i < len(versions) && versions[i] == target
}

// validSessionID 校验会话 ID 是单一路径段：拒绝空值、分隔符、. / ..、盘符与 NUL。
func validSessionID(id string) bool {
	if id == "" || id == "." || id == ".." || len(id) > 256 {
		return false
	}
	if filepath.VolumeName(id) != "" || filepath.IsAbs(id) || strings.ContainsAny(id, "/\\") || strings.ContainsRune(id, 0) {
		return false
	}
	return true
}

// validFilename 校验产物文件名（同时作为目录名与版本键）：
// 必须是合法 UTF-8、单一路径段、非隐藏/保留名，且不含跨平台非法字符。
func validFilename(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > maxFilenameBytes || !utf8.ValidString(name) {
		return false
	}
	if strings.TrimSpace(name) != name || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, `/\<>:"|?*`) || strings.HasSuffix(name, ".") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	stem := name
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	switch strings.ToUpper(stem) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return true
}

// mimeTypeFor 按常见扩展名推断产物的 MIME 类型；未知扩展名按内容是否合法 UTF-8
// 回退文本或二进制. 固定映射表而不依赖系统 mime.types，保证跨平台结果一致。
func mimeTypeFor(filename string, data []byte) string {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".md", ".markdown":
		return "text/markdown; charset=utf-8"
	case ".txt", ".log":
		return "text/plain; charset=utf-8"
	case ".json":
		return "application/json"
	case ".jsonl":
		return "application/jsonl"
	case ".csv":
		return "text/csv; charset=utf-8"
	case ".tsv":
		return "text/tab-separated-values; charset=utf-8"
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".ts":
		return "text/plain; charset=utf-8"
	case ".xml":
		return "application/xml"
	case ".yaml", ".yml":
		return "application/yaml"
	case ".svg":
		return "image/svg+xml"
	case ".pdf":
		return "application/pdf"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".zip":
		return "application/zip"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".mp3":
		return "audio/mpeg"
	case ".mp4":
		return "video/mp4"
	case ".wav":
		return "audio/wav"
	default:
		if utf8.Valid(data) {
			return "text/plain; charset=utf-8"
		}
		return "application/octet-stream"
	}
}
