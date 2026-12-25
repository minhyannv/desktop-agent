package backend

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/plugin"
	"desktop-agent/backend/skill"
)

// 本文件是插件领域到现有子系统的跨领域适配（组装根职责）：
//   - 已启用插件的技能 → SkillCatalog 外部技能（命名空间别名）
//   - 已启用插件的 MCP 服务器 → MCPManager 的 ServerCatalog（命名空间服务器）
//   - 已启用插件的 hooks → HookSystem 的脚本 hook provider 合并
// 插件包本身不感知这些运行时类型。

// pluginHooksProvider 返回合并「用户脚本 hooks + 已启用插件 hooks」的实时提供者。
// 内置安全 hook 仍固定先于脚本 hook 执行，插件不能绕过。
func pluginHooksProvider(m *plugin.Manager) func() []hooks.ScriptHookConfig {
	return func() []hooks.ScriptHookConfig {
		if m == nil {
			return nil
		}
		var out []hooks.ScriptHookConfig
		for _, b := range m.EnabledBundles() {
			for _, h := range b.Hooks {
				out = append(out, hooks.ScriptHookConfig{
					Event:          h.Event,
					Command:        h.Command,
					Args:           append([]string(nil), h.Args...),
					Matcher:        h.Matcher,
					Shell:          h.Shell,
					OnFailure:      h.OnFailure,
					TimeoutSeconds: h.TimeoutSeconds,
				})
			}
		}
		return out
	}
}

// pluginMCPCatalog 把用户配置的 MCP 服务器与已启用插件声明的服务器合并成一个只读视图。
// 插件服务器键为 {插件名}__{服务器名}，工具前缀随之为 mcp__{插件名}__{服务器名}__{工具}。
type pluginMCPCatalog struct {
	cfg     *config.Config
	plugins *plugin.Manager
}

// MCPServerConfigs 返回合并后的服务器配置（每次调用重新构建，启用状态热更新）。
func (c *pluginMCPCatalog) MCPServerConfigs() map[string]*config.MCPServerConfig {
	out := c.cfg.MCPServerConfigs()
	if c.plugins == nil {
		return out
	}
	for _, b := range c.plugins.EnabledBundles() {
		for _, srv := range b.MCPServers {
			id := b.QualifiedServer(srv.Name)
			if _, exists := out[id]; exists {
				continue // 与用户自配服务器键撞名时不覆盖用户配置（用户条目优先，插件条目跳过）
			}
			headers := make(map[string]string, len(srv.Headers))
			for k, v := range srv.Headers {
				headers[k] = v
			}
			out[id] = &config.MCPServerConfig{
				Transport: srv.Transport,
				URL:       srv.URL,
				Headers:   headers,
				Command:   srv.Command,
				Args:      append([]string(nil), srv.Args...),
				Env:       append([]string(nil), srv.Env...),
				Enabled:   true,
			}
		}
	}
	return out
}

// MCPServerEnabled 报告服务器是否存在且启用（用户禁用的插件服务器不会出现在合并视图）。
func (c *pluginMCPCatalog) MCPServerEnabled(name string) bool {
	sc, ok := c.MCPServerConfigs()[name]
	return ok && sc.Enabled
}

// MCPServerDisabledTools 返回服务器内被禁用的工具名；插件服务器 v1 仅支持插件级开关。
func (c *pluginMCPCatalog) MCPServerDisabledTools(name string) map[string]bool {
	if c.cfg != nil {
		if _, ok := c.cfg.MCPServerConfigs()[name]; ok {
			return c.cfg.MCPServerDisabledTools(name)
		}
	}
	return map[string]bool{}
}

