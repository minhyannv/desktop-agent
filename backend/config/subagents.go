package config

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// SubagentDef 是用户在前端配置的自定义具名子代理定义。
// 与插件提供的 agents/*.md 分离持久化；同名时用户定义优先于插件短名。
type SubagentDef struct {
	Name          string   `json:"name"`
	Description   string   `json:"description,omitempty"`
	Model         string   `json:"model,omitempty"` // 可选模型覆盖；空 = 沿用当前主模型
	Tools         []string `json:"tools,omitempty"` // 工具白名单；空 = 全部默认子代理工具，支持 * 后缀通配
	Prompt        string   `json:"prompt,omitempty"`
	MaxTurns      int      `json:"maxTurns,omitempty"`      // 轮次上限；0 = 使用默认值 DefaultSubagentMaxTurns
	MCPServers    []string `json:"mcpServers,omitempty"`    // 允许访问的 MCP 服务器名（含插件命名空间键）
	Skills        []string `json:"skills,omitempty"`        // 允许访问的插件技能限定名（用户技能始终可见）
	AllMCPServers bool     `json:"allMcpServers,omitempty"` // 允许全部 MCP 服务器
	AllSkills     bool     `json:"allSkills,omitempty"`     // 允许全部插件技能
}

// 子代理轮次上限：未单独配置时使用默认值，具名子代理可覆盖，但限制在 1-100 轮。
const (
	DefaultSubagentMaxTurns = 30
	MaxSubagentMaxTurns     = 100
)

var subagentNameRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)

// ValidSubagentName 报告子代理名称是否符合命名规则（小写字母/数字/连字符，1-64 位）。
func ValidSubagentName(name string) bool {
	return subagentNameRe.MatchString(name)
}

const (
	maxSubagentPromptBytes = 64 << 10
	maxSubagentDescRunes   = 500
)

func cloneSubagentDef(d SubagentDef) SubagentDef {
	d.Tools = append([]string(nil), d.Tools...)
	d.MCPServers = append([]string(nil), d.MCPServers...)
	d.Skills = append([]string(nil), d.Skills...)
	return d
}

func normalizeSubagentList(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, raw := range items {
		item := strings.TrimSpace(raw)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeSubagentDef(def SubagentDef) (SubagentDef, error) {
	name := strings.TrimSpace(def.Name)
	if name == "" {
		return SubagentDef{}, fmt.Errorf("子代理名称不能为空")
	}
	if !ValidSubagentName(name) {
		return SubagentDef{}, fmt.Errorf("子代理名称 %q 非法：仅允许小写字母、数字与连字符，长度 1-64", name)
	}
	def.Name = name
	def.Description = strings.TrimSpace(def.Description)
	if len([]rune(def.Description)) > maxSubagentDescRunes {
		def.Description = string([]rune(def.Description)[:maxSubagentDescRunes])
	}
	def.Model = strings.TrimSpace(def.Model)
	def.Prompt = strings.TrimSpace(def.Prompt)
	if len(def.Prompt) > maxSubagentPromptBytes {
		return SubagentDef{}, fmt.Errorf("子代理 %q 的提示正文超过 64KB 上限", name)
	}
	if def.MaxTurns < 0 || def.MaxTurns > MaxSubagentMaxTurns {
		return SubagentDef{}, fmt.Errorf("子代理 %q 的轮次上限 %d 非法：需在 1-%d 之间（0 表示使用默认 %d 轮）",
			name, def.MaxTurns, MaxSubagentMaxTurns, DefaultSubagentMaxTurns)
	}
	def.Tools = normalizeSubagentList(def.Tools)
	for _, tool := range def.Tools {
		if strings.ContainsAny(tool, " \t\r\n") || strings.Count(tool, "*") > 1 ||
			(strings.Contains(tool, "*") && !strings.HasSuffix(tool, "*")) {
			return SubagentDef{}, fmt.Errorf("子代理 %q 的工具白名单项 %q 非法", name, tool)
		}
	}
	list, wildcard := dropWildcard(normalizeSubagentList(def.MCPServers))
	def.MCPServers = list
	if wildcard {
		def.AllMCPServers = true
	}
	list, wildcard = dropWildcard(normalizeSubagentList(def.Skills))
	def.Skills = list
	if wildcard {
		def.AllSkills = true
	}
	return def, nil
}

// dropWildcard 移除列表中的 "*" 并报告是否出现通配符；调用方据此置 All 标记。
func dropWildcard(list []string) ([]string, bool) {
	has := false
	for _, item := range list {
		if item == "*" {
			has = true
			break
		}
	}
	if !has {
		return list, false
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if item != "*" {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return nil, true
	}
	return out, true
}

// Subagent 返回指定名字的用户自定义子代理定义副本。
func (c *Config) Subagent(name string) (SubagentDef, bool) {
	name = strings.TrimSpace(name)
	c.mu.RLock()
	defer c.mu.RUnlock()
	def, ok := c.subagents[name]
	if !ok {
		return SubagentDef{}, false
	}
	return cloneSubagentDef(def), true
}

// Subagents 返回全部用户自定义子代理定义副本（按名称排序）。
func (c *Config) Subagents() []SubagentDef {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]SubagentDef, 0, len(c.subagents))
	for _, def := range c.subagents {
		out = append(out, cloneSubagentDef(def))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// SaveSubagent 新增或按名称覆盖一条用户自定义子代理定义并落盘。
func (c *Config) SaveSubagent(def SubagentDef) error {
	norm, err := normalizeSubagentDef(def)
	if err != nil {
		return err
	}
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if c.subagents == nil {
		c.subagents = make(map[string]SubagentDef)
	}
	c.subagents[norm.Name] = cloneSubagentDef(norm)
	return c.saveOrRestore(snap)
}

// DeleteSubagent 删除指定用户自定义子代理定义并落盘；不存在返回错误。
func (c *Config) DeleteSubagent(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("子代理名称不能为空")
	}
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if _, ok := c.subagents[name]; !ok {
		return fmt.Errorf("子代理不存在：%s", name)
	}
	delete(c.subagents, name)
	return c.saveOrRestore(snap)
}
