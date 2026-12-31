package frontend

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// subagentBuiltinTools 是子代理可用的内置工具（与 backend/agent 的 subTools 注册对齐），
// 也是可用工具候选项；新建默认不勾选，运行时仍受全局工具开关约束，MCP 工具由 MCP 服务器权限控制。
// 技能工具（list_skills / load_skill / load_skill_resource）不再单独勾选，由可用技能自动控制。
var subagentBuiltinTools = []string{
	"bash", "read_file", "write_file", "edit_file", "glob", "grep",
	"get_current_time", "send_email",
	"save_artifact", "load_artifact", "list_artifacts", "list_artifact_versions", "delete_artifact",
}

// subagentsView 渲染「子代理」面板：用户自定义具名子代理列表、搜索与新建入口。
// subagentRow 是子代理页列表的一行：默认内置子代理（def == nil）或用户自定义子代理。
type subagentRow struct {
	key string
	def *backend.SubagentDef
}

// subagentRows 返回列表全部行：默认子代理固定排在最前，其后按名称排序的自定义子代理。
func (a *chatApp) subagentRows() []subagentRow {
	rows := make([]subagentRow, 0, len(a.snapshots.subagents)+1)
	rows = append(rows, subagentRow{key: "builtin:default"})
	for i := range a.snapshots.subagents {
		d := a.snapshots.subagents[i]
		rows = append(rows, subagentRow{key: "custom:" + d.Name, def: &d})
	}
	return rows
}

func (a *chatApp) subagentsView(c *ui.Context) {
	t := c.Theme()
	rows := filterByKey(a.subagentRows(), a.lists.subagentSearch, func(r subagentRow) string {
		if r.def == nil {
			d := a.defaultSubagentSnapshot()
			return d.Name + " " + d.Description
		}
		return r.def.Name + " " + r.def.Description
	})

	widePageLayout(c, func() {
		pageHeader(c, trText("子代理"), fmt.Sprintf(trText("%d 个内置 · %d 个自定义"), 1, len(a.snapshots.subagents)), func() {
			if btn := components.Button(c, trText("新建子代理"), components.ButtonPrimary).Disabled(a.subagentBusy); btn.Clicked() {
				a.openSubagentEdit(true, "")
			}
		})

		components.Text(c, trText("子代理通过 spawn_subagent 调用；未指定 subagent_type 或传 default 时使用内置默认子代理。")).
			FontSize(fontCaption).TextColor(t.TextMuted)

		listSearch(c, &a.lists.subagentSearch, trText("搜索名称 / 描述"))

		if len(rows) == 0 {
			emptyState(c, lucide.Bot(), trText("没有匹配的子代理"), trText("换个关键词试试。"),
				trText("清空搜索"), func() { a.lists.subagentSearch = "" })
			return
		}

		a.lists.subagentList.Key = func(i int) any { return rows[i].key }
		components.List(c, &a.lists.subagentList, len(rows), func(i int) {
			if rows[i].def == nil {
				a.defaultSubagentCard(c)
				return
			}
			a.subagentCard(c, *rows[i].def)
		}).Grow(1).Gap(space8)
	})
}

// subagentModelBadge 渲染卡片上的模型徽标：模型失效时追加「未配置」并使用警告色。
func (a *chatApp) subagentModelBadge(c *ui.Context, model string) {
	label := trText("模型：") + model
	tone := components.BadgeNeutral
	if !modelConfigured(a.model.models, model) {
		label += trText("（未配置）")
		tone = components.BadgeWarning
	}
	components.Badge(c, label, components.BadgeOptions{Tone: tone})
}

// defaultSubagentSnapshot 返回默认子代理配置快照；快照未载入时回退内置默认值。
func (a *chatApp) defaultSubagentSnapshot() backend.SubagentDef {
	d := a.snapshots.defaultSubagent
	if d.Name == "" {
		d = backend.SubagentDef{
			Name:        backend.DefaultSubagentName,
			Description: backend.DefaultSubagentDescription,
			Skills:      []string{},
		}
	}
	d.Name = backend.DefaultSubagentName
	if strings.TrimSpace(d.Description) == "" {
		d.Description = backend.DefaultSubagentDescription
	}
	if strings.TrimSpace(d.Prompt) == "" {
		d.Prompt = backend.DefaultSubagentPrompt
	}
	if strings.TrimSpace(d.Model) == "" {
		d.Model = a.model.subagentModel
	}
	return d
}

