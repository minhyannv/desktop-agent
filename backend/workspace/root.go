package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"desktop-agent/backend/fileutil"
)

// recentLimit 是持久化的最近工作区目录上限（含当前目录）。
const recentLimit = 8

// ErrBusy 表示有回合或定时任务正在使用工作区，此时拒绝切换。
var ErrBusy = errors.New("workspace is busy")

// Provider 是当前工作区目录的只读来源。
// 固定目录（测试/兼容路径）与可切换的 Root 都实现该端口。
// Hold 在回合执行期间共享持有工作区，持有期间 Root.Switch 返回 ErrBusy。
type Provider interface {
	Current() string
	Hold() (string, func())
}

// fixedProvider 是固定目录的 Provider 实现。
type fixedProvider string

func (f fixedProvider) Current() string { return string(f) }
func (f fixedProvider) Hold() (string, func()) {
	return string(f), func() {}
}

// Fixed 返回固定目录的 Provider（供按字符串构造工具的兼容路径使用）。
func Fixed(dir string) Provider { return fixedProvider(dir) }

// State 是 workspace.json 的持久化形状。
type State struct {
	WorkDir string   `json:"workDir"`          // 当前工作区目录
	Recent  []string `json:"recent,omitempty"` // 最近使用目录（最近在前，含当前目录）
}

// Options 是 Root 的持久化与安全边界配置。
type Options struct {
	StatePath string // 状态文件路径（"" = 不持久化）
	DataDir   string // 禁止切换进或包含的数据根（"" = 不限制）
}

// Root 是可切换工作区根目录的线程安全容器：
//   - Current/Recent 提供当前目录与最近目录快照；
//   - Hold 在回合/任务运行期间持有共享锁，期间 Switch 被拒绝；
//   - Switch 以独占方式校验、更新并持久化目录。
//
// 不使用 os.Chdir：并发回合与定时任务必须各自看到一致的工作区。
type Root struct {
	mu      sync.RWMutex // 保护 workDir 与 recent
	workDir string
	recent  []string // 最近在前，含当前目录

	active sync.RWMutex // 回合/任务运行期间共享持有；切换取独占（TryLock）

	statePath string // "" = 不持久化
	dataDir   string // 规范化后的数据根（"" = 不限制）
}

// NewRoot 用初始目录创建不读取持久化状态的 Root。
func NewRoot(initialDir string, opts Options) *Root {
	dir := canonicalOrClean(initialDir)
	r := newRoot(dir, opts)
	r.recent = []string{dir}
	return r
}

// LoadRoot 读取状态文件并构造 Root：
// 已持久化的当前目录仍存在且未与 dataDir 重叠时恢复，否则回退 fallbackDir；
// 最近目录逐项过滤无效/越界目录后去重截断。
func LoadRoot(fallbackDir string, opts Options) *Root {
	fallback := canonicalOrClean(fallbackDir)
	r := newRoot(fallback, opts)

	var st State
	if opts.StatePath != "" {
		data, err := os.ReadFile(opts.StatePath)
		if err == nil {
			if err := json.Unmarshal(data, &st); err != nil {
				slog.Warn("workspace: state file corrupted, fallback to startup dir",
					"path", opts.StatePath, "err", err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("workspace: state file unreadable, fallback to startup dir",
				"path", opts.StatePath, "err", err)
		}
	}

	if st.WorkDir != "" {
		if dir, err := CanonicalDir(st.WorkDir); err == nil && !r.forbidden(dir) {
			r.workDir = dir
		} else {
			slog.Warn("workspace: persisted dir invalid, fallback to startup dir",
				"persisted", st.WorkDir, "fallback", fallback)
		}
	}

	recent := make([]string, 0, recentLimit)
	for _, d := range st.Recent {
		dir, err := CanonicalDir(d)
		if err != nil || r.forbidden(dir) {
			continue
		}
		recent = appendUnique(recent, dir)
		if len(recent) == recentLimit {
			break
		}
	}
	r.recent = prependUnique(recent, r.workDir)
	return r
}

// newRoot 构造内部字段已规范化的 Root。
func newRoot(dir string, opts Options) *Root {
	dataDir := ""
	if opts.DataDir != "" {
		dataDir = canonicalOrClean(opts.DataDir)
	}
	return &Root{
		workDir:   dir,
		statePath: opts.StatePath,
		dataDir:   dataDir,
	}
}

// Current 返回当前工作区目录（任意 goroutine 安全）。
func (r *Root) Current() string {
	if r == nil {
		return ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.workDir
}

// Recent 返回最近使用的工作区目录（最近在前，不含当前目录）。
func (r *Root) Recent() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.recent))
	for _, d := range r.recent {
		if d != r.workDir {
			out = append(out, d)
		}
	}
	return out
}

