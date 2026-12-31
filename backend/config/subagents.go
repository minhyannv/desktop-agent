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
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Model       string   `json:"model,omitempty"` // 模型覆盖；空 = 跟随设置中的默认模型（不继承默认子代理模型）
	Tools       []string `json:"tools"`           // 工具白名单；空 = 不允许任何工具，支持 * 后缀通配
	Prompt      string   `json:"prompt,omitempty"`
	MaxTurns    int      `json:"maxTurns,omitempty"`   // 轮次上限；0 = 使用默认值 DefaultSubagentMaxTurns
	MCPServers  []string `json:"mcpServers,omitempty"` // 允许访问的 MCP 服务器名（含插件命名空间键）；空 = 不允许任何 MCP
}

// 子代理轮次上限：未单独配置时使用默认值，具名子代理可覆盖，但限制在 1-100 轮。
// DefaultSubagentName 是内置默认子代理的固定名称：omit subagent_type 或传该名称
// 都会使用默认子代理；该名称保留给内置子代理，自定义子代理不得占用。
const (
	DefaultSubagentName        = "default"
	DefaultSubagentDescription = "通用子任务子代理；spawn_subagent 未指定 subagent_type（或传 default）时使用。"
	// DefaultSubagentPrompt 是默认子代理的内置通用系统提示（可编辑的基础提示；
	// 运行时还会补充当前工作目录、人格设定与可用工具/技能说明）。
	DefaultSubagentPrompt   = "You are a capable AI assistant. Complete the task you were given, then return a concise summary. Do not delegate further."
	DefaultSubagentMaxTurns = 30
	MaxSubagentMaxTurns     = 100
)

// defaultSubagentTools 是子代理的内置默认工具集：与后端注册到子代理工具表的全部内置工具对齐。
// MCP 工具不在此列表中，由各子代理的 MCP 服务器权限单独控制。
var defaultSubagentTools = []string{
	"bash", "read_file", "write_file", "edit_file", "glob", "grep",
	"get_current_time", "send_email",
	"list_skills", "load_skill", "load_skill_resource",
	"save_artifact", "load_artifact", "list_artifacts", "list_artifact_versions", "delete_artifact",
}

// DefaultSubagentTools 返回内置默认子代理工具集副本（用于未配置工具的子代理与新建表单默认值）。
func DefaultSubagentTools() []string {
	return append([]string(nil), defaultSubagentTools...)
}

// DefaultSubagentConfig 是内置默认子代理的可编辑配置（模型单独存放在 SubagentModel 路由字段）。
// 零值表示全部沿用内置默认：空描述回退默认描述、空提示使用内置提示、0 轮次上限=DefaultSubagentMaxTurns、
// 未配置工具时默认选中全部默认子代理工具；显式保存零工具时 tools 为 null/空且保留空列表。
type DefaultSubagentConfig struct {
	Description string   `json:"description,omitempty"`
	Prompt      string   `json:"prompt,omitempty"`
	Tools       []string `json:"tools"`
	MaxTurns    int      `json:"maxTurns,omitempty"`
	MCPServers  []string `json:"mcpServers,omitempty"`
}

func cloneDefaultSubagentConfig(d DefaultSubagentConfig) DefaultSubagentConfig {
	d.Tools = append([]string(nil), d.Tools...)
	d.MCPServers = append([]string(nil), d.MCPServers...)
	return d
}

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
	if name == DefaultSubagentName {
		return SubagentDef{}, fmt.Errorf("子代理名称 %q 为内置默认子代理保留，请换一个名称", name)
	}
	def.Name = name
	return normalizeSubagentBody(def)
}

