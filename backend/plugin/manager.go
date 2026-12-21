// Package plugin 实现插件包（Claude Code / Codex 兼容布局）的本地安装、校验与启停。
//
// 边界：本包只负责「插件包」这一领域的数据与文件操作，不感知技能目录、MCP 连接器、
// hook 执行器等运行时；把插件组件挂到各子系统由 backend 的适配器完成。
package plugin

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
)

// StateStore 是插件启用状态的持久化端口（由 config.Config 适配）。
// 插件文件本身与状态分离：状态只存用户意图（启用了哪些插件），安装物在 plugins/ 目录。
type StateStore interface {
	PluginEnabled(name string) bool
	SetPluginEnabled(name string, enabled bool) error
}

// UserConfigStore 是插件 userConfig 持久化端口（由 config.Config 适配）。
type UserConfigStore interface {
	PluginUserConfig(name string) map[string]any
	SetPluginUserConfig(name string, values map[string]any) error
}

// MarketplaceStore 是插件市场记录持久化端口（由 config.Config 适配）。
type MarketplaceStore interface {
	PluginMarketplaces() map[string]string
	SetPluginMarketplace(name, source string) error
	RemovePluginMarketplace(name string) error
}

// Info 是插件列表的只读快照（UI 展示与启用确认用）。
type Info struct {
	Name        string
	Version     string
	Description string
	Dir         string // 已安装目录（只读展示）
	Enabled     bool
	Skills      []string // 技能原始名（未加命名空间）
	MCPServers  []string // MCP 服务器原始名
	// HookCommands 列出将执行的 hook（"Event: 命令"），启用确认时展示。
	HookCommands []string
	// MCPServerCommands 列出将连接/启动的 MCP 服务器（"名称: 命令 参数" 或 URL）。
	MCPServerCommands []string
	Commands          []string // 斜杠命令名（原始名）
	Agents            []string // 具名子代理名（原始名）
	ConfigFields      []string // userConfig 键名
	Warnings          []string
	Error             string // 加载/校验失败原因（非空表示该插件不可启用）
}

// Manager 管理 plugins/ 目录下的已安装插件与启用状态。
// 每个插件一份已安装副本；启动与每次安装/卸载后重扫目录。
type Manager struct {
	dataDir      string // 用户数据根（~/.desktop-agent）
	storeDir     string // dataDir/plugins
	installedDir string // plugins/installed/<name>/
	pluginsData  string // plugins/data/<name>/
	state        StateStore
	log          *slog.Logger

	mu      sync.RWMutex
	bundles map[string]*Bundle
	broken  map[string]string
}

// NewManager 创建管理器并扫描已安装插件。
func NewManager(dataDir string, state StateStore, loggers ...*slog.Logger) *Manager {
	m := &Manager{
		dataDir:      dataDir,
		storeDir:     filepath.Join(dataDir, "plugins"),
		installedDir: filepath.Join(dataDir, "plugins", "installed"),
		pluginsData:  filepath.Join(dataDir, "plugins", "data"),
		state:        state,
		log:          logkit.Or(loggers...),
		bundles:      map[string]*Bundle{},
		broken:       map[string]string{},
	}
	m.Reload()
	return m
}

// logger 返回注入的日志器；未注入时回退进程默认日志器。
func (m *Manager) logger() *slog.Logger { return logkit.Or(m.log) }

// pluginDataDir 返回指定插件的持久数据目录。
func (m *Manager) pluginDataDir(name string) string {
	return filepath.Join(m.pluginsData, name)
}

// Reload 重扫 installed 目录，重建运行时索引；加载失败的目录记入 broken 供 UI 展示。
func (m *Manager) Reload() {
	bundles := map[string]*Bundle{}
	broken := map[string]string{}

	entries, err := os.ReadDir(m.installedDir)
	if err != nil && !os.IsNotExist(err) {
		m.logger().Warn("plugin: read installed dir failed", "dir", m.installedDir, "error", err)
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		name := e.Name()
		dir := filepath.Join(m.installedDir, name)
		var userVals map[string]any
		if us, ok := m.state.(UserConfigStore); ok && us != nil {
			userVals = us.PluginUserConfig(name)
		}
		b, err := LoadBundleWithConfig(dir, m.pluginDataDir(name), userVals)
		if err == nil && b.Name != name {
			err = fmt.Errorf("安装目录名（%s）与 manifest name（%s）不一致", name, b.Name)
		}
		if err != nil {
			m.logger().Warn("plugin: load installed plugin failed", "plugin", name, "error", err)
			broken[name] = err.Error()
			continue
		}
		bundles[name] = b
	}

	m.mu.Lock()
	m.bundles = bundles
	m.broken = broken
	m.mu.Unlock()
}

