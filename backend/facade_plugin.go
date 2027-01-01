package backend

import (
	"sort"
	"strings"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/textutil"
)

// ListPlugins 返回已安装插件快照（按名称排序）。
func (s *System) ListPlugins() []PluginInfo {
	if s.plugins == nil {
		return []PluginInfo{}
	}
	return s.plugins.List()
}

// RemovePlugin 卸载一个插件并移除其提供的技能。
func (s *System) RemovePlugin(name string) error {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return errcode.Errorf(errcode.ErrPluginManagerIsNotInitialized)
	}
	if err := s.plugins.RemovePlugin(name); err != nil {
		return err
	}
	s.syncPluginSkills()
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	return nil
}

// syncPluginSkills 把已安装插件的技能同步进技能目录；用户与内置技能始终优先。
func (s *System) syncPluginSkills() {
	if s.skills == nil || s.plugins == nil {
		return
	}
	if err := s.skills.SetExternalSkills(s.plugins.ExternalSkills()); err != nil {
		s.logger().Warn("plugin: sync skills failed", "error", err)
	}
}

// ListSlashCommands 返回用户自定义斜杠命令快照（按名称排序）。
func (s *System) ListSlashCommands() []SlashCommandInfo {
	out := make([]SlashCommandInfo, 0)
	if s.commands != nil {
		for _, info := range s.commands.Infos() {
			out = append(out, SlashCommandInfo{Name: info.Name, Description: info.Description})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ExpandSlashCommand 把 "/命令 args" 展开为提示词；未匹配返回 ("", false)。
func (s *System) ExpandSlashCommand(input string) (string, bool) {
	if s.commands == nil {
		return "", false
	}
	return s.commands.Expand(input)
}

// expandSlashInput 把命中斜杠指令的输入展开为发给模型的提示词；
// 未命中或展开为空时原样返回。气泡展示与会话落盘保留用户原始输入。
func (s *System) expandSlashInput(input string) string {
	if strings.HasPrefix(input, "/") {
		if expanded, ok := s.ExpandSlashCommand(input); ok && strings.TrimSpace(expanded) != "" {
			return expanded
		}
	}
	return input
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

// UpdateMarketplacePlugin 从已安装插件所属市场更新插件；更新后立即重载其技能。
func (s *System) UpdateMarketplacePlugin(market, pluginName string) (string, error) {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return "", errcode.Errorf(errcode.ErrPluginManagerIsNotInitialized)
	}
	name, err := s.plugins.UpdateMarketplacePlugin(market, pluginName)
	if err != nil {
		return "", err
	}
	s.syncPluginSkills()
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logger().Info("plugin updated from marketplace", "plugin", name, "marketplace", market)
	return name, nil
}

// AddMarketplace 添加或刷新一个插件市场（本地目录 / Git 仓库 / owner-repo）。
func (s *System) AddMarketplace(source string) (string, error) {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return "", errcode.Errorf(errcode.ErrPluginManagerIsNotInitialized)
	}
	name, err := s.plugins.AddMarketplace(source)
	if err != nil {
		return "", err
	}
	s.logger().Info("plugin marketplace added", "marketplace", name, "source", textutil.RedactSecrets(source))
	return name, nil
}

// RemoveMarketplace 移除一个插件市场记录与远程缓存（不影响已安装插件）。
func (s *System) RemoveMarketplace(name string) error {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return errcode.Errorf(errcode.ErrPluginManagerIsNotInitialized)
	}
	if err := s.plugins.RemoveMarketplace(name); err != nil {
		return err
	}
	s.logConfigUpdated("removeMarketplace", "marketplace", name)
	return nil
}

// RefreshMarketplace 重新读取本地市场或刷新远程市场缓存。
func (s *System) RefreshMarketplace(name string) error {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return errcode.Errorf(errcode.ErrPluginManagerIsNotInitialized)
	}
	if err := s.plugins.RefreshMarketplace(name); err != nil {
		return err
	}
	s.logConfigUpdated("refreshMarketplace", "marketplace", name)
	return nil
}

// InstallMarketplacePlugin 从市场安装指定插件；插件只含技能，安装后技能立即可用。
func (s *System) InstallMarketplacePlugin(market, pluginName string) (string, error) {
	defer s.bumpStateVersion()

	if s.plugins == nil {
		return "", errcode.Errorf(errcode.ErrPluginManagerIsNotInitialized)
	}
	name, err := s.plugins.InstallMarketplacePlugin(market, pluginName)
	if err != nil {
		return "", err
	}
	s.syncPluginSkills()
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logger().Info("plugin installed from marketplace", "plugin", name, "marketplace", market)
	return name, nil
}
