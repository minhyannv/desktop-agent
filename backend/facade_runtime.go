package backend

import (
	"fmt"
	"sort"
	"strings"

	"desktop-agent/backend/changes"
	"desktop-agent/backend/config"
	"desktop-agent/backend/mailer"
	"desktop-agent/backend/updatecheck"
	"desktop-agent/backend/usage"
	"desktop-agent/backend/usercommand"
)

func (s *System) UsageStats() usage.Snapshot {
	if s.usage == nil {
		return usage.Snapshot{Models: map[string]usage.Bucket{}}
	}
	return s.usage.Snapshot(s.SessionID())
}

// ListFileChanges 返回当前会话的文件变更记录（最新在前）。
// 其他会话、定时任务与旧版本未归属会话的记录不会混入当前会话。
func (s *System) ListFileChanges() []changes.Change {
	if s.changes == nil || s.agent == nil {
		return []changes.Change{}
	}
	return s.changes.ListForSession(s.agent.SessionID())
}

// RollbackFileChange 回滚当前会话的一条文件变更；跨会话记录一律拒绝。
func (s *System) RollbackFileChange(id string) error {
	defer s.bumpStateVersion()

	if s.changes == nil || s.agent == nil {
		return fmt.Errorf("变更跟踪未初始化")
	}
	return s.changes.RollbackForSession(s.agent.SessionID(), id)
}

// ClearFileChanges 清空当前会话的文件变更记录与备份（不影响其他会话）。
func (s *System) ClearFileChanges() {
	defer s.bumpStateVersion()

	if s.changes != nil && s.agent != nil {
		s.changes.DeleteSession(s.agent.SessionID())
	}
}

// ListUserCommands 返回用户自定义斜杠命令列表。
func (s *System) ListUserCommands() []usercommand.Info {
	if s.commands == nil {
		return []usercommand.Info{}
	}
	return s.commands.Infos()
}

// GetUserCommand 读取单条用户命令完整内容。
func (s *System) GetUserCommand(name string) (usercommand.Command, bool) {
	if s.commands == nil {
		return usercommand.Command{}, false
	}
	return s.commands.Get(name)
}

// SaveUserCommand 新建或更新用户自定义斜杠命令。
func (s *System) SaveUserCommand(srcName, content string) error {
	defer s.bumpStateVersion()

	if s.commands == nil {
		return fmt.Errorf("命令目录未初始化")
	}
	return s.commands.Save(srcName, content)
}

// DeleteUserCommand 删除用户自定义斜杠命令。
func (s *System) DeleteUserCommand(name string) error {
	defer s.bumpStateVersion()

	if s.commands == nil {
		return fmt.Errorf("命令目录未初始化")
	}
	return s.commands.Delete(name)
}

// SetTheme 设置界面主题（system/light/dark）。
func (s *System) SetTheme(theme string) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetTheme(theme); err != nil {
		return err
	}
	s.logConfigUpdated("setTheme", "theme", theme)
	return nil
}

// SetLanguage 设置界面语言（zh/en）。
func (s *System) SetLanguage(lang string) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetLanguage(lang); err != nil {
		return err
	}
	s.logConfigUpdated("setLanguage", "language", lang)
	return nil
}

// SetUpdateSource 设置更新检查源地址。
func (s *System) SetUpdateSource(url string) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetUpdateSource(url); err != nil {
		return err
	}
	s.logConfigUpdated("setUpdateSource", "url", url)
	return nil
}

// CheckUpdate 从配置的更新源检查新版本。
func (s *System) CheckUpdate() (updatecheck.Info, error) {
	src := s.cfg.UIPreferencesInfo().UpdateSource
	if strings.TrimSpace(src) == "" {
		return updatecheck.Info{}, fmt.Errorf("未配置更新源，请在设置中填写")
	}
	return updatecheck.Check(s.ctx, Version, src)
}

// DownloadUpdate 下载更新包到指定路径并校验可选 SHA256。
func (s *System) DownloadUpdate(url, destPath, sha string) error {
	return updatecheck.Download(s.ctx, url, destPath, sha)
}

// SetSMTP 更新 SMTP 邮件发送配置并落盘。send_email 工具每次发信实时读配置，无需额外热切换。
func (s *System) SetSMTP(cfg SMTPConfig) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetSMTP(cfg); err != nil {
		return err
	}
	s.logConfigUpdated("setSMTP", "host", cfg.Host, "port", cfg.Port, "enabled", cfg.Enabled)
	return nil
}

// SetWebSearch 更新联网搜索配置并落盘。web_search 工具每次执行时实时读取配置，
// 保存后无需重启，下一次搜索立即使用新后端/Key/结果数。
// 规范化（provider 回退、Key 去空白、结果数收敛）由 config.SetWebSearch 负责。
func (s *System) SetWebSearch(cfg WebSearchConfig) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetWebSearch(cfg); err != nil {
		return err
	}
	s.logConfigUpdated("setWebSearch", "provider", cfg.Provider, "maxResults", cfg.MaxResults)
	return nil
}