// defaultSubagentCard 渲染内置默认子代理卡片：名称、内置徽标、模型徽标与描述；
// 点击「编辑配置」打开与自定义子代理一致的配置对话框（名称固定、不可删除）。
func (a *chatApp) defaultSubagentCard(c *ui.Context) {
	t := c.Theme()
	d := a.defaultSubagentSnapshot()
	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space4).Children(func() {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.Bot()).Size(14, 14).TextColor(t.TextMuted)
			components.Text(c, backend.DefaultSubagentName).FontSize(fontSmall).Bold().MinWidth(0)
			components.Badge(c, trText("内置"), components.BadgeOptions{Tone: components.BadgeNeutral})
			if model := strings.TrimSpace(d.Model); model != "" {
				a.subagentModelBadge(c, model)
			} else {
				components.Badge(c, trText("模型：跟随默认模型"), components.BadgeOptions{Tone: components.BadgeNeutral})
			}
			ui.Box(c).Grow(1)
			if btn := components.Button(c, trText("编辑配置"), components.ButtonGhost); btn.Clicked() {
				a.openDefaultSubagentEdit()
			}
		})
		components.Text(c, d.Description).
			FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
	})
}

// openDefaultSubagentEdit 打开默认子代理配置对话框：复用子代理表单，但名称固定为
// default、不提供改名与删除入口，可配置工具、技能、MCP 服务器与系统提示。
func (a *chatApp) openDefaultSubagentEdit() {
	if a.subagentBusy {
		a.showNotice(trText("子代理操作进行中，请稍候"), false)
		return
	}
	if a.rejectOtherOrdinaryDialog(dialogSubagent) {
		return
	}
	oldGen := a.subagentEdit.gen
	oldGen.next()
	d := a.defaultSubagentSnapshot()
	toolsC := subagentToolCandidates(a.snapshots.mcps)
	mcpsC := subagentMCPCandidates(a.snapshots.mcps)
	skillsC := subagentSkillCandidates(a.snapshots.skills)
	toolOn := subagentToolEnabledMap(a.snapshots.tools)
	mcpOn := subagentMCPEnabledMap(a.snapshots.mcps)
	skillOn := subagentSkillEnabledMap(a.snapshots.skills)
	selectedSkills := d.Skills
	st := subagentEditState{
		open:         true,
		isDefault:    true,
		originalName: backend.DefaultSubagentName,
		name:         backend.DefaultSubagentName,
		description:  d.Description,
		model:        d.Model,
		prompt:       d.Prompt,
		gen:          oldGen,
		choiceSig:    subagentChoiceSig(toolsC, mcpsC, skillsC, toolOn, mcpOn, skillOn),
		tools:        buildSubagentChoices(toolsC, toolOn, d.Tools),
		mcpServers:   buildSubagentChoices(mcpsC, mcpOn, d.MCPServers),
		skills:       buildSubagentChoices(skillsC, skillOn, selectedSkills),
	}
	if d.MaxTurns > 0 {
		st.maxTurns = strconv.Itoa(d.MaxTurns)
	}
	a.subagentEdit = st
}

// subagentSummaryBadge 渲染卡片底部的紧凑摘要徽标（权限数量/轮次/失效提示）。
func subagentSummaryBadge(c *ui.Context, label string, warning bool) {
	tone := components.BadgeNeutral
	if warning {
		tone = components.BadgeWarning
	}
	components.Badge(c, label, components.BadgeOptions{Tone: tone})
}

// subagentInvalidRefs 统计子代理已选中但已不存在或全局停用的工具/MCP/技能引用。
func (a *chatApp) subagentInvalidRefs(d backend.SubagentDef) (missing, disabled int) {
	toolOn := subagentToolEnabledMap(a.snapshots.tools)
	mcpOn := subagentMCPEnabledMap(a.snapshots.mcps)
	skillOn := subagentSkillEnabledMap(a.snapshots.skills)
	for _, name := range d.Tools {
		if !a.subagentToolConfigured(name) {
			missing++
		} else if !toolOn[name] {
			disabled++
		}
	}
	for _, name := range d.MCPServers {
		if !a.mcpServerConfigured(name) {
			missing++
		} else if !mcpOn[name] {
			disabled++
		}
	}
	if d.Skills != nil {
		for _, name := range d.Skills {
			if !a.subagentSkillConfigured(name) {
				missing++
			} else if !skillOn[name] {
				disabled++
			}
		}
	}
	return missing, disabled
}

