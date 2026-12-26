package backend

import (
	"fmt"
	"sort"
	"strings"

	"desktop-agent/backend/plugin"
	"desktop-agent/backend/textutil"
)

func (s *System) ListPlugins() []PluginInfo {
	if s.plugins == nil {
		return []PluginInfo{}
	}
	return s.plugins.List()
}

// InstallPluginDir 校验并安装一个本地插件目录（复制到缓存副本），返回插件名。
// 安装后默认不启用：启用需经 SetPluginEnabled 由用户显式确认（插件 hooks/MCP 会执行外部进程）。
func (s *System) InstallPluginDir(path string) (string, error) {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return "", fmt.Errorf("插件管理器未初始化")
	}
	name, err := s.plugins.InstallDir(path)
	if err != nil {
		return "", err
	}
	s.logger().Info("plugin installed", "plugin", name)
	return name, nil
}

// ImportPluginZip 从 zip 压缩包安装插件（不自动启用），返回插件名。
func (s *System) ImportPluginZip(zipPath string) (string, error) {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return "", fmt.Errorf("插件管理器未初始化")
	}
	name, err := s.plugins.InstallZip(zipPath)
	if err != nil {
		return "", err
	}
	s.logger().Info("plugin imported", "plugin", name)
	return name, nil
}

