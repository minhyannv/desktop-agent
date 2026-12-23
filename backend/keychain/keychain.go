// Package keychain 提供无 cgo 的系统钥匙串抽象，并在系统钥匙串不可用时回退到 0600 私有 JSON 文件。
//
// 实现本身不保存 secret 状态；系统钥匙串探测结果按 service 进程级缓存（避免重复探测），
// 损坏的文件存储会先重命名为 .corrupt 再降级，避免后续写入覆盖原始数据；secret 不会写入日志。
package keychain

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"desktop-agent/backend/fileutil"
)

// Store 是钥匙串存储抽象。
// Get 在条目不存在时返回空字符串且 error 为 nil。
type Store interface {
	Get(account string) (string, error)
	Set(account, secret string) error
	Delete(account string) error
	Available() bool
	Kind() string
}

// New 返回当前平台可用的 Store：优先系统钥匙串，探测失败时回退到 fallbackPath 文件。
// fallbackPath 为空时返回一个不可用的空实现，避免静默写入不可预期位置。
func New(service string, fallbackPath string, loggers ...*slog.Logger) Store {
	logger := resolveLogger(loggers)
	file := newFileStore(fallbackPath, logger)

	if service == "" {
		logger.Warn("钥匙串 service 为空，回退到文件存储")
		return file
	}
	sys, ok := newSystemStore(service, logger)
	if !ok {
		return file
	}
	if err := cachedSystemProbe(service, sys); err != nil {
		logger.Warn("系统钥匙串探测失败，回退到文件存储", "goos", runtime.GOOS, "error", err.Error())
		return file
	}
	return sys
}

type probeCacheEntry struct {
	done chan struct{}
	err  error
}

var systemProbeCache = struct {
	mu      sync.Mutex
	entries map[string]*probeCacheEntry
}{entries: make(map[string]*probeCacheEntry)}

// cachedSystemProbe 对同一 service 只执行一次系统钥匙串探测，并发调用共享结果。
func cachedSystemProbe(service string, sys *systemStore) error {
	cache := &systemProbeCache
	cache.mu.Lock()
	if entry, ok := cache.entries[service]; ok {
		cache.mu.Unlock()
		<-entry.done
		return entry.err
	}
	entry := &probeCacheEntry{done: make(chan struct{})}
	cache.entries[service] = entry
	cache.mu.Unlock()

	err := sys.probe()
	entry.err = err
	close(entry.done)
	return err
}

// NewFileStore 直接构造文件回退实现，供测试注入路径而不触碰真实系统钥匙串。
func NewFileStore(path string, loggers ...*slog.Logger) Store {
	return newFileStore(path, resolveLogger(loggers))
}

func resolveLogger(loggers []*slog.Logger) *slog.Logger {
	for _, l := range loggers {
		if l != nil {
			return l
		}
	}
	return slog.Default()
}

// fileStore 是以 map[string]string JSON 保存 secret 的原子文件实现。
// 读写都在互斥锁内完成，每次操作重新读取文件，因此能感知外部更新。
type fileStore struct {
	path   string
	logger *slog.Logger
	mu     sync.Mutex
}

func newFileStore(path string, logger *slog.Logger) *fileStore {
	return &fileStore{path: path, logger: logger}
}

func (s *fileStore) Kind() string { return "file" }

func (s *fileStore) Available() bool { return s.path != "" }

