package backend

import (
	"fmt"
	"runtime"
	"strings"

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
	if err := s.cfg.SetActiveModel(name); err != nil {
		return err
	}
	// 配置变更下一回合生效：进行中的回合在开头已绑定模型与客户端，不受影响。
	s.agent.ApplyConfig()
	s.logConfigUpdated("setActiveModel", "model", name)
	return nil
}

// SaveModels 整体替换模型列表并指定当前模型；返回校验或写盘错误。
// API Key 优先写入系统钥匙串（或私有回退文件），config.json 只保存引用标记。
func (s *System) SaveModels(models []ModelEntry, active string) error {
	old := s.cfg.LLMInfo().Models
	// 深拷贝切片：写入钥匙串时会改写副本条目的密钥与 Keychain 标记，
	// 不得反向污染调用方持有的切片与条目。
	models = append([]ModelEntry(nil), models...)
	// 先校验再写钥匙串：非法模型列表若先写密钥，会在配置未变更的情况下
	// 覆盖/残留钥匙串条目，导致下次启动读取到与配置不一致的密钥。
	if err := config.ValidateModels(models, active); err != nil {
		return err
	}
	if degraded, reason := s.cfg.LoadDegraded(); degraded {
		return fmt.Errorf("配置加载失败（%s），已阻止写盘以免覆盖原文件；请修复后重启应用", reason)
	}
	var stored []struct{ account, previous string }
	rollbackSecrets := func() {
		for i := len(stored) - 1; i >= 0; i-- {
			if stored[i].previous == "" {
				_ = s.secrets.Delete(stored[i].account)
			} else {
				_ = s.secrets.Set(stored[i].account, stored[i].previous)
			}
		}
	}
	if s.secrets != nil && s.secrets.Available() {
		for i := range models {
			key := strings.TrimSpace(models[i].APIKey)
			if key != "" {
				account := "model:" + strings.TrimSpace(models[i].Name)
				previous, _ := s.secrets.Get(account)
				if err := s.secrets.Set(account, key); err != nil {
					rollbackSecrets()
					return fmt.Errorf("保存模型密钥失败：%w", err)
				}
				stored = append(stored, struct{ account, previous string }{account, previous})
				models[i].Keychain = true
				models[i].APIKey = ""
			}
		}
	}
	if err := s.cfg.SetModels(models, active); err != nil {
		// SetModels 在写盘失败时内存已切换为新配置：回填钥匙串密钥，保证
		// 「本进程内已生效」的模型仍可用（密钥保留在存储中）。
		if s.secrets != nil {
			s.cfg.HydrateModelKeys(func(account string) (string, error) { return s.secrets.Get(account) })
		}
		return err
	}
	if s.secrets != nil {
		// 删除已移除模型的钥匙串条目。
		keep := make(map[string]bool, len(models))
		for _, m := range models {
			keep[strings.TrimSpace(m.Name)] = true
		}
		for _, m := range old {
			if m.Keychain && !keep[m.Name] {
				_ = s.secrets.Delete("model:" + m.Name)
			}
		}
		s.cfg.HydrateModelKeys(func(account string) (string, error) { return s.secrets.Get(account) })
	}
	s.agent.ApplyConfig()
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

// EditAndResend 截断当前会话到指定回合之前并重新提交编辑后的用户消息。
func (s *System) EditAndResend(turnIndex int, input string) error {
	if strings.TrimSpace(input) == "" {
		return fmt.Errorf("消息不能为空")
	}
	unlock, ok := s.engine.TryLockIdle()
	if !ok {
		return fmt.Errorf("回合进行中，无法编辑历史消息")
	}
	err := s.agent.TruncateForEdit(turnIndex)
	unlock()
	if err != nil {
		return err
	}
	if !s.engine.Submit(input) {
		return fmt.Errorf("提交失败：应用正在关闭或上一回合尚未结束")
	}
	return nil
}

// BranchSession 从指定回合创建分支会话并切换过去。
func (s *System) BranchSession(turnIndex int) (string, error) {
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

// SubmitWithFiles 读取用户选择的附件并提交回合（图片转 data URL，文本内嵌，
// 音频/Word 按协议能力处理；附件总大小与文本内容受当前模型上下文预算约束）。
func (s *System) SubmitWithFiles(input string, paths []string) bool {
	atts, err := loadAttachmentsWithContext(paths, s.attachmentContextWindow())
	if err != nil {
		s.logger().Warn("attachments: load failed", "error", err)
		return false
	}
	if len(atts) == 0 {
		return s.engine.Submit(input)
	}
	return s.engine.SubmitWithAttachments(input, atts)
}

// attachmentContextWindow 返回当前会话生效模型声明的上下文窗口；
// 未配置时返回 0，交由附件预算使用保守默认值。
func (s *System) attachmentContextWindow() int {
	if s == nil || s.cfg == nil || s.agent == nil {
		return 0
	}
	info := s.cfg.LLMInfo()
	target := s.cfg.SessionModel(s.agent.SessionID())
	for _, m := range info.Models {
		if m.Name == target {
			return m.ContextWindow
		}
	}
	return info.Active.ContextWindow
}

// UsageStats 返回 token 用量统计快照（按当前会话、今日、累计与今日按模型）。
