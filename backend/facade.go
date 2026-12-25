package backend

import (
	"fmt"
	"runtime"
	"strings"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/session"
)

func (s *System) Config() ConfigInfo {
	info := s.cfg.LLMInfo()
	degraded, degradeReason := s.cfg.LoadDegraded()
	uiPrefs := s.cfg.UIPreferencesInfo()
	routing := s.cfg.ModelRoutingInfo()
	return ConfigInfo{
		Models:               info.Models,
		ActiveModel:          info.Model,
		Version:              Version,
		GoVersion:            runtime.Version(),
		WorkDir:              s.currentWorkspace(),
		ConfigPath:           s.cfg.Path(),
		SensitiveWordPath:    sensitiveWordsPath(s.dataDir),
		SMTP:                 s.cfg.SMTPInfo(),
		SensitiveWordEnabled: s.cfg.SensitiveWordEnabled(),
		MemoryEnabled:        s.cfg.MemoryEnabled(),
		WebSearch:            s.cfg.WebSearchInfo(),
		Timezone:             s.cfg.TimezoneInfo(),
		TimezoneOptions:      config.TimezoneOptions(),
		LoadDegraded:         degraded,
		DegradedReason:       degradeReason,
		Theme:                uiPrefs.Theme,
		Language:             uiPrefs.Language,
		UpdateSource:         uiPrefs.UpdateSource,
		KeychainKind:         s.keychainKind(),
		UtilityModel:         routing.UtilityModel,
		SubagentModel:        routing.SubagentModel,
		FallbackModels:       routing.FallbackModels,
		SessionModel:         s.cfg.SessionModel(s.agent.SessionID()),
	}
}

// 运行时配置修改全部持久化到 config.json，下一回合生效。

// logConfigUpdated 在配置写入成功后再记录变更日志：校验或落盘失败时
// 不留下「config updated」的误导记录。fields 为附加的结构化字段。
func (s *System) logConfigUpdated(op string, fields ...any) {
	s.logger().Info("config updated", append([]any{"op", op}, fields...)...)
}

// SetActiveModel 切换当前模型（输入框左下角选择器）；返回写盘错误。
func (s *System) SetActiveModel(name string) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetActiveModel(name); err != nil {
		return err
	}
	// 配置变更下一回合生效：进行中的回合在开头已绑定模型与客户端，不受影响。
	s.agent.ApplyConfig()
	s.logConfigUpdated("setActiveModel", "model", name)
	return nil
}

// SaveModelsAndRouting 原子保存模型列表、当前模型与模型路由（单次 config.json 落盘），
// 任一步校验或写盘失败时全部保持原值。
func (s *System) SaveModelsAndRouting(models []ModelEntry, active, utility, subagent string, fallbacks []string) error {
	defer s.bumpStateVersion()
	if err := s.cfg.SetModelsAndRouting(models, active, utility, subagent, fallbacks); err != nil {
		return err
	}
	if s.agent != nil {
		s.agent.ApplyConfig()
	}
	s.logConfigUpdated("saveModelsAndRouting", "count", len(models))
	return nil
}

// SaveModels 整体替换模型列表并指定当前模型；返回校验或写盘错误。
// 密钥写 SecretStore 与配置落盘的一致性由 config.Config.SetModels 统一收口。
func (s *System) SaveModels(models []ModelEntry, active string) error {
	defer s.bumpStateVersion()

	if err := s.cfg.SetModels(models, active); err != nil {
		return err
	}
	if s.agent != nil {
		s.agent.ApplyConfig()
	}
	s.logConfigUpdated("saveModels", "count", len(models), "active", active)
	return nil
}

// keychainKind 返回密钥存储类型（system / file / 空）。
func (s *System) keychainKind() string {
	if s.secrets == nil {
		return ""
	}
	return s.secrets.Kind()
}

// SearchSessions 在全部会话中做全文搜索。
func (s *System) SearchSessions(query string) []session.SearchHit {
	if s.agent == nil {
		return []session.SearchHit{}
	}
	return s.agent.SearchSessions(query)
}

// EditAndResend 截断当前会话到指定回合之前并重新提交编辑后的用户消息与图片附件。
// 先读取并校验附件文件再截断历史：附件缺失/超限时不破坏原会话内容。
func (s *System) EditAndResend(turnIndex int, input string, files []string) error {
	defer s.bumpStateVersion()

	if s.agent == nil || s.engine == nil {
		return fmt.Errorf("代理未初始化")
	}
	var atts []agent.Attachment
	if len(files) > 0 {
		var err error
		atts, err = loadAttachments(files)
		if err != nil {
			return fmt.Errorf("附件读取失败：%w", err)
		}
	}
	if strings.TrimSpace(input) == "" && len(atts) == 0 {
		return fmt.Errorf("消息不能为空")
	}
	// 截断会话与回合派发在同一把引擎回合锁和 Shutdown 门禁内原子完成：
	// 任何失败都不会出现「历史已截断落盘、新消息却没提交」的中间态。
	return s.engine.SubmitWithEdit(input, atts, func() error {
		return s.agent.TruncateForEdit(turnIndex)
	})
}

// BranchSession 从指定回合创建分支会话并切换过去。
func (s *System) BranchSession(turnIndex int) (string, error) {
	defer s.bumpStateVersion()

	if s.agent == nil {
		return "", fmt.Errorf("代理未初始化")
	}
	if s.engine != nil {
		release, ok := s.engine.TryLockIdle()
		if !ok {
			return "", fmt.Errorf("回合进行中，无法创建分支")
		}
		defer release()
	}
	id, err := s.agent.BranchSession(turnIndex)
	if err != nil {
		return "", err
	}
	if s.hooks != nil {
		s.hooks.SetSession(id)
	}
	return id, nil
}

// SubmitWithFiles 读取用户选择的图片附件并提交回合（图片转 data URL），仅支持图片。
func (s *System) SubmitWithFiles(input string, paths []string) bool {
	defer s.bumpStateVersion()

	atts, err := loadAttachments(paths)
	if err != nil {
		s.logger().Warn("attachments: load failed", "error", err)
		return false
	}
	if len(atts) == 0 {
		return s.engine.Submit(input)
	}
	return s.engine.SubmitWithAttachments(input, atts)
}

// UsageStats 返回 token 用量统计快照（按当前会话、今日、累计与今日按模型）。
