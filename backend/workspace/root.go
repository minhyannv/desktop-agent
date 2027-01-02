package workspace

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
)

// Provider 是工作目录的只读来源：文件工具、bash cwd、系统提示与 hooks 的统一来源。
// 每个会话运行时持有自己的只读 Provider，不存在进程级全局当前目录。
type Provider interface {
	Current() string
	Hold() (string, func())
}

// Static 是绑定到固定目录的只读 Provider。
type Static string

// Current 返回固定目录。
func (s Static) Current() string { return string(s) }

// Hold 返回固定目录与空释放函数。
func (s Static) Hold() (string, func()) { return string(s), func() {} }

// Workspace 是用户注册的一个工作区（文件夹）。
type Workspace struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsGit     bool   `json:"isGit"`
	CreatedAt int64  `json:"createdAt"`
}

// Registry 持久化多个工作区，替代原先的单当前目录 Root。
type Registry struct {
	mu      sync.RWMutex
	list    []Workspace
	path    string // workspaces.json 路径（"" = 不持久化）
	dataDir string // 规范化后的数据根（禁止工作区包含或位于其中）
}

// registryState 是 workspaces.json 的持久化形状。
type registryState struct {
	Workspaces []Workspace `json:"workspaces"`
}

// LoadRegistry 读取工作区列表；statePath 不存在时用 fallbackDir 播种一个默认工作区。
func LoadRegistry(fallbackDir, statePath, dataDir string, loggers ...*slog.Logger) *Registry {
	log := logkit.Or(loggers...)
	r := &Registry{path: statePath, dataDir: CanonicalOrClean(dataDir)}
	if statePath != "" {
		data, err := os.ReadFile(statePath)
		if err == nil {
			var st registryState
			if uerr := json.Unmarshal(data, &st); uerr == nil {
				r.list = filterValidWorkspaces(st.Workspaces, r.dataDir)
				return r
			} else {
				log.Warn("workspace: registry corrupted, starting empty", "path", statePath, "error", uerr)
			}
			r.list = nil
			return r
		}
		if !errors.Is(err, os.ErrNotExist) {
			log.Warn("workspace: registry unreadable, starting empty", "path", statePath, "error", err)
		}
	}
	if dir, err := CanonicalDir(fallbackDir); err == nil && !r.forbidden(dir) {
		ws := Workspace{ID: newWorkspaceID(), Name: workspaceName(dir), Path: dir, CreatedAt: time.Now().Unix()}
		r.list = []Workspace{ws}
		if err := r.saveLocked(); err != nil {
			log.Warn("workspace: save initial workspace failed", "error", err)
		}
	}
	return r
}

func newWorkspaceID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "ws-" + hex.EncodeToString(b[:])
	}
	return "ws-" + time.Now().Format("150405.000")
}

func workspaceName(dir string) string {
	clean := strings.TrimRight(dir, `/\`)
	if clean == "" {
		return dir
	}
	base := filepath.Base(clean)
	if base == "." || base == string(filepath.Separator) || base == "" {
		return clean
	}
	return base
}

func filterValidWorkspaces(in []Workspace, dataDir string) []Workspace {
	out := make([]Workspace, 0, len(in))
	seenID := make(map[string]bool, len(in))
	seenPath := make(map[string]bool, len(in))
	for _, w := range in {
		if w.ID == "" || w.Path == "" || seenID[w.ID] || seenPath[w.Path] {
			continue
		}
		if dataDir != "" && overlap(dataDir, CanonicalOrClean(w.Path)) {
			continue
		}
		seenID[w.ID] = true
		seenPath[w.Path] = true
		if w.Name == "" {
			w.Name = workspaceName(w.Path)
		}
		out = append(out, w)
	}
	return out
}

// List 返回工作区副本（按创建时间排序）。
func (r *Registry) List() []Workspace {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := append([]Workspace(nil), r.list...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

// Get 按 ID 查找工作区。
func (r *Registry) Get(id string) (Workspace, bool) {
	if r == nil || id == "" {
		return Workspace{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, w := range r.list {
		if w.ID == id {
			return w, true
		}
	}
	return Workspace{}, false
}

// First 返回列表中的第一个工作区（无工作区时 ok=false）。
func (r *Registry) First() (Workspace, bool) {
	list := r.List()
	if len(list) == 0 {
		return Workspace{}, false
	}
	return list[0], true
}

// Add 注册一个文件夹工作区；目录必须存在、不能与数据目录重叠、不能重复注册。
func (r *Registry) Add(dir string, isGit bool) (Workspace, error) {
	if r == nil {
		return Workspace{}, errors.New("workspace registry not initialized")
	}
	target, err := CanonicalDir(dir)
	if err != nil {
		return Workspace{}, err
	}
	if r.forbidden(target) {
		return Workspace{}, errcode.Errorf(errcode.ErrWorkspaceMustNotBeInsideOrContainTheDataDirectory, target)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.list {
		if CanonicalOrClean(w.Path) == target {
			return w, nil
		}
	}
	w := Workspace{
		ID:        newWorkspaceID(),
		Name:      workspaceName(target),
		Path:      target,
		IsGit:     isGit,
		CreatedAt: time.Now().UnixNano(),
	}
	oldList := append([]Workspace(nil), r.list...)
	r.list = append(r.list, w)
	if err := r.saveLocked(); err != nil {
		r.list = oldList
		return Workspace{}, errcode.Errorf(errcode.ErrFailedToSaveWorkspaceState, err)
	}
	return w, nil
}

// Remove 移除工作区注册项（不删除文件夹本身）。
func (r *Registry) Remove(id string) error {
	if r == nil {
		return errors.New("workspace registry not initialized")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.list {
		if r.list[i].ID == id {
			oldList := append([]Workspace(nil), r.list...)
			r.list = append(r.list[:i], r.list[i+1:]...)
			if err := r.saveLocked(); err != nil {
				r.list = oldList
				return err
			}
			return nil
		}
	}
	return errors.New("workspace not found")
}

func (r *Registry) forbidden(dir string) bool { return overlap(r.dataDir, dir) }

func (r *Registry) saveLocked() error {
	if r.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(registryState{Workspaces: r.list}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fileutil.WriteFile(r.path, data)
}

// overlap 判断两个目录是否互相包含（任一方位于另一方内即视为重叠）。
func overlap(dataDir, dir string) bool {
	if dataDir == "" || dir == "" {
		return false
	}
	if _, inside := WorkspaceRel(dataDir, dir); inside {
		return true
	}
	_, contains := WorkspaceRel(dir, dataDir)
	return contains
}

// CanonicalDir 校验目录存在且为目录，返回解析符号链接后的真实绝对路径。
func CanonicalDir(dir string) (string, error) {
	if dir == "" {
		return "", errcode.New(errcode.ErrWorkspaceDirectoryIsRequired)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", errcode.Errorf(errcode.ErrCannotAccessDirectory, dir, err)
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", errcode.Errorf(errcode.ErrNotADirectory, dir)
	}
	return filepath.Clean(real), nil
}

// CanonicalOrClean 尽可能解析真实路径，失败时回退为词法绝对路径（用于初始目录与
// 尚未创建的数据根）：即使目标尚不存在，也解析其已存在祖先的符号链接，
// 避免 dataDir 因父目录链接与 canonical 目标不一致而漏判重叠。
func CanonicalOrClean(dir string) string {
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