// List 返回全部已安装插件快照（按名称排序），包含加载失败的条目。
func (m *Manager) List() []Info {
	m.mu.RLock()
	bundles := make(map[string]*Bundle, len(m.bundles))
	for k, v := range m.bundles {
		bundles[k] = v
	}
	broken := make(map[string]string, len(m.broken))
	for k, v := range m.broken {
		broken[k] = v
	}
	m.mu.RUnlock()

	names := make([]string, 0, len(bundles)+len(broken))
	for n := range bundles {
		names = append(names, n)
	}
	for n := range broken {
		names = append(names, n)
	}
	sort.Strings(names)

	out := make([]Info, 0, len(names))
	for _, name := range names {
		info := Info{
			Name:              name,
			Enabled:           m.state != nil && m.state.PluginEnabled(name),
			Skills:            []string{},
			MCPServers:        []string{},
			HookCommands:      []string{},
			MCPServerCommands: []string{},
			Commands:          []string{},
			Agents:            []string{},
			ConfigFields:      []string{},
			Warnings:          []string{},
		}
		if msg, bad := broken[name]; bad {
			info.Error = msg
			out = append(out, info)
			continue
		}
		b := bundles[name]
		info.Version = b.Version
		info.Description = b.Description
		info.Dir = b.Root
		info.Warnings = append(info.Warnings, b.Warnings...)
		for _, s := range b.Skills {
			info.Skills = append(info.Skills, s.Name)
		}
		for _, srv := range b.MCPServers {
			info.MCPServers = append(info.MCPServers, srv.Name)
			if srv.Transport == "stdio" {
				line := srv.Command
				if len(srv.Args) > 0 {
					line += " " + strings.Join(srv.Args, " ")
				}
				info.MCPServerCommands = append(info.MCPServerCommands, srv.Name+": "+line)
			} else {
				info.MCPServerCommands = append(info.MCPServerCommands, srv.Name+"（"+srv.Transport+"）: "+srv.URL)
			}
		}
		for _, h := range b.Hooks {
			info.HookCommands = append(info.HookCommands, h.Event+": "+h.Command)
		}
		for _, cmd := range b.Commands {
			info.Commands = append(info.Commands, cmd.Name)
		}
		for _, ag := range b.Agents {
			info.Agents = append(info.Agents, ag.Name)
		}
		for _, f := range b.UserConfig {
			info.ConfigFields = append(info.ConfigFields, f.Key)
		}
		out = append(out, info)
	}
	return out
}

// Get 返回单个插件的信息与是否存在。
func (m *Manager) Get(name string) (Info, bool) {
	for _, info := range m.List() {
		if info.Name == name {
			return info, true
		}
	}
	return Info{}, false
}