// Hold 获取工作区共享持有：持有期间禁止切换，返回当时的工作区目录与释放函数。
// 同一 goroutine 可嵌套持有；Switch 使用 TryLock，不会与已持有的读者互等。
func (r *Root) Hold() (string, func()) {
	if r == nil {
		return "", func() {}
	}
	r.active.RLock()
	r.mu.RLock()
	dir := r.workDir
	r.mu.RUnlock()
	return dir, r.active.RUnlock
}

// Switch 切换当前工作区：校验目录存在、规范化为真实路径、拒绝与数据根重叠，
// 然后独占持有（已有回合/任务持有时返回 ErrBusy）并持久化更新。
// 持久化失败时内存状态保持不变。
func (r *Root) Switch(dir string) error {
	if r == nil {
		return errors.New("workspace not initialized")
	}
	target, err := CanonicalDir(dir)
	if err != nil {
		return err
	}
	if r.forbidden(target) {
		return fmt.Errorf("工作区不能位于数据目录内，也不能包含数据目录：%s", target)
	}
	if !r.active.TryLock() {
		return ErrBusy
	}
	defer r.active.Unlock()

	r.mu.RLock()
	current := r.workDir
	oldRecent := append([]string(nil), r.recent...)
	r.mu.RUnlock()
	if target == current {
		return nil
	}

	newRecent := make([]string, 0, len(oldRecent)+2)
	newRecent = appendUnique(newRecent, target)
	newRecent = appendUnique(newRecent, current)
	newRecent = appendUnique(newRecent, oldRecent...)
	if len(newRecent) > recentLimit {
		newRecent = newRecent[:recentLimit]
	}
	if r.statePath != "" {
		if err := writeState(r.statePath, State{WorkDir: target, Recent: newRecent}); err != nil {
			return fmt.Errorf("保存工作区状态失败：%w", err)
		}
	}
	r.mu.Lock()
	r.workDir = target
	r.recent = newRecent
	r.mu.Unlock()
	return nil
}

// forbidden 判断目录是否与数据根重叠（位于数据根内或包含数据根）。
func (r *Root) forbidden(dir string) bool {
	if r.dataDir == "" {
		return false
	}
	if _, inside := WorkspaceRel(r.dataDir, dir); inside {
		return true
	}
	if _, contains := WorkspaceRel(dir, r.dataDir); contains {
		return true
	}
	return false
}

// CanonicalDir 校验目录存在且为目录，返回解析符号链接后的真实绝对路径。
func CanonicalDir(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("工作区目录不能为空")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("无法访问目录 %s：%w", dir, err)
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", fmt.Errorf("不是目录：%s", dir)
	}
	return filepath.Clean(real), nil
}

// canonicalOrClean 尽可能解析真实路径，失败时回退为词法绝对路径（用于初始目录与
// 尚未创建的数据根）：即使目标尚不存在，也解析其已存在祖先的符号链接，
// 避免 dataDir 因父目录链接与 canonical 目标不一致而漏判重叠。
func canonicalOrClean(dir string) string {
	if dir == "" {
		return ""
	}
	if real, err := CanonicalDir(dir); err == nil {
		return real
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	abs = filepath.Clean(abs)
	if real, err := resolveExistingSymlinks(abs); err == nil {
		return filepath.Clean(real)
	}
	return abs
}

// writeState 经 fileutil 原子写入 workspace.json（0600）。
func writeState(path string, st State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fileutil.WriteFile(path, data)
}

// prependUnique 把 dir 放到列表头部并去重。
func prependUnique(list []string, dir string) []string {
	out := make([]string, 0, len(list)+1)
	if dir != "" {
		out = append(out, dir)
	}
	out = appendUnique(out, list...)
	return out
}

// appendUnique 追加未出现过的目录。
func appendUnique(list []string, dirs ...string) []string {
	for _, d := range dirs {
		if d == "" {
			continue
		}
		seen := false
		for _, existing := range list {
			if existing == d {
				seen = true
				break
			}
		}
		if !seen {
			list = append(list, d)
		}
	}
	return list
}