// subagentCardSummary 在卡片底部用紧凑徽标展示轮次与权限数量；详细列表收在编辑弹窗里，
// 避免列表页被长工具名/提示词刷屏；存在失效或停用引用时给出警告徽标。
func (a *chatApp) subagentCardSummary(c *ui.Context, d backend.SubagentDef) {
	ui.Row(c).FillWidth().Wrap().Gap(space6).AlignItems(ui.Center).Children(func() {
		turn := fmt.Sprintf(trText("默认 %d 轮"), backend.DefaultSubagentMaxTurns)
		if d.MaxTurns > 0 {
			turn = fmt.Sprintf(trText("%d 轮"), d.MaxTurns)
		}
		subagentSummaryBadge(c, turn, false)
		if n := len(d.Tools); n > 0 {
			subagentSummaryBadge(c, fmt.Sprintf(trText("工具 %d"), n), false)
		} else {
			subagentSummaryBadge(c, trText("工具 未选"), false)
		}
		if n := len(d.MCPServers); n > 0 {
			subagentSummaryBadge(c, fmt.Sprintf(trText("MCP %d"), n), false)
		} else {
			subagentSummaryBadge(c, trText("MCP 未选"), false)
		}
		switch {
		case d.Skills == nil:
			subagentSummaryBadge(c, trText("技能 全部"), false)
		case len(d.Skills) > 0:
			subagentSummaryBadge(c, fmt.Sprintf(trText("技能 %d"), len(d.Skills)), false)
		default:
			subagentSummaryBadge(c, trText("技能 未选"), false)
		}
		missing, disabled := a.subagentInvalidRefs(d)
		if missing > 0 {
			subagentSummaryBadge(c, fmt.Sprintf(trText("%d 项未配置"), missing), true)
		}
		if disabled > 0 {
			subagentSummaryBadge(c, fmt.Sprintf(trText("%d 项已停用"), disabled), true)
		}
	})
}

// subagentCard 渲染一个自定义子代理卡片：名称/模型、描述、可用工具与权限摘要。
func (a *chatApp) subagentCard(c *ui.Context, d backend.SubagentDef) {
	t := c.Theme()
	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space4).Children(func() {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.Bot()).Size(14, 14).TextColor(t.TextMuted)
			components.Text(c, d.Name).FontSize(fontSmall).Bold().MinWidth(0)
			components.Badge(c, trText("自定义"), components.BadgeOptions{Tone: components.BadgeNeutral})
			if d.Model != "" {
				a.subagentModelBadge(c, d.Model)
			} else {
				components.Badge(c, trText("模型：跟随默认模型"), components.BadgeOptions{Tone: components.BadgeNeutral})
			}
			ui.Box(c).Grow(1)
			if btn := components.Button(c, trText("编辑"), components.ButtonGhost).Disabled(a.subagentBusy); btn.Clicked() {
				a.openSubagentEdit(false, d.Name)
			}
			cardMenuButton(c, func(m *ui.Menu) {
				if it := m.Item(trText("删除")).Disabled(a.subagentBusy).Danger(); it.Chosen() {
					name := d.Name
					a.askConfirm(trText("删除子代理"),
						trText("将删除「")+name+trText("」的自定义配置，此操作不可撤销。"),
						trText("删除"), func() { a.deleteSubagentAsync(name) })
				}
			})
		})
		if d.Description != "" {
			components.Text(c, d.Description).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
		}
		a.subagentCardSummary(c, d)
	})
}