// SetTimezone 更新时区配置并落盘（空串 = 跟随系统本地时区）。
// get_current_time 每次执行时实时读取配置，保存后下一次查询立即生效；
// 非法 IANA 名称返回错误且不改动配置。
func (s *System) SetTimezone(name string) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetTimezone(name); err != nil {
		return err
	}
	s.logConfigUpdated("setTimezone", "timezone", name)
	return nil
}

// TestSMTP 用给定的（可能尚未保存的）配置发送一封测试邮件，供设置页验证 send_email 连通性。
func (s *System) TestSMTP(cfg SMTPConfig, to string) error {
	// 测试发信强制启用，避免草稿里 Enabled 未勾就测不了；其余必填项仍由 Send 校验。
	c := cfg
	c.Enabled = true
	return mailer.New(c).Send(to, "desktop-agent 邮件测试", "这是一封来自 desktop-agent 的测试邮件。\n如果你收到它，说明 SMTP 配置可用于 send_email 工具。")
}

// SetToolEnabled 设置内置工具开关（下一回合的工具池与系统提示生效）。
// 返回写盘错误：UI 侧需要给用户真实的保存回执。
func (s *System) SetToolEnabled(name string, enabled bool) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetToolEnabled(name, enabled); err != nil {
		return err
	}
	s.agent.RefreshContext()
	s.logConfigUpdated("setToolEnabled", "tool", name, "enabled", enabled)
	return nil
}

// Permissions 返回工具审批配置快照：默认模式、越过工作区模式、按工具的显式配置，
// 以及当前可单独配置审批的工具名（共享表 + 仅主 Agent 工具 + MCP 工具池，排序）。
func (s *System) Permissions() PermissionSettings {
	p := s.cfg.Permissions()
	seen := make(map[string]bool)
	names := make([]string, 0)
	for _, info := range s.allToolInfos() {
		// ask_user 的弹窗本身就是用户决策，策略层恒放行；不列为可配置项，
		// 避免 UI 给出改了也不生效的审批选项（禁用请走工具开关）。
		if info.Name != "ask_user" && !seen[info.Name] {
			seen[info.Name] = true
			names = append(names, info.Name)
		}
	}
	for _, name := range s.mcp.ToolPoolNames() {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return PermissionSettings{
		Default:          p.Default,
		OutsideWorkspace: p.OutsideWorkspace,
		Tools:            p.Tools,
		ToolNames:        names,
	}
}

// SetPermissionMode 更新一个审批对象的模式并落盘，下一次工具调用即时按新值判定。
// target 为 PermissionTargetDefault / PermissionTargetOutsideWorkspace 或工具名；
// 工具名 target 传空 mode 表示删除该工具的覆盖（改回跟随默认）。
func (s *System) SetPermissionMode(target, mode string) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetPermission(target, mode); err != nil {
		return err
	}
	s.logConfigUpdated("setPermissionMode", "target", target, "mode", mode)
	return nil
}

// ScriptHooks 返回用户脚本 hook 配置快照（内置安全 hook 不在其中）。
func (s *System) ScriptHooks() []ScriptHookConfig { return s.cfg.ScriptHooksInfo() }

// SetScriptHooks 校验并整体替换用户脚本 hook 列表，落盘后下一次事件触发即生效。
func (s *System) SetScriptHooks(list []ScriptHookConfig) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetScriptHooks(list); err != nil {
		return err
	}
	s.logConfigUpdated("setScriptHooks", "count", len(list))
	return nil
}

// SetSkillEnabled 设置技能开关（下一回合的系统提示生效，load_skill 同步拦截）。
// 返回写盘错误：UI 侧需要给用户真实的保存回执。
func (s *System) SetSkillEnabled(name string, enabled bool) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetSkillEnabled(name, enabled); err != nil {
		return err
	}
	s.agent.RefreshContext()
	s.logConfigUpdated("setSkillEnabled", "skill", name, "enabled", enabled)
	return nil
}

// SetSensitiveWordEnabled 更新敏感词检测开关并落盘。
// 先切内存（主代理与 cron 子代理共用同一 Service，即时生效）再落盘：
// 写盘失败时本进程内已生效，与 SetToolEnabled 同口径。
func (s *System) SetSensitiveWordEnabled(enabled bool) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetSensitiveWordEnabled(enabled); err != nil {
		return err
	}
	s.sw.SetEnabled(enabled)
	s.logConfigUpdated("setSensitiveWordEnabled", "enabled", enabled)
	return nil
}

// GetSkill 返回单个技能的完整内容（编辑用）。
func (s *System) GetSkill(name string) (Skill, bool) { return s.skills.Get(name) }

