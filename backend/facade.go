package backend

import (
	"runtime"
	"strings"

	"desktop-agent/backend/config"
	"desktop-agent/backend/errcode"
)

func (s *System) Config() ConfigInfo {
	info := s.cfg.LLMInfo()
	degraded, degradeReason := s.cfg.LoadDegraded()
	uiPrefs := s.cfg.UIPreferencesInfo()
	return ConfigInfo{
		Models:               info.Models,
		ActiveModel:          info.Model,
		Version:              Version,
		GoVersion:            runtime.Version(),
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
		KeychainKind:         s.keychainKind(),
		SubagentModel:        s.cfg.DefaultSubagentModel(),
	}
}

// 运行时配置修改全部持久化到 config.json，下一回合生效。

// logConfigUpdated 在配置写入成功后再记录变更日志：校验或落盘失败时
// 不留下「config updated」的误导记录。fields 为附加的结构化字段。
func (s *System) logConfigUpdated(op string, fields ...any) {
	s.logger().Info("config updated", append([]any{"op", op}, fields...)...)
}

// SaveModelsAndSubagentModel 原子保存模型列表、当前模型与默认子代理模型（单次 config.json 落盘），
// 任一步校验或写盘失败时全部保持原值。
func (s *System) SaveModelsAndSubagentModel(models []ModelEntry, active, subagent string) error {
	defer s.bumpStateVersion()
	if err := s.cfg.SetModelsAndSubagentModel(models, active, subagent); err != nil {
		return err
	}
	s.applyConfigToRuntimes()
	s.logConfigUpdated("saveModels", "count", len(models), "active", active, "subagent", subagent)
	return nil
}

// keychainKind 返回密钥存储类型（system / file / 空）。
func (s *System) keychainKind() string {
	if s.secrets == nil {
		return ""
	}
	return s.secrets.Kind()
}

// SubmitWithFiles 读取用户选择的图片附件并提交回合（图片转 data URL），仅支持图片。
// 返回 nil 表示回合已受理；否则返回可直接展示给用户的原因：
// 附件校验失败（格式/大小/读取）、或引擎未受理（ErrTurnBusy）。
// 附件读取与 base64 编码是阻塞 IO（最多 20MB），调用方应放在后台线程执行。
func (s *System) SubmitWithFiles(sessionID, input string, paths []string) error {
	defer s.bumpStateVersion()

	hasPath := false
	for _, p := range paths {
		if strings.TrimSpace(p) != "" {
			hasPath = true
			break
		}
	}
	if hasPath {
		if s.cfg == nil {
			return errcode.New(errcode.ErrModelDoesNotSupportImages)
		}
		model, ok := s.cfg.SessionModelConfig(sessionID)
		if !ok || !model.Vision {
			return errcode.New(errcode.ErrModelDoesNotSupportImages)
		}
	}
	atts, err := loadAttachments(paths)
	if err != nil {
		s.logger().Warn("attachments: load failed", "error", err)
		return err
	}
	rt, err := s.runtimeFor(sessionID)
	if err != nil {
		return err
	}
	var accepted bool
	if len(atts) == 0 {
		accepted = rt.engine.SubmitTurn(s.expandSlashInput(input), input, nil)
	} else {
		accepted = rt.engine.SubmitTurn(s.expandSlashInput(input), input, atts)
	}
	if !accepted {
		return ErrTurnBusy
	}
	return nil
}