// MCPServerOrigin 返回服务器是否来自插件（状态快照展示用）。
func (c *pluginMCPCatalog) MCPServerOrigin(name string) string {
	if c.plugins == nil {
		return ""
	}
	if c.cfg != nil {
		if _, ok := c.cfg.MCPServerConfigs()[name]; ok {
			return "" // 用户自配同名键不被标成插件来源
		}
	}
	for _, b := range c.plugins.EnabledBundles() {
		for _, srv := range b.MCPServers {
			if b.QualifiedServer(srv.Name) == name {
				return b.Name
			}
		}
	}
	return ""
}

// pluginSubagentCatalog 把用户自定义子代理、已启用插件的 agents/*.md 与
// subagentAccess 声明适配成 Agent 的具名子代理 / 访问策略来源。
// 解析优先级：用户自定义同名子代理 > 插件限定名 plugin:agent；插件短名仅在
// 没有同名用户自定义子代理且跨插件唯一时接受。
type pluginSubagentCatalog struct {
	m   *plugin.Manager
	cfg *config.Config
}

// ResolveSubagent 查找具名子代理：先匹配用户自定义名称，再匹配插件限定名或唯一短名。
func (c *pluginSubagentCatalog) ResolveSubagent(name string) (agent.SubagentDef, bool) {
	if c == nil {
		return agent.SubagentDef{}, false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return agent.SubagentDef{}, false
	}
	if c.cfg != nil {
		if d, ok := c.cfg.Subagent(name); ok {
			return agent.SubagentDef{
				Type:        d.Name,
				Description: d.Description,
				Tools:       append([]string(nil), d.Tools...),
				Model:       d.Model,
				Prompt:      d.Prompt,
				MaxTurns:    d.MaxTurns,
			}, true
		}
	}
	if c.m == nil {
		return agent.SubagentDef{}, false
	}
	var bare *agent.SubagentDef
	bareCount := 0
	for _, b := range c.m.EnabledBundles() {
		for _, a := range b.Agents {
			def := agent.SubagentDef{
				Type:        b.Name + ":" + a.Name,
				Description: a.Description,
				Tools:       append([]string(nil), a.Tools...),
				Model:       a.Model,
				Prompt:      a.Prompt,
				MaxTurns:    a.MaxTurns,
			}
			if name == def.Type {
				return def, true
			}
			if name == a.Name {
				bareCount++
				if bareCount == 1 {
					d := def
					bare = &d
				}
			}
		}
	}
	if bareCount == 1 && bare != nil {
		return *bare, true
	}
	return agent.SubagentDef{}, false
}