// WriteSkill 写入完整 SKILL.md 内容（UI 编辑入口）。
// srcName 非空表示编辑该既有技能（支持改名）；校验错误原样返回给 UI。
// 成功后刷新系统提示上下文：新技能从下一回合即可被模型发现，无需重启。
func (s *System) WriteSkill(srcName, content string) error {
	defer s.bumpStateVersion()

	if err := s.skills.WriteSkill(srcName, content); err != nil {
		return err
	}
	s.agent.RefreshContext()
	s.logger().Info("skill written", "src", srcName)
	return nil
}

// ImportSkillZip 从 zip 压缩包导入一个技能，返回技能名；冲突与
// 校验错误原样返回给 UI。成功后刷新系统提示上下文（同 WriteSkill）。
func (s *System) ImportSkillZip(zipPath string) (string, error) {
	defer s.bumpStateVersion()

	name, err := s.skills.ImportSkillZip(zipPath)
	if err != nil {
		return "", err
	}
	s.logger().Info("skill imported", "name", name, "zip", zipPath)
	s.agent.RefreshContext()
	return name, nil
}

// DeleteSkill 删除一个技能并刷新注册表（UI 编辑入口）。
// 成功后刷新系统提示上下文，被删技能不再出现在下一回合的系统提示里。
func (s *System) DeleteSkill(name string) error {
	defer s.bumpStateVersion()

	if err := s.skills.DeleteSkill(name); err != nil {
		return err
	}
	s.agent.RefreshContext()
	s.logger().Info("skill deleted", "name", name)
	return nil
}

// SetMCPServerEnabled 设置 MCP 服务器启用状态；服务器不存在返回错误。
// 启用状态持久化到配置：启用即异步自动连接，禁用即断开连接。
func (s *System) SetMCPServerEnabled(name string, enabled bool) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetMCPServerEnabled(name, enabled); err != nil {
		return err
	}
	if enabled {
		// 连接是网络/进程 IO（最长 30s）：放后台，前端经状态轮询看到结果。
		seq := s.beginMCPOp(name)
		s.connectMCPAsync("mcp.enable", name, seq, "mcp: connect on enable failed")
	} else {
		s.beginMCPOp(name)
		s.mcp.Disconnect(name)
	}
	return nil
}

// ConnectMCPServer 连接一个 MCP 服务器（用户从 UI 触发，支持交互式 OAuth 授权）。
// 成功返回空串，失败返回原因文本（同时记录在状态快照 LastError 中）。
func (s *System) ConnectMCPServer(name string) string {
	defer s.bumpStateVersion()

	return s.mcp.ConnectInteractive(name)
}

// DisconnectMCPServer 断开一个 MCP 服务器连接（幂等，未连接时空操作）。
func (s *System) DisconnectMCPServer(name string) {
	defer s.bumpStateVersion()

	s.beginMCPOp(name)
	s.mcp.Disconnect(name)
}

// SetMCPToolEnabled 设置服务器内单个 MCP 工具的启用状态（下一回合工具池生效）。
func (s *System) SetMCPToolEnabled(server, tool string, enabled bool) error {
	defer s.bumpStateVersion()

	return s.cfg.SetMCPToolEnabled(server, tool, enabled)
}

// GetMCPServerConfig 返回指定 MCP 服务器的完整配置（编辑表单回填用）。
// 返回副本；服务器不存在时 ok 为 false。
func (s *System) GetMCPServerConfig(name string) (MCPServerConfig, bool) {
	sc, ok := s.cfg.MCPServerConfigs()[name]
	if !ok {
		return MCPServerConfig{}, false
	}
	return *sc, true
}

// AddMCPServer 新增或更新一个 MCP 服务器配置。
// transport 需显式提供 stdio/sse/http；sse/http 需提供 url（可带 headers），stdio 需提供 command；
// authType 为 none/oauth（空视为 none）。
func (s *System) AddMCPServer(name, transport, url, command string, args, env []string, headers map[string]string, authType string) error {
	defer s.bumpStateVersion()

	return s.cfg.SetMCPServer(name, config.MCPServerConfig{
		Transport: transport,
		URL:       url,
		Headers:   headers,
		Command:   command,
		Args:      args,
		Env:       env,
		AuthType:  authType,
	})
}

// RemoveMCPServer 删除一个 MCP 服务器配置；落盘成功后再断开连接，
// 配置删除失败（不存在/写盘失败）时保持连接不受影响。
func (s *System) RemoveMCPServer(name string) error {
	defer s.bumpStateVersion()

	if err := s.cfg.RemoveMCPServer(name); err != nil {
		return err
	}
	s.beginMCPOp(name)
	s.mcp.Disconnect(name)
	return nil
}

// ListPlugins 返回全部已安装插件的快照（按名称排序，包含加载失败的条目）。