// EnabledBundles 返回当前已启用且加载成功的插件（按名称排序）。
func (m *Manager) EnabledBundles() []*Bundle {
	m.mu.RLock()
	defer m.mu.RUnlock()
	names := make([]string, 0, len(m.bundles))
	for name := range m.bundles {
		if m.state != nil && m.state.PluginEnabled(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := make([]*Bundle, 0, len(names))
	for _, name := range names {
		out = append(out, m.bundles[name])
	}
	return out
}

// SetEnabled 设置插件启用状态并持久化。
// 启用前要求插件存在且加载成功；停用允许对损坏插件执行（便于清理）但插件必须已安装。
func (m *Manager) SetEnabled(name string, enabled bool) error {
	if m.state == nil {
		return fmt.Errorf("插件状态存储未初始化")
	}
	m.mu.RLock()
	_, ok := m.bundles[name]
	_, bad := m.broken[name]
	m.mu.RUnlock()
	if !ok && !bad {
		return fmt.Errorf("插件不存在：%s", name)
	}
	if enabled {
		if bad {
			return fmt.Errorf("插件 %q 加载失败，无法启用：%s", name, m.brokenMsg(name))
		}
	}
	return m.state.SetPluginEnabled(name, enabled)
}

func (m *Manager) brokenMsg(name string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.broken[name]
}

// InstallDir 校验并安装一个本地插件目录：复制到缓存副本后原子落位；安装后不自动启用。
// 已存在同名插件时报错（需先移除）。
func (m *Manager) InstallDir(srcDir string) (string, error) {
	srcAbs, err := filepath.Abs(srcDir)
	if err != nil {
		return "", fmt.Errorf("解析插件目录失败: %w", err)
	}
	st, err := os.Stat(srcAbs)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("插件目录不存在: %s", srcDir)
	}
	// 预校验：先确认 manifest 与组件合法并拿到 name（dataDir 仅参与变量展开，不要求存在）。
	probe, err := LoadBundle(srcAbs, filepath.Join(m.pluginsData, "_probe"))
	if err != nil {
		return "", err
	}
	name := probe.Name
	target := filepath.Join(m.installedDir, name)
	if _, err := os.Stat(target); err == nil {
		return "", fmt.Errorf("插件 %q 已安装，请先移除后再安装", name)
	}
	if err := fileutil.MkdirAll(m.installedDir); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(m.installedDir, ".tmp-install-*")
	if err != nil {
		return "", fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmp)
	if err := copyDirTree(srcAbs, tmp); err != nil {
		return "", err
	}
	// 落位前用最终数据目录再校验一次（变量展开结果以最终安装位置为准）。
	if _, err := LoadBundle(tmp, m.pluginDataDir(name)); err != nil {
		return "", fmt.Errorf("插件校验失败: %w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", fmt.Errorf("插件落位失败: %w", err)
	}
	m.Reload()
	m.logger().Info("plugin: installed", "plugin", name, "source", srcAbs)
	return name, nil
}

// InstallZip 从 zip 压缩包导入并安装一个插件（不自动启用）；返回插件名。
// 解压先落临时目录校验，通过后原子挪入 installed 目录。
func (m *Manager) InstallZip(zipPath string) (string, error) {
	if err := fileutil.MkdirAll(m.installedDir); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(m.installedDir, ".tmp-import-*")
	if err != nil {
		return "", fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmp)
	if err := extractZipTo(zipPath, tmp); err != nil {
		return "", err
	}
	probe, err := LoadBundle(tmp, filepath.Join(m.pluginsData, "_probe"))
	if err != nil {
		return "", err
	}
	name := probe.Name
	target := filepath.Join(m.installedDir, name)
	if _, err := os.Stat(target); err == nil {
		return "", fmt.Errorf("插件 %q 已安装，请先移除后再安装", name)
	}
	if _, err := LoadBundle(tmp, m.pluginDataDir(name)); err != nil {
		return "", fmt.Errorf("插件校验失败: %w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", fmt.Errorf("插件落位失败: %w", err)
	}
	m.Reload()
	m.logger().Info("plugin: installed from zip", "plugin", name, "zip", zipPath)
	return name, nil
}

// Remove 删除已安装插件及其数据目录；启用中的插件必须先停用。
func (m *Manager) Remove(name string) error {
	if m.state != nil && m.state.PluginEnabled(name) {
		return fmt.Errorf("插件 %q 仍在启用中，请先停用", name)
	}
	target := filepath.Join(m.installedDir, name)
	if _, err := os.Stat(target); err != nil {
		return fmt.Errorf("插件不存在：%s", name)
	}
	if err := os.RemoveAll(target); err != nil {
		return fmt.Errorf("删除插件文件失败: %w", err)
	}
	if err := os.RemoveAll(m.pluginDataDir(name)); err != nil {
		m.logger().Warn("plugin: remove data dir failed", "plugin", name, "error", err)
	}
	m.Reload()
	m.logger().Info("plugin: removed", "plugin", name)
	return nil
}

// CleanTempDirs 清理安装目录下崩溃残留的 .tmp-* 临时目录（启动时调用）。
func (m *Manager) CleanTempDirs() {
	entries, err := os.ReadDir(m.installedDir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), ".tmp-") {
				_ = os.RemoveAll(filepath.Join(m.installedDir, e.Name()))
			}
		}
	}
	m.CleanupMarketplaceTemps()
}