// subagentToolCandidates 返回可用工具候选项：子代理可用的内置工具。
// MCP 工具由下方 MCP 服务器权限单独控制，不再需要按服务器勾选通配项。
func subagentToolCandidates(_ []backend.MCPServerStatus) []string {
	out := make([]string, 0, len(subagentBuiltinTools))
	seen := make(map[string]bool, len(subagentBuiltinTools))
	for _, name := range subagentBuiltinTools {
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// subagentMCPCandidates 返回 MCP 服务器候选项名称。
func subagentMCPCandidates(mcps []backend.MCPServerStatus) []string {
	out := make([]string, 0, len(mcps))
	seen := make(map[string]bool, len(mcps))
	for _, m := range mcps {
		if m.Name == "" || seen[m.Name] {
			continue
		}
		seen[m.Name] = true
		out = append(out, m.Name)
	}
	return out
}

// subagentSkillCandidates 返回可用技能候选项名称（当前全部生效技能）。
func subagentSkillCandidates(skills []backend.SkillEntry) []string {
	out := make([]string, 0, len(skills))
	seen := make(map[string]bool, len(skills))
	for _, s := range skills {
		if s.Name == "" || seen[s.Name] {
			continue
		}
		seen[s.Name] = true
		out = append(out, s.Name)
	}
	return out
}

// subagentToolEnabledMap 返回内置工具当前是否启用；快照尚未加载到该工具时按启用处理。
func subagentToolEnabledMap(tools []backend.ToolInfo) map[string]bool {
	known := make(map[string]bool, len(tools))
	for _, t := range tools {
		known[t.Name] = t.Enabled
	}
	out := make(map[string]bool, len(subagentBuiltinTools))
	for _, name := range subagentBuiltinTools {
		if en, ok := known[name]; ok {
			out[name] = en
			continue
		}
		out[name] = true
	}
	return out
}

// subagentMCPEnabledMap 返回已配置 MCP 服务器的启用状态。
func subagentMCPEnabledMap(mcps []backend.MCPServerStatus) map[string]bool {
	out := make(map[string]bool, len(mcps))
	for _, m := range mcps {
		if m.Name != "" {
			out[m.Name] = m.Enabled
		}
	}
	return out
}

// subagentSkillEnabledMap 返回技能目录中各技能的启用状态。
func subagentSkillEnabledMap(skills []backend.SkillEntry) map[string]bool {
	out := make(map[string]bool, len(skills))
	for _, s := range skills {
		if s.Name != "" {
			out[s.Name] = s.Enabled
		}
	}
	return out
}

// enabledSubagentNames 返回当前全局启用的候选项名称。
func enabledSubagentNames(names []string, enabled map[string]bool) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if enabled[name] {
			out = append(out, name)
		}
	}
	return out
}

// subagentChoiceSig 生成候选项及启用状态签名，用于判断快照变化后是否需要重建勾选项列表。
func subagentChoiceSig(tools, mcps, skills []string, toolOn, mcpOn, skillOn map[string]bool) string {
	var b strings.Builder
	write := func(names []string, enabled map[string]bool) {
		for _, name := range names {
			b.WriteString(name)
			if enabled[name] {
				b.WriteString(":1,")
			} else {
				b.WriteString(":0,")
			}
		}
		b.WriteString("|")
	}
	write(tools, toolOn)
	write(mcps, mcpOn)
	write(skills, skillOn)
	return b.String()
}

