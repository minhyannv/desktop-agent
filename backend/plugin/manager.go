package plugin

import (
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"desktop-agent/backend/errcode"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/skill"
)

// Info 是插件列表的只读快照。
type Info struct {
	Name        string
	Marketplace string
	Version     string
	Description string
	Dir         string
	Skills      []string
	Warnings    []string
	Error       string // 加载/校验失败原因（非空表示该插件不可用）
}

// Manager 管理 plugins/ 下的插件目录、市场缓存与 installed.json。
// 已安装插件只提供技能，没有启停状态或用户配置。
type Manager struct {
	dataDir string
	root    string
	log     *slog.Logger

	opMu    sync.Mutex // 串行化安装/卸载/市场操作
	mu      sync.RWMutex
	bundles map[string]*Bundle
	broken  map[string]string
	entries map[string]Installed
}

// NewManager 创建管理器，清理上次异常退出留下的临时目录并加载已安装插件。
func NewManager(dataDir string, loggers ...*slog.Logger) *Manager {
	m := &Manager{
		dataDir: dataDir,
		root:    RootDir(dataDir),
		log:     logkit.Or(loggers...),
		bundles: map[string]*Bundle{},
		broken:  map[string]string{},
		entries: map[string]Installed{},
	}
	m.cleanupTempDirs()
	m.Reload()
	return m
}

func (m *Manager) logger() *slog.Logger { return logkit.Or(m.log) }

func (m *Manager) marketplaceRoot() string { return filepath.Join(m.root, "marketplaces") }

func (m *Manager) pluginDir(name string) (string, error) {
	if err := ValidName(name); err != nil {
		return "", errcode.Errorf(errcode.ErrInvalidPluginName, name, err)
	}
	return filepath.Join(m.root, name), nil
}

func (m *Manager) marketplaceDir(name string) (string, error) {
	if err := ValidName(name); err != nil {
		return "", errcode.Errorf(errcode.ErrInvalidMarketplaceName, name, err)
	}
	return filepath.Join(m.marketplaceRoot(), name), nil
}

// Reload 按 installed.json 重建运行时索引；缺失或无法加载的插件记入 broken 供界面展示。
func (m *Manager) Reload() {
	reg, err := loadRegistry(m.dataDir)
	if err != nil {
		m.logger().Warn("plugin: load registry failed", "error", err)
		m.mu.Lock()
		m.bundles = map[string]*Bundle{}
		m.broken = map[string]string{}
		m.entries = map[string]Installed{}
		m.mu.Unlock()
		return
	}
	bundles := map[string]*Bundle{}
	broken := map[string]string{}
	entries := make(map[string]Installed, len(reg.Plugins))
	for name, inst := range reg.Plugins {
		entries[name] = inst
		dir, err := m.pluginDir(name)
		if err != nil {
			broken[name] = err.Error()
			continue
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			broken[name] = "插件目录不存在：" + dir
			continue
		}
		bundle, err := LoadBundle(dir, name)
		if err != nil {
			m.logger().Warn("plugin: load installed plugin failed", "plugin", name, "error", err)
			broken[name] = err.Error()
			continue
		}
		if len(bundle.Skills) == 0 {
			broken[name] = strings.Join(bundle.Warnings, "；")
			if broken[name] == "" {
				broken[name] = "插件未包含有效技能"
			}
			continue
		}
		bundles[name] = bundle
	}
	m.mu.Lock()
	m.bundles = bundles
	m.broken = broken
	m.entries = entries
	m.mu.Unlock()
}

// List 返回全部已安装插件快照（按名称排序），包含加载失败的条目。
func (m *Manager) List() []Info {
	m.mu.RLock()
	defer m.mu.RUnlock()
	names := make([]string, 0, len(m.entries))
	seen := map[string]bool{}
	for name := range m.entries {
		names = append(names, name)
		seen[name] = true
	}
	for name := range m.broken {
		if !seen[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := make([]Info, 0, len(names))
	for _, name := range names {
		inst := m.entries[name]
		info := Info{
			Name:        name,
			Marketplace: inst.Marketplace,
			Version:     inst.Version,
			Skills:      []string{},
			Warnings:    []string{},
		}
		if dir, err := m.pluginDir(name); err == nil {
			info.Dir = dir
		}
		if msg, bad := m.broken[name]; bad {
			info.Error = msg
			out = append(out, info)
			continue
		}
		b := m.bundles[name]
		if b == nil {
			continue
		}
		if b.Version != "" {
			info.Version = b.Version
		}
		info.Description = b.Description
		info.Warnings = append(info.Warnings, b.Warnings...)
		for _, s := range b.Skills {
			info.Skills = append(info.Skills, s.Name)
		}
		out = append(out, info)
	}
	return out
}

// Get 返回单个已安装插件快照。
func (m *Manager) Get(name string) (Info, bool) {
	for _, info := range m.List() {
		if info.Name == name {
			return info, true
		}
	}
	return Info{}, false
}

// ExternalSkills 返回已安装插件注册到技能目录的全部技能（owner → 技能）。
// owner 形如 "plugin:<插件名>"；同名技能按插件名顺序后写覆盖先写，用户技能仍优先。
func (m *Manager) ExternalSkills() map[string][]skill.ExternalSkill {
	m.mu.RLock()
	defer m.mu.RUnlock()
	names := make([]string, 0, len(m.bundles))
	for name := range m.bundles {
		names = append(names, name)
	}
	sort.Strings(names)
	groups := make(map[string][]skill.ExternalSkill, len(names))
	for _, name := range names {
		b := m.bundles[name]
		list := make([]skill.ExternalSkill, 0, len(b.Skills))
		for _, ref := range b.Skills {
			list = append(list, skill.ExternalSkill{
				Name:  ref.Name,
				Dir:   ref.Dir,
				Skill: ref.Skill,
			})
		}
		groups["plugin:"+name] = list
	}
	return groups
}

// cleanupTempDirs 清理上次异常退出留下的安装暂存/备份目录；若备份目录对应的插件目录缺失，
// 只有注册表仍登记该插件时才恢复（卸载已成功但删备份前崩溃的情况必须清理，不能复活插件）。
func (m *Manager) cleanupTempDirs() {
	entries, err := os.ReadDir(m.root)
	if err != nil {
		return
	}
	reg, regErr := loadRegistry(m.dataDir)
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), ".tmp-") {
			continue
		}
		p := filepath.Join(m.root, e.Name())
		if name, ok := strings.CutPrefix(e.Name(), ".tmp-rollback-"); ok && name != "" {
			if err := ValidName(name); err == nil {
				// 注册表不可读时无法判断卸载是否成功，保守恢复缺失目录，避免误删用户数据。
				if regErr == nil {
					if _, registered := reg.Plugins[name]; !registered {
						_ = os.RemoveAll(p)
						continue
					}
				}
				target := filepath.Join(m.root, name)
				if _, statErr := os.Stat(target); os.IsNotExist(statErr) {
					if renameErr := os.Rename(p, target); renameErr == nil {
						continue
					}
				}
			}
		}
		_ = os.RemoveAll(p)
	}
}