// ListSubagents 返回全部可选具名子代理（用户自定义 + 已启用插件），按限定名排序，
// 供主 Agent 系统提示向模型展示可用名称与描述。
func (c *pluginSubagentCatalog) ListSubagents() []agent.SubagentDef {
	if c == nil {
		return nil
	}
	var out []agent.SubagentDef
	if c.cfg != nil {
		for _, d := range c.cfg.Subagents() {
			out = append(out, agent.SubagentDef{
				Type:        d.Name,
				Description: d.Description,
				Tools:       append([]string(nil), d.Tools...),
				Model:       d.Model,
				Prompt:      d.Prompt,
				MaxTurns:    d.MaxTurns,
			})
		}
	}
	if c.m != nil {
		for _, b := range c.m.EnabledBundles() {
			for _, a := range b.Agents {
				out = append(out, agent.SubagentDef{
					Type:        b.Name + ":" + a.Name,
					Description: a.Description,
					Tools:       append([]string(nil), a.Tools...),
					Model:       a.Model,
					Prompt:      a.Prompt,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Type < out[j].Type })
	return out
}

// SubagentAccess 返回指定具名子代理可访问的能力：
//   - 用户自定义子代理（Type 为普通名称，无冒号）读取其自身配置的 MCP/技能权限；
//   - 插件子代理仅开放所属插件 manifest.subagentAccess 声明的自身组件，不跨插件；
//   - 默认子代理（def == nil）不获得任何插件能力。
func (c *pluginSubagentCatalog) SubagentAccess(def *agent.SubagentDef) agent.SubagentAccess {
	acc := agent.SubagentAccess{
		MCPServers: map[string]bool{},
		Skills:     map[string]bool{},
	}
	if c == nil || def == nil {
		return acc
	}
	if !strings.Contains(def.Type, ":") {
		if c.cfg == nil {
			return acc
		}
		d, ok := c.cfg.Subagent(def.Type)
		if !ok {
			return acc
		}
		if d.AllMCPServers {
			acc.AllMCPServers = true
		} else {
			for _, name := range d.MCPServers {
				if name = strings.TrimSpace(name); name != "" {
					acc.MCPServers[name] = true
				}
			}
		}
		if d.AllSkills {
			acc.AllSkills = true
		} else {
			for _, name := range d.Skills {
				if name = strings.TrimSpace(name); name != "" {
					acc.Skills[name] = true
				}
			}
		}
		return acc
	}
	if c.m == nil {
		return acc
	}
	pluginName, _, ok := strings.Cut(def.Type, ":")
	if !ok || pluginName == "" {
		return acc
	}
	var bundle *plugin.Bundle
	for _, b := range c.m.EnabledBundles() {
		if b.Name == pluginName {
			bundle = b
			break
		}
	}
	if bundle == nil {
		return acc
	}
	ownServers := make(map[string]bool, len(bundle.MCPServers))
	for _, srv := range bundle.MCPServers {
		ownServers[srv.Name] = true
	}
	ownSkills := make(map[string]bool, len(bundle.Skills))
	for _, ref := range bundle.Skills {
		ownSkills[ref.Name] = true
	}
	sa := bundle.SubagentAccess
	if sa.AllMCPServers {
		for name := range ownServers {
			acc.MCPServers[bundle.QualifiedServer(name)] = true
		}
	} else {
		for _, raw := range sa.MCPServers {
			raw = strings.TrimSpace(raw)
			if raw == "" || strings.Contains(raw, "__") || strings.Contains(raw, ":") || !ownServers[raw] {
				continue
			}
			acc.MCPServers[bundle.QualifiedServer(raw)] = true
		}
	}
	if sa.AllSkills {
		for name := range ownSkills {
			acc.Skills[bundle.QualifiedSkill(name)] = true
		}
	} else {
		for _, raw := range sa.Skills {
			raw = strings.TrimSpace(raw)
			if raw == "" || strings.Contains(raw, "__") || strings.Contains(raw, ":") || !ownSkills[raw] {
				continue
			}
			acc.Skills[bundle.QualifiedSkill(raw)] = true
		}
	}
	return acc
}

// syncPluginSkills 按当前已启用插件重建 SkillCatalog 的外部技能集合。
// 插件技能以 插件名:技能名 为目录层别名；解析 SKILL.md 失败时保留原集合并返回错误。
func syncPluginSkills(catalog *skill.SkillCatalog, m *plugin.Manager) error {
	if catalog == nil {
		return nil
	}
	groups := map[string][]skill.ExternalSkill{}
	if m != nil {
		for _, b := range m.EnabledBundles() {
			for _, ref := range b.Skills {
				data, err := plugin.ReadPluginDoc(filepath.Join(ref.Dir, "SKILL.md"), "SKILL.md")
				if err != nil {
					return fmt.Errorf("读取插件技能 %q 失败: %w", ref.Name, err)
				}
				fm, body, err := skill.ParseSKILLMD(data)
				if err != nil {
					return fmt.Errorf("解析插件技能 %q 失败: %w", ref.Name, err)
				}
				groups["plugin:"+b.Name] = append(groups["plugin:"+b.Name], skill.ExternalSkill{
					Name: b.QualifiedSkill(ref.Name),
					Dir:  ref.Dir,
					Skill: skill.Skill{
						Frontmatter:  *fm,
						Content:      string(data),
						Instructions: body,
					},
				})
			}
		}
	}
	return catalog.SetExternalSkills(groups)
}