func (s *fileStore) Get(account string) (string, error) {
	if s.path == "" {
		return "", errors.New("文件钥匙串未配置路径")
	}
	if account == "" {
		return "", errors.New("account 不能为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.loadLocked()
	if err != nil {
		return "", err
	}
	return m[account], nil
}

func (s *fileStore) Set(account, secret string) error {
	if s.path == "" {
		return errors.New("文件钥匙串未配置路径")
	}
	if account == "" {
		return errors.New("account 不能为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.loadLocked()
	if err != nil {
		return err
	}
	m[account] = secret
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("序列化钥匙串失败: %w", err)
	}
	if err := fileutil.WriteFile(s.path, data); err != nil {
		return fmt.Errorf("写入钥匙串文件失败: %w", err)
	}
	return nil
}

func (s *fileStore) Delete(account string) error {
	if s.path == "" {
		return errors.New("文件钥匙串未配置路径")
	}
	if account == "" {
		return errors.New("account 不能为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.loadLocked()
	if err != nil {
		return err
	}
	if _, ok := m[account]; !ok {
		return nil
	}
	delete(m, account)
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("序列化钥匙串失败: %w", err)
	}
	if err := fileutil.WriteFile(s.path, data); err != nil {
		return fmt.Errorf("写入钥匙串文件失败: %w", err)
	}
	return nil
}

// loadLocked 读取并解析文件。文件不存在返回空 map；
// 内容损坏时记录 warn 并返回空 map（不泄露文件内容），让调用方可以空值降级或覆盖修复。
func (s *fileStore) loadLocked() (map[string]string, error) {
	m := map[string]string{}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, nil
		}
		return nil, fmt.Errorf("读取钥匙串文件失败: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(data, &m); err != nil {
		backup := s.path + ".corrupt"
		if _, statErr := os.Stat(backup); statErr == nil {
			backup = fmt.Sprintf("%s.corrupt.%d", s.path, time.Now().UnixNano())
		}
		if renameErr := os.Rename(s.path, backup); renameErr != nil {
			s.logger.Warn("钥匙串文件已损坏且备份失败，拒绝覆盖", "path", filepath.Clean(s.path), "error", err.Error(), "backupError", renameErr.Error())
			return nil, fmt.Errorf("钥匙串文件已损坏且备份失败: %w", renameErr)
		}
		s.logger.Warn("钥匙串文件已损坏，已备份并降级为空存储",
			"path", filepath.Clean(s.path), "backup", filepath.Clean(backup), "error", err.Error())
		return map[string]string{}, nil
	}
	if m == nil {
		m = map[string]string{}
	}
	return m, nil
}

// systemStore 通过各平台系统工具访问钥匙串。
type systemStore struct {
	service string
	logger  *slog.Logger
}

func newSystemStore(service string, logger *slog.Logger) (*systemStore, bool) {
	switch runtime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("security"); err != nil {
			return nil, false
		}
	case "linux":
		if _, err := exec.LookPath("secret-tool"); err != nil {
			return nil, false
		}
	default:
		// Windows 等平台暂不实现系统钥匙串，直接使用文件回退。
		return nil, false
	}
	return &systemStore{service: service, logger: logger}, true
}

func (s *systemStore) Kind() string { return "system" }

func (s *systemStore) Available() bool { return true }

// probe 用临时账号执行 Set/Get/Delete 往返，确认系统钥匙串确实可用。
func (s *systemStore) probe() error {
	suffix, err := randomSuffix()
	if err != nil {
		return fmt.Errorf("生成探测标识失败: %w", err)
	}
	account := "desktop-agent-probe-" + suffix
	const secret = "probe-ok"
	if err := s.Set(account, secret); err != nil {
		return fmt.Errorf("探测写入失败: %w", err)
	}
	defer func() {
		if err := s.Delete(account); err != nil {
			s.logger.Warn("清理钥匙串探测项失败", "error", err.Error())
		}
	}()
	got, err := s.Get(account)
	if err != nil {
		return fmt.Errorf("探测读取失败: %w", err)
	}
	if got != secret {
		return errors.New("探测读取结果与写入不一致")
	}
	return nil
}

func (s *systemStore) Get(account string) (string, error) {
	if account == "" {
		return "", errors.New("account 不能为空")
	}
	switch runtime.GOOS {
	case "darwin":
		return s.getDarwin(account)
	case "linux":
		return s.getLinux(account)
	default:
		return "", fmt.Errorf("当前平台 %s 不支持系统钥匙串", runtime.GOOS)
	}
}

func (s *systemStore) Set(account, secret string) error {
	if account == "" {
		return errors.New("account 不能为空")
	}
	switch runtime.GOOS {
	case "darwin":
		return s.setDarwin(account, secret)
	case "linux":
		return s.setLinux(account, secret)
	default:
		return fmt.Errorf("当前平台 %s 不支持系统钥匙串", runtime.GOOS)
	}
}

func (s *systemStore) Delete(account string) error {
	if account == "" {
		return errors.New("account 不能为空")
	}
	switch runtime.GOOS {
	case "darwin":
		return s.deleteDarwin(account)
	case "linux":
		return s.deleteLinux(account)
	default:
		return fmt.Errorf("当前平台 %s 不支持系统钥匙串", runtime.GOOS)
	}
}

func (s *systemStore) getDarwin(account string) (string, error) {
	out, err := exec.Command("security", "find-generic-password", "-s", s.service, "-a", account, "-w").Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", nil // 条目不存在或不可读时按空值处理。
		}
		return "", fmt.Errorf("读取系统钥匙串失败: %w", err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (s *systemStore) setDarwin(account, secret string) error {
	cmd := exec.Command("security", "add-generic-password", "-U", "-s", s.service, "-a", account, "-w", secret)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("写入系统钥匙串失败: %s", commandError(err, out))
	}
	return nil
}

func (s *systemStore) deleteDarwin(account string) error {
	cmd := exec.Command("security", "delete-generic-password", "-s", s.service, "-a", account)
	if out, err := cmd.CombinedOutput(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil // 条目不存在视为删除成功。
		}
		return fmt.Errorf("删除系统钥匙串失败: %s", commandError(err, out))
	}
	return nil
}

func (s *systemStore) getLinux(account string) (string, error) {
	cmd := exec.Command("secret-tool", "lookup", "service", s.service, "account", account)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", nil
		}
		return "", fmt.Errorf("读取系统钥匙串失败: %w", err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (s *systemStore) setLinux(account, secret string) error {
	label := s.service + ":" + account
	cmd := exec.Command("secret-tool", "store", "--label", label, "service", s.service, "account", account)
	cmd.Stdin = strings.NewReader(secret)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("写入系统钥匙串失败: %s", commandError(err, out))
	}
	return nil
}

func (s *systemStore) deleteLinux(account string) error {
	cmd := exec.Command("secret-tool", "clear", "service", s.service, "account", account)
	if out, err := cmd.CombinedOutput(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil
		}
		return fmt.Errorf("删除系统钥匙串失败: %s", commandError(err, out))
	}
	return nil
}

func commandError(err error, out []byte) string {
	msg := strings.TrimSpace(string(out))
	if msg != "" {
		return err.Error() + ": " + msg
	}
	return err.Error()
}

func randomSuffix() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}