// SetPluginEnabled 启用/停用一个插件：
//   - 启用：技能以「插件名:技能名」注册进 SkillCatalog（只读），MCP 服务器进入工具池视图并异步连接，
//     hooks 追加到脚本 hook 链；写盘失败或技能同步失败回滚启用状态。
//   - 停用：断开其 MCP 服务器、移除技能与 hooks（下一回合生效）。
func (s *System) SetPluginEnabled(name string, enabled bool) error {
	defer s.bumpStateVersion()

	if s.plugins == nil || s.skills == nil || s.mcp == nil {
		return fmt.Errorf("插件运行时未初始化")
	}
	info, ok := s.plugins.Get(name)
	if !ok {
		return fmt.Errorf("插件不存在：%s", name)
	}
	if enabled && info.Error != "" {
		return fmt.Errorf("插件 %q 加载失败，无法启用：%s", name, info.Error)
	}
	if enabled {
		if cfgInfo, cfgErr := s.plugins.UserConfig(name); cfgErr == nil && len(cfgInfo.Missing) > 0 {
			return fmt.Errorf("插件 %q 缺少必填配置：%s，请先在插件配置中填写", name, strings.Join(cfgInfo.Missing, "、"))
		}
	}
	if err := s.plugins.SetEnabled(name, enabled); err != nil {
		return err
	}
	if err := syncPluginSkills(s.skills, s.plugins); err != nil {
		// 技能同步失败：回滚启用状态并恢复原技能集合，避免留下半启用状态。
		_ = s.plugins.SetEnabled(name, !enabled)
		_ = syncPluginSkills(s.skills, s.plugins)
		return err
	}
	if enabled {
		for _, raw := range info.MCPServers {
			serverID := plugin.ServerKey(name, raw)
			seq := s.beginMCPOp(serverID)
			s.connectMCPAsync("plugin.mcpConnect", serverID, seq, "plugin: mcp connect on enable failed")
		}
	} else {
		for _, raw := range info.MCPServers {
			serverID := plugin.ServerKey(name, raw)
			s.beginMCPOp(serverID)
			s.mcp.Disconnect(serverID)
		}
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logConfigUpdated("setPluginEnabled", "plugin", name, "enabled", enabled)
	return nil
}

// RemovePlugin 删除一个已安装插件（启用中的先停用并清理其技能/MCP/hooks 与数据目录）。
func (s *System) RemovePlugin(name string) error {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return fmt.Errorf("插件管理器未初始化")
	}
	info, ok := s.plugins.Get(name)
	if !ok {
		return fmt.Errorf("插件不存在：%s", name)
	}
	if info.Enabled {
		if err := s.SetPluginEnabled(name, false); err != nil {
			return err
		}
	}
	if err := s.plugins.Remove(name); err != nil {
		return err
	}
	if s.skills != nil {
		if err := syncPluginSkills(s.skills, s.plugins); err != nil {
			s.logger().Warn("plugin: sync skills after remove failed", "plugin", name, "error", err)
		}
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	return nil
}

// ListSlashCommands 返回已启用插件提供的斜杠命令快照（按限定名排序）。
func (s *System) ListSlashCommands() []SlashCommandInfo {
	out := make([]SlashCommandInfo, 0)
	if s.commands != nil {
		for _, info := range s.commands.Infos() {
			out = append(out, SlashCommandInfo{Name: info.Name, Description: info.Description})
		}
	}
	if s.plugins != nil {
		out = append(out, s.plugins.SlashCommands()...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ExpandSlashCommand 把 "/plugin:command args" 展开为提示词；未匹配返回 ("", false)。
func (s *System) ExpandSlashCommand(input string) (string, bool) {
	if s.commands != nil {
		if expanded, ok := s.commands.Expand(input); ok {
			return expanded, true
		}
	}
	if s.plugins == nil {
		return "", false
	}
	return s.plugins.ExpandSlashCommand(input)
}

// expandSlashInput 把命中已启用斜杠指令的输入展开为发给模型的提示词；
// 未命中或展开为空时原样返回。气泡展示与会话落盘保留用户原始输入。
func (s *System) expandSlashInput(input string) string {
	if strings.HasPrefix(input, "/") {
		if expanded, ok := s.ExpandSlashCommand(input); ok && strings.TrimSpace(expanded) != "" {
			return expanded
		}
	}
	return input
}

// GetPluginConfig 返回插件 userConfig 的表单快照（敏感值不回显）。
func (s *System) GetPluginConfig(name string) (PluginConfigInfo, error) {
	if s.plugins == nil {
		return PluginConfigInfo{}, fmt.Errorf("插件管理器未初始化")
	}
	return s.plugins.UserConfig(name)
}

// SetPluginConfig 保存插件 userConfig 并重载其展开配置；启用中的插件会重连其 MCP 服务器使新配置生效。
func (s *System) SetPluginConfig(name string, values map[string]any) error {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return fmt.Errorf("插件管理器未初始化")
	}
	if err := s.plugins.SetUserConfig(name, values); err != nil {
		return err
	}
	info, ok := s.plugins.Get(name)
	if ok && info.Enabled && s.mcp != nil {
		for _, raw := range info.MCPServers {
			serverID := plugin.ServerKey(name, raw)
			s.beginMCPOp(serverID)
			s.mcp.Disconnect(serverID)
			seq := s.beginMCPOp(serverID)
			s.connectMCPAsync("plugin.mcpReconnect", serverID, seq, "plugin: mcp reconnect after config change failed")
		}
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logConfigUpdated("setPluginConfig", "plugin", name)
	return nil
}

// ListMarketplaces 返回已添加插件市场的快照（按名称排序）。
func (s *System) ListMarketplaces() []MarketplaceInfo {
	if s.plugins == nil {
		return []MarketplaceInfo{}
	}
	out := s.plugins.Marketplaces()
	if out == nil {
		return []MarketplaceInfo{}
	}
	return out
}

// UpdateMarketplacePlugin 从已缓存市场更新一个已安装插件（保留数据目录与启用状态）；
// 启用中的插件会同步技能并重连其 MCP 服务器使新版本生效。
func (s *System) UpdateMarketplacePlugin(market, pluginName string) (string, error) {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return "", fmt.Errorf("插件管理器未初始化")
	}
	oldInfo, _ := s.plugins.Get(pluginName)
	name, err := s.plugins.UpdateMarketplacePlugin(market, pluginName)
	if err != nil {
		return "", err
	}
	if s.skills != nil {
		if err := syncPluginSkills(s.skills, s.plugins); err != nil {
			s.logger().Warn("plugin: sync skills after update failed", "plugin", name, "error", err)
		}
	}
	if oldInfo.Enabled && s.mcp != nil {
		newInfo, _ := s.plugins.Get(name)
		// 先断开新旧声明涉及的服务器，再连接新版本声明的服务器。
		seen := map[string]bool{}
		for _, raw := range append(append([]string(nil), oldInfo.MCPServers...), newInfo.MCPServers...) {
			serverID := plugin.ServerKey(name, raw)
			if seen[serverID] {
				continue
			}
			seen[serverID] = true
			s.beginMCPOp(serverID)
			s.mcp.Disconnect(serverID)
		}
		for _, raw := range newInfo.MCPServers {
			serverID := plugin.ServerKey(name, raw)
			seq := s.beginMCPOp(serverID)
			s.connectMCPAsync("plugin.mcpReconnect", serverID, seq, "plugin: mcp reconnect after update failed")
		}
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logger().Info("plugin updated from marketplace", "plugin", name, "marketplace", market)
	return name, nil
}

// AddMarketplace 拉取并添加一个插件市场（本地目录 / Git 仓库 / owner-repo / npm:包名）。
func (s *System) AddMarketplace(source string) (string, error) {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return "", fmt.Errorf("插件管理器未初始化")
	}
	name, err := s.plugins.AddMarketplace(source)
	if err != nil {
		return "", err
	}
	s.logger().Info("plugin marketplace added", "marketplace", name, "source", textutil.RedactSecrets(source))
	return name, nil
}

// RemoveMarketplace 移除一个插件市场记录与缓存（不影响已安装插件）。
func (s *System) RemoveMarketplace(name string) error {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return fmt.Errorf("插件管理器未初始化")
	}
	if err := s.plugins.RemoveMarketplace(name); err != nil {
		return err
	}
	s.logConfigUpdated("removeMarketplace", "marketplace", name)
	return nil
}

// RefreshMarketplace 按记录来源刷新一个插件市场的缓存。
func (s *System) RefreshMarketplace(name string) error {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return fmt.Errorf("插件管理器未初始化")
	}
	if err := s.plugins.RefreshMarketplace(name); err != nil {
		return err
	}
	s.logConfigUpdated("refreshMarketplace", "marketplace", name)
	return nil
}

// InstallMarketplacePlugin 从已缓存市场安装指定插件（不自动启用），返回插件名。
func (s *System) InstallMarketplacePlugin(market, pluginName string) (string, error) {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return "", fmt.Errorf("插件管理器未初始化")
	}
	name, err := s.plugins.InstallMarketplacePlugin(market, pluginName)
	if err != nil {
		return "", err
	}
	s.logger().Info("plugin installed from marketplace", "plugin", name, "marketplace", market)
	return name, nil
}
