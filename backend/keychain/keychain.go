// Package keychain 提供无 cgo 的系统钥匙串抽象，并在系统钥匙串不可用时回退到 0600 私有 JSON 文件。
//
// 实现本身不保存 secret 状态；系统钥匙串探测结果按 service 进程级缓存（避免重复探测），
// 损坏的文件存储会先重命名为 .corrupt 再降级，避免后续写入覆盖原始数据；secret 不会写入日志。
package keychain

import (
	"bytes"
	"context"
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

	"desktop-agent/backend/errcode"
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
		return "", errcode.New(errcode.ErrFileKeychainHasNoConfiguredPath)
	}
	if account == "" {
		return "", errcode.New(errcode.ErrAccountIsRequired)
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
		return errcode.New(errcode.ErrFileKeychainHasNoConfiguredPath)
	}
	if account == "" {
		return errcode.New(errcode.ErrAccountIsRequired)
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
		return errcode.Errorf(errcode.ErrFailedToSerializeKeychain, err)
	}
	if err := fileutil.WriteFile(s.path, data); err != nil {
		return errcode.Errorf(errcode.ErrFailedToWriteKeychainFile, err)
	}
	return nil
}

func (s *fileStore) Delete(account string) error {
	if s.path == "" {
		return errcode.New(errcode.ErrFileKeychainHasNoConfiguredPath)
	}
	if account == "" {
		return errcode.New(errcode.ErrAccountIsRequired)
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
		return errcode.Errorf(errcode.ErrFailedToSerializeKeychain, err)
	}
	if err := fileutil.WriteFile(s.path, data); err != nil {
		return errcode.Errorf(errcode.ErrFailedToWriteKeychainFile, err)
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
		return nil, errcode.Errorf(errcode.ErrFailedToReadKeychainFile, err)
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
			return nil, errcode.Errorf(errcode.ErrKeychainFileIsCorruptedAndBackupFailed, renameErr)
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
		return errcode.Errorf(errcode.ErrFailedToGenerateProbeToken, err)
	}
	account := "desktop-agent-probe-" + suffix
	const secret = "probe-ok"
	if err := s.Set(account, secret); err != nil {
		return errcode.Errorf(errcode.ErrProbeWriteFailed, err)
	}
	defer func() {
		if err := s.Delete(account); err != nil {
			s.logger.Warn("清理钥匙串探测项失败", "error", err.Error())
		}
	}()
	got, err := s.Get(account)
	if err != nil {
		return errcode.Errorf(errcode.ErrProbeReadFailed, err)
	}
	if got != secret {
		return errcode.New(errcode.ErrProbeReadBackDoesNotMatchWhatWasWritten)
	}
	return nil
}

func (s *systemStore) Get(account string) (string, error) {
	if account == "" {
		return "", errcode.New(errcode.ErrAccountIsRequired)
	}
	switch runtime.GOOS {
	case "darwin":
		return s.getDarwin(account)
	case "linux":
		return s.getLinux(account)
	default:
		return "", errcode.Errorf(errcode.ErrSystemKeychainIsNotSupportedOnPlatform, runtime.GOOS)
	}
}

func (s *systemStore) Set(account, secret string) error {
	if account == "" {
		return errcode.New(errcode.ErrAccountIsRequired)
	}
	switch runtime.GOOS {
	case "darwin":
		return s.setDarwin(account, secret)
	case "linux":
		return s.setLinux(account, secret)
	default:
		return errcode.Errorf(errcode.ErrSystemKeychainIsNotSupportedOnPlatform, runtime.GOOS)
	}
}

func (s *systemStore) Delete(account string) error {
	if account == "" {
		return errcode.New(errcode.ErrAccountIsRequired)
	}
	switch runtime.GOOS {
	case "darwin":
		return s.deleteDarwin(account)
	case "linux":
		return s.deleteLinux(account)
	default:
		return errcode.Errorf(errcode.ErrSystemKeychainIsNotSupportedOnPlatform, runtime.GOOS)
	}
}

// keychainCmdTimeout 单次系统钥匙串 CLI 调用超时上限：
// 钥匙串锁屏/授权弹窗或 D-Bus 守护进程无响应时必须有界返回，绝不无限卡死调用方。
const keychainCmdTimeout = 15 * time.Second

// keychainCommand 构造带超时 context 的子进程命令；调用方须在完成后调用 cancel。
func keychainCommand(name string, args ...string) (*exec.Cmd, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), keychainCmdTimeout)
	return exec.CommandContext(ctx, name, args...), cancel
}

