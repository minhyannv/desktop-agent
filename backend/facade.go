package backend

import (
	"runtime"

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

// SubmitWithFiles 读取用户选择的图片附件并提交回合（图片转 data URL），仅支持图片。
// 返回 nil 表示回合已受理；否则返回可直接展示给用户的原因：
// 附件校验失败（格式/大小/读取）、或引擎未受理（ErrTurnBusy）。
// 附件读取与 base64 编码是阻塞 IO（最多 20MB），调用方应放在后台线程执行。
func (s *System) SubmitWithFiles(input string, paths []string) error {
	defer s.bumpStateVersion()

	atts, err := loadAttachments(paths)
	if err != nil {
		s.logger().Warn("attachments: load failed", "error", err)
		return err
	}
	var accepted bool
	if len(atts) == 0 {
		accepted = s.engine.SubmitTurn(s.expandSlashInput(input), input, nil)
	} else {
		accepted = s.engine.SubmitTurn(s.expandSlashInput(input), input, atts)
	}
	if !accepted {
		return ErrTurnBusy
	}
	return nil
}

// UsageStats 返回 token 用量统计快照（按当前会话、今日、累计与今日按模型）。