// buildSubagentChoices 按候选项顺序构建勾选项列表：仅全局启用的候选项可选；
// 已选中但全局停用的项保留为只读「已停用」，避免保存时静默丢失；
// 已选但已不存在的项保留为「未配置」失效引用。
func buildSubagentChoices(candidates []string, enabled map[string]bool, selected []string) []subagentChoice {
	chosen := make(map[string]bool, len(selected))
	for _, name := range selected {
		if name != "" {
			chosen[name] = true
		}
	}
	out := make([]subagentChoice, 0, len(candidates)+len(selected))
	seen := make(map[string]bool, len(candidates)+len(selected))
	for _, name := range candidates {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if !enabled[name] {
			if !chosen[name] {
				continue // 全局停用且未选中：不可选
			}
			out = append(out, subagentChoice{Name: name, On: true, Configured: true, Disabled: true})
			continue
		}
		out = append(out, subagentChoice{Name: name, On: chosen[name], Configured: true})
	}
	var stale []string
	for _, name := range selected {
		if name != "" && !seen[name] {
			seen[name] = true
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	for _, name := range stale {
		out = append(out, subagentChoice{Name: name, On: true, Configured: false})
	}
	return out
}

// subagentChoiceValues 返回已勾选项名称（保持候选项顺序）。
func subagentChoiceValues(list []subagentChoice) []string {
	out := make([]string, 0, len(list))
	for _, ch := range list {
		if ch.On {
			out = append(out, ch.Name)
		}
	}
	return out
}

// syncSubagentChoices 在快照变化时重建对话框候选项（保留已勾选状态）。
func (a *chatApp) syncSubagentChoices() {
	st := &a.subagentEdit
	toolsC := subagentToolCandidates(a.snapshots.mcps)
	mcpsC := subagentMCPCandidates(a.snapshots.mcps)
	skillsC := subagentSkillCandidates(a.snapshots.skills)
	toolOn := subagentToolEnabledMap(a.snapshots.tools)
	mcpOn := subagentMCPEnabledMap(a.snapshots.mcps)
	skillOn := subagentSkillEnabledMap(a.snapshots.skills)
	sig := subagentChoiceSig(toolsC, mcpsC, skillsC, toolOn, mcpOn, skillOn)
	if sig == st.choiceSig && st.tools != nil && st.mcpServers != nil && st.skills != nil {
		return
	}
	st.tools = buildSubagentChoices(toolsC, toolOn, subagentChoiceValues(st.tools))
	st.mcpServers = buildSubagentChoices(mcpsC, mcpOn, subagentChoiceValues(st.mcpServers))
	st.skills = buildSubagentChoices(skillsC, skillOn, subagentChoiceValues(st.skills))
	st.choiceSig = sig
}

// subagentToolConfigured 报告可用工具项是否仍对应子代理可用的内置工具。
func (a *chatApp) subagentToolConfigured(name string) bool {
	for _, t := range subagentBuiltinTools {
		if t == name {
			return true
		}
	}
	for _, t := range a.snapshots.tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// mcpServerConfigured 报告 MCP 服务器名是否仍在当前配置中。
func (a *chatApp) mcpServerConfigured(name string) bool {
	for _, m := range a.snapshots.mcps {
		if m.Name == name {
			return true
		}
	}
	return false
}

// subagentSkillConfigured 报告技能名是否仍在当前技能快照中。
func (a *chatApp) subagentSkillConfigured(name string) bool {
	for _, s := range a.snapshots.skills {
		if s.Name == name {
			return true
		}
	}
	return false
}

// formatSubagentRefs 拼接引用列表；失效项追加「（未配置）」标注（与模型未配置标注一致）。
func formatSubagentRefs(names []string, configured func(string) bool) string {
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = name
		if !configured(name) {
			parts[i] += trText("（未配置）")
		}
	}
	return strings.Join(parts, trText("、"))
}

func cloneSubagentView(d backend.SubagentDef) backend.SubagentDef {
	d.Tools = append([]string(nil), d.Tools...)
	d.MCPServers = append([]string(nil), d.MCPServers...)
	if d.Skills != nil {
		d.Skills = append([]string{}, d.Skills...)
	}
	return d
}

func (a *chatApp) upsertSubagentSnapshot(def backend.SubagentDef) {
	list := make([]backend.SubagentDef, 0, len(a.snapshots.subagents)+1)
	found := false
	for _, d := range a.snapshots.subagents {
		if d.Name == def.Name {
			list = append(list, cloneSubagentView(def))
			found = true
			continue
		}
		list = append(list, d)
	}
	if !found {
		list = append(list, cloneSubagentView(def))
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	a.snapshots.subagents = list
}

func (a *chatApp) removeSubagentSnapshot(name string) {
	list := make([]backend.SubagentDef, 0, len(a.snapshots.subagents))
	for _, d := range a.snapshots.subagents {
		if d.Name != name {
			list = append(list, d)
		}
	}
	a.snapshots.subagents = list
}

// beginSubagentBusy / endSubagentBusy 维护子代理列表的忙碌态与服务端版本水印。
func (a *chatApp) beginSubagentBusy() {
	a.subagentBusy = true
	a.domains.subagents.beginPending()
}

func (a *chatApp) endSubagentBusy() {
	a.subagentBusy = false
	a.domains.subagents.settle(a.backend.StateVersion())
}