// classifyDarwinLookup macOS `security` 退出码分类：
// 44 = errSecItemNotFound（条目确实不存在）；其余非零退出（如锁定/拒绝授权/取消交互）一律视为错误，
// 绝不能把「钥匙串打不开」伪装成「没有密钥」返回 ("", nil)。
func classifyDarwinLookup(exitCode int, stderr string) (bool, error) {
	if exitCode == 44 {
		return true, nil
	}
	msg := strings.TrimSpace(stderr)
	if msg != "" {
		return false, fmt.Errorf("security exit %d: %s", exitCode, msg)
	}
	return false, fmt.Errorf("security exit %d", exitCode)
}

// classifyLinuxLookup Linux `secret-tool lookup` 结果分类：
// 未找到匹配项时退出码为 1 且不输出 stderr；D-Bus/钥匙串守护进程报错时会向 stderr 打印 `secret-tool: ...`。
func classifyLinuxLookup(exitCode int, stderr string) (bool, error) {
	if exitCode == 1 && strings.TrimSpace(stderr) == "" {
		return true, nil
	}
	msg := strings.TrimSpace(stderr)
	if msg != "" {
		return false, fmt.Errorf("secret-tool exit %d: %s", exitCode, msg)
	}
	return false, fmt.Errorf("secret-tool exit %d", exitCode)
}

func isItemNotFoundErr(err error, classify func(int, string) (bool, error)) (bool, error) {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return false, err
	}
	notFound, classifyErr := classify(exitErr.ExitCode(), string(exitErr.Stderr))
	if classifyErr != nil {
		return false, classifyErr
	}
	return notFound, nil
}

func (s *systemStore) getDarwin(account string) (string, error) {
	cmd, cancel := keychainCommand("security", "find-generic-password", "-s", s.service, "-a", account, "-w")
	defer cancel()
	out, err := cmd.Output()
	if err != nil {
		notFound, nerr := isItemNotFoundErr(err, classifyDarwinLookup)
		if nerr != nil {
			return "", errcode.Errorf(errcode.ErrFailedToReadSystemKeychain, nerr)
		}
		if notFound {
			return "", nil
		}
		return "", errcode.Errorf(errcode.ErrFailedToReadSystemKeychain, err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (s *systemStore) setDarwin(account, secret string) error {
	// 纯 Go（无 cgo）下 `security` CLI 只能通过 -w 传密钥；参数在进程存续瞬间对同机 ps 可见是 CLI 方案的已知限制。
	cmd, cancel := keychainCommand("security", "add-generic-password", "-U", "-s", s.service, "-a", account, "-w", secret)
	defer cancel()
	if out, err := cmd.CombinedOutput(); err != nil {
		return errcode.Errorf(errcode.ErrFailedToWriteSystemKeychain, commandError(err, out))
	}
	return nil
}

func (s *systemStore) deleteDarwin(account string) error {
	cmd, cancel := keychainCommand("security", "delete-generic-password", "-s", s.service, "-a", account)
	defer cancel()
	if out, err := cmd.CombinedOutput(); err != nil {
		notFound, _ := isItemNotFoundErr(err, classifyDarwinLookup)
		if notFound {
			return nil // 条目不存在视为删除成功；真实权限/锁定错误如实返回。
		}
		return errcode.Errorf(errcode.ErrFailedToDeleteFromSystemKeychain, commandError(err, out))
	}
	return nil
}

func (s *systemStore) getLinux(account string) (string, error) {
	cmd, cancel := keychainCommand("secret-tool", "lookup", "service", s.service, "account", account)
	defer cancel()
	out, err := cmd.Output()
	if err != nil {
		notFound, nerr := isItemNotFoundErr(err, classifyLinuxLookup)
		if nerr != nil {
			return "", errcode.Errorf(errcode.ErrFailedToReadSystemKeychain, nerr)
		}
		if notFound {
			return "", nil
		}
		return "", errcode.Errorf(errcode.ErrFailedToReadSystemKeychain, err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (s *systemStore) setLinux(account, secret string) error {
	label := s.service + ":" + account
	cmd, cancel := keychainCommand("secret-tool", "store", "--label", label, "service", s.service, "account", account)
	defer cancel()
	cmd.Stdin = strings.NewReader(secret)
	if out, err := cmd.CombinedOutput(); err != nil {
		return errcode.Errorf(errcode.ErrFailedToWriteSystemKeychain, commandError(err, out))
	}
	return nil
}

func (s *systemStore) deleteLinux(account string) error {
	cmd, cancel := keychainCommand("secret-tool", "clear", "service", s.service, "account", account)
	defer cancel()
	if out, err := cmd.CombinedOutput(); err != nil {
		notFound, _ := isItemNotFoundErr(err, classifyLinuxLookup)
		if notFound {
			return nil
		}
		return errcode.Errorf(errcode.ErrFailedToDeleteFromSystemKeychain, commandError(err, out))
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
