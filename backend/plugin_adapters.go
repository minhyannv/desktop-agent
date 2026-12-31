package backend

import (
	"sort"
	"strings"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/config"
)

// 本文件是配置领域到 Agent 子代理接口的适配。
// 插件只支持技能，不再向子代理、MCP、hooks 或斜杠命令注入内容。

// userSubagentCatalog 把用户自定义子代理与默认子代理适配成 Agent 的具名子代理来源。
type userSubagentCatalog struct {
	cfg *config.Config
}

func cloneOptionalSkills(skills []string) []string {
	if skills == nil {
		return nil
	}
	return append([]string{}, skills...)
}

// ResolveSubagent 查找具名子代理：默认子代理名称保留，其次匹配用户自定义子代理。
func (c *userSubagentCatalog) ResolveSubagent(name string) (agent.SubagentDef, bool) {
	if c == nil {
		return agent.SubagentDef{}, false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return agent.SubagentDef{}, false
	}
	if name == config.DefaultSubagentName {
		return agent.SubagentDef{
			Type:        config.DefaultSubagentName,
			Description: config.DefaultSubagentDescription,
			Tools:       nil,
		}, true
	}
	if c.cfg == nil {
		return agent.SubagentDef{}, false
	}
	d, ok := c.cfg.Subagent(name)
	if !ok {
		return agent.SubagentDef{}, false
	}
	return agent.SubagentDef{
		Type:        d.Name,
		Description: d.Description,
		Tools:       append([]string(nil), d.Tools...),
		Model:       d.Model,
		Prompt:      d.Prompt,
		MaxTurns:    d.MaxTurns,
		Skills:      cloneOptionalSkills(d.Skills),
	}, true
}

// ListSubagents 返回全部可选具名子代理（用户自定义），按名称排序。
func (c *userSubagentCatalog) ListSubagents() []agent.SubagentDef {
	if c == nil || c.cfg == nil {
		return nil
	}
	var out []agent.SubagentDef
	for _, d := range c.cfg.Subagents() {
		out = append(out, agent.SubagentDef{
			Type:        d.Name,
			Description: d.Description,
			Tools:       append([]string(nil), d.Tools...),
			Model:       d.Model,
			Prompt:      d.Prompt,
			MaxTurns:    d.MaxTurns,
			Skills:      cloneOptionalSkills(d.Skills),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Type < out[j].Type })
	return out
}

// SubagentAccess 返回指定子代理可访问的 MCP 服务器集合。
func (c *userSubagentCatalog) SubagentAccess(def *agent.SubagentDef) agent.SubagentAccess {
	acc := agent.SubagentAccess{MCPServers: map[string]bool{}}
	if c == nil || c.cfg == nil || def == nil {
		return acc
	}
	var d config.SubagentDef
	var ok bool
	if def.Type == config.DefaultSubagentName {
		d, ok = c.cfg.DefaultSubagent(), true
	} else {
		d, ok = c.cfg.Subagent(def.Type)
	}
	if !ok {
		return acc
	}
	for _, name := range d.MCPServers {
		if name = strings.TrimSpace(name); name != "" {
			acc.MCPServers[name] = true
		}
	}
	return acc
}