// normalizeSubagentBody 校验并规整子代理定义中与名称无关的字段（自定义与默认子代理共用）。
func normalizeSubagentBody(def SubagentDef) (SubagentDef, error) {
	name := strings.TrimSpace(def.Name)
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
	def.MCPServers = normalizeSubagentList(def.MCPServers)
	for _, srv := range def.MCPServers {
		if srv == "*" {
			return SubagentDef{}, fmt.Errorf("子代理 %q 的 MCP 服务器不支持通配符 *，请显式选择具体服务器", name)
		}
	}
	return def, nil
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

// DefaultSubagent 返回内置默认子代理当前配置快照。
func (c *Config) DefaultSubagent() SubagentDef {
	c.mu.RLock()
	defer c.mu.RUnlock()
	desc := c.defaultSubagent.Description
	if desc == "" {
		desc = DefaultSubagentDescription
	}
	prompt := strings.TrimSpace(c.defaultSubagent.Prompt)
	if prompt == "" {
		prompt = DefaultSubagentPrompt
	}
	tools := append([]string(nil), c.defaultSubagent.Tools...)
	if c.defaultSubagent.Description == "" && c.defaultSubagent.Prompt == "" && len(c.defaultSubagent.Tools) == 0 &&
		c.defaultSubagent.MaxTurns == 0 && len(c.defaultSubagent.MCPServers) == 0 {
		// 零值配置表示未自定义默认子代理：默认选中全部默认子代理工具。
		tools = DefaultSubagentTools()
	}
	return SubagentDef{
		Name:        DefaultSubagentName,
		Description: desc,
		Model:       c.subagentModel,
		Tools:       tools,
		Prompt:      prompt,
		MaxTurns:    c.defaultSubagent.MaxTurns,
		MCPServers:  append([]string(nil), c.defaultSubagent.MCPServers...),
	}
}

// SaveDefaultSubagent 保存内置默认子代理配置（描述、模型、轮次上限、工具白名单、系统提示）。
// 名称固定为 default，不可修改或删除；模型为空表示跟随设置中的默认模型。
func (c *Config) SaveDefaultSubagent(def SubagentDef) error {
	name := strings.TrimSpace(def.Name)
	if name != "" && name != DefaultSubagentName {
		return fmt.Errorf("默认子代理名称固定为 %q，不可修改", DefaultSubagentName)
	}
	def.Name = DefaultSubagentName
	norm, err := normalizeSubagentBody(def)
	if err != nil {
		return err
	}
	c.mu.Lock()
	snap := c.snapshotLocked()
	defer c.mu.Unlock()
	if norm.Model != "" {
		usable := false
		for _, m := range c.models {
			if m.Name == norm.Model && !m.Disabled {
				usable = true
				break
			}
		}
		if !usable {
			return fmt.Errorf("默认子代理模型 %q 不存在或已停用", norm.Model)
		}
	}
	c.subagentModel = norm.Model
	c.defaultSubagent = DefaultSubagentConfig{
		Description: norm.Description,
		Prompt:      norm.Prompt,
		Tools:       append([]string(nil), norm.Tools...),
		MaxTurns:    norm.MaxTurns,
		MCPServers:  append([]string(nil), norm.MCPServers...),
	}
	return c.saveOrRestore(snap)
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

// normalizeLoadedDefaultSubagent 规整磁盘加载/备份导入的默认子代理配置；
// 非法字段丢弃（回退内置默认值），不阻塞整份配置加载。
func normalizeLoadedDefaultSubagent(in *DefaultSubagentConfig) DefaultSubagentConfig {
	if in == nil {
		return DefaultSubagentConfig{}
	}
	def := SubagentDef{
		Name:        DefaultSubagentName,
		Description: in.Description,
		Prompt:      in.Prompt,
		Tools:       in.Tools,
		MaxTurns:    in.MaxTurns,
		MCPServers:  in.MCPServers,
	}
	norm, err := normalizeSubagentBody(def)
	if err != nil {
		return DefaultSubagentConfig{}
	}
	return DefaultSubagentConfig{
		Description: norm.Description,
		Prompt:      norm.Prompt,
		Tools:       norm.Tools,
		MaxTurns:    norm.MaxTurns,
		MCPServers:  norm.MCPServers,
	}
}
