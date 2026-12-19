package config

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"desktop-agent/backend/hooks"
	logkit "desktop-agent/backend/logger"
)

// normalizeScriptHook 校验并规范化单条用户脚本 hook 配置。
func normalizeScriptHook(cfg hooks.ScriptHookConfig) (hooks.ScriptHookConfig, error) {
	rawEvent := cfg.Event
	cfg.Event = hooks.NormalizeScriptEvent(cfg.Event)
	if cfg.Event == "" {
		return cfg, fmt.Errorf("未知事件 %q（支持 UserPromptSubmit / PreToolUse / PostToolUse / Stop / SessionStart / SessionEnd / PreCompact / SubagentStop）", rawEvent)
	}
	cfg.Command = strings.TrimSpace(cfg.Command)
	if cfg.Command == "" {
		return cfg, fmt.Errorf("命令不能为空")
	}
	cfg.Matcher = strings.TrimSpace(cfg.Matcher)
	if cfg.Matcher != "" && cfg.Matcher != "*" {
		if _, err := regexp.Compile(cfg.Matcher); err != nil {
			return cfg, fmt.Errorf("matcher 正则非法: %w", err)
		}
	}
	rawFailure := cfg.OnFailure
	cfg.OnFailure = hooks.NormalizeScriptFailurePolicy(cfg.OnFailure)
	if cfg.OnFailure == "" {
		return cfg, fmt.Errorf("未知失败策略 %q（支持 block / allow）", rawFailure)
	}
	if cfg.TimeoutSeconds < 0 {
		return cfg, fmt.Errorf("超时秒数不能为负")
	}
	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = hooks.DefaultScriptTimeoutSeconds
	}
	if cfg.TimeoutSeconds > hooks.MaxScriptTimeoutSeconds {
		cfg.TimeoutSeconds = hooks.MaxScriptTimeoutSeconds
	}
	cfg.Args = append([]string(nil), cfg.Args...)
	if cfg.Shell {
		if err := hooks.ValidateShellHook(cfg.Command, cfg.Args); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

// normalizeScriptHooks 加载配置时的宽松规范化：非法条目跳过并告警，不影响启动。
func normalizeScriptHooks(list []hooks.ScriptHookConfig, loggers ...*slog.Logger) []hooks.ScriptHookConfig {
	log := logkit.Or(loggers...)
	out := make([]hooks.ScriptHookConfig, 0, len(list))
	for i, cfg := range list {
		norm, err := normalizeScriptHook(cfg)
		if err != nil {
			log.Warn("config: invalid hook ignored", "index", i, "error", err)
			continue
		}
		out = append(out, norm)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// copyScriptHooks 返回脚本 hook 配置的深拷贝（Args 为独立切片）。
func copyScriptHooks(in []hooks.ScriptHookConfig) []hooks.ScriptHookConfig {
	if len(in) == 0 {
		return nil
	}
	out := make([]hooks.ScriptHookConfig, len(in))
	for i, cfg := range in {
		out[i] = cfg
		out[i].Args = append([]string(nil), cfg.Args...)
	}
	return out
}

// ScriptHooksInfo 返回用户脚本 hook 配置的线程安全副本。
func (c *Config) ScriptHooksInfo() []hooks.ScriptHookConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return copyScriptHooks(c.scriptHooks)
}

// SetScriptHooks 校验、整体替换用户脚本 hook 列表并落盘。
// 事件名/命令非法的条目直接返回错误（不改动当前配置）；超时 0 取默认、过大收敛到上限。
// HookSystem 持有 ScriptHooksInfo 提供者，保存后下一次事件触发即生效。
func (c *Config) SetScriptHooks(list []hooks.ScriptHookConfig) error {
	norm := make([]hooks.ScriptHookConfig, 0, len(list))
	for i, cfg := range list {
		item, err := normalizeScriptHook(cfg)
		if err != nil {
			return fmt.Errorf("hooks[%d]: %w", i, err)
		}
		norm = append(norm, item)
	}
	if len(norm) == 0 {
		norm = nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.scriptHooks = norm
	return c.save()
}
