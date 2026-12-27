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

// subagentsView 渲染「子代理」面板：用户自定义具名子代理列表、搜索与新建入口。
// 插件提供的子代理仍在插件页随插件安装/启停；此处只编辑用户配置的定义。
func (a *chatApp) subagentsView(c *ui.Context) {
	t := c.Theme()
	subagents := filterByKey(a.snapshots.subagents, a.lists.subagentSearch, func(d backend.SubagentDef) string {
		return strings.Join([]string{
			d.Name, d.Description, d.Model, strconv.Itoa(d.MaxTurns),
			strings.Join(d.Tools, " "),
			strings.Join(d.MCPServers, " "),
			strings.Join(d.Skills, " "),
			d.Prompt,
		}, " ")
	})

	widePageLayout(c, func() {
		pageHeader(c, trText("子代理"), fmt.Sprintf(trText("%d 个自定义子代理"), len(a.snapshots.subagents)), func() {
			if btn := components.Button(c, trText("新建子代理"), components.ButtonPrimary).Disabled(a.subagentBusy); btn.Clicked() {
				a.openSubagentEdit(true, "")
			}
		})

		components.Text(c, trText("子代理通过 spawn_subagent 的 subagent_type 调用；自定义同名子代理优先于插件短名，插件子代理仍可用 plugin:agent 限定名。未指定 subagent_type 时使用默认子代理；插件随包提供的子代理在「插件」页查看。")).
			FontSize(fontCaption).TextColor(t.TextMuted)

		if len(a.snapshots.subagents) > 0 {
			listSearch(c, &a.lists.subagentSearch, trText("搜索名称 / 描述 / 模型 / 工具"))
		}

		if len(a.snapshots.subagents) == 0 {
			emptyState(c, lucide.Bot(), trText("暂无自定义子代理"), trText("新建子代理，配置名称、模型、工具白名单与 MCP / 技能访问权限。"),
				trText("新建子代理"), func() { a.openSubagentEdit(true, "") })
			return
		}
		if len(subagents) == 0 {
			emptyState(c, lucide.Bot(), trText("没有匹配的子代理"), trText("换个关键词试试。"),
				trText("清空搜索"), func() { a.lists.subagentSearch = "" })
			return
		}

		a.lists.subagentList.Key = func(i int) any { return subagents[i].Name }
		components.List(c, &a.lists.subagentList, len(subagents), func(i int) {
			a.subagentCard(c, subagents[i])
		}).Grow(1).Gap(space8)
	})
}

// subagentCard 渲染一个自定义子代理卡片：名称/模型、描述、工具白名单与权限摘要。
func (a *chatApp) subagentCard(c *ui.Context, d backend.SubagentDef) {
	t := c.Theme()
	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space4).Children(func() {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.Bot()).Size(14, 14).TextColor(t.TextMuted)
			components.Text(c, d.Name).FontSize(fontSmall).Bold().MinWidth(0)
			components.Badge(c, trText("自定义"), components.BadgeOptions{Tone: components.BadgeNeutral})
			if d.Model != "" {
				label := trText("模型：") + d.Model
				tone := components.BadgeNeutral
				if !modelConfigured(a.model.models, d.Model) {
					label += trText("（未配置）")
					tone = components.BadgeWarning
				}
				components.Badge(c, label, components.BadgeOptions{Tone: tone})
			}
			ui.Box(c).Grow(1)
			cardMenuButton(c, func(m *ui.Menu) {
				if m.Item(trText("编辑")).Disabled(a.subagentBusy).Chosen() {
					a.openSubagentEdit(false, d.Name)
				}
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
		turnText := fmt.Sprintf(trText("默认（%d 轮）"), backend.DefaultSubagentMaxTurns)
		if d.MaxTurns > 0 {
			turnText = fmt.Sprintf(trText("%d 轮"), d.MaxTurns)
		}
		pluginDetailLine(c, trText("轮次上限"), turnText)
		tools := trText("全部默认子代理工具")
		if len(d.Tools) > 0 {
			tools = strings.Join(d.Tools, trText("、"))
		}
		pluginDetailLine(c, trText("工具"), tools)
		skillText := trText("无（仅用户技能）")
		if d.AllSkills {
			skillText = trText("全部")
		} else if len(d.Skills) > 0 {
			skillText = strings.Join(d.Skills, trText("、"))
		}
		pluginDetailLine(c, trText("插件技能"), skillText)
		mcpText := trText("无")
		if d.AllMCPServers {
			mcpText = trText("全部")
		} else if len(d.MCPServers) > 0 {
			mcpText = strings.Join(d.MCPServers, trText("、"))
		}
		pluginDetailLine(c, "MCP", mcpText)
		if prompt := strings.Join(strings.Fields(d.Prompt), " "); prompt != "" {
			pluginDetailLine(c, trText("系统提示"), clipText(prompt, 120))
		}
	})
}

// openSubagentEdit 打开新建/编辑子代理对话框。列表快照已包含完整定义，无需异步读取。
func (a *chatApp) openSubagentEdit(isNew bool, name string) {
	if a.subagentBusy {
		a.showNotice(trText("子代理操作进行中，请稍候"), false)
		return
	}
	if a.rejectOtherOrdinaryDialog(dialogSubagent) {
		return
	}
	oldGen := a.subagentEdit.gen
	oldGen.next()
	st := subagentEditState{open: true, isNew: isNew, originalName: name, gen: oldGen}
	if isNew {
		a.subagentEdit = st
		return
	}
	for _, d := range a.snapshots.subagents {
		if d.Name != name {
			continue
		}
		st.name = d.Name
		st.description = d.Description
		st.model = d.Model
		if d.MaxTurns > 0 {
			st.maxTurns = strconv.Itoa(d.MaxTurns)
		}
		st.tools = strings.Join(d.Tools, "\n")
		st.mcpServers = strings.Join(d.MCPServers, "\n")
		st.skills = strings.Join(d.Skills, "\n")
		st.allMCP = d.AllMCPServers
		st.allSkills = d.AllSkills
		st.prompt = d.Prompt
		a.subagentEdit = st
		return
	}
	a.showNotice(trText("子代理不存在：")+name, false)
}

// splitSubagentList 把逗号/空白/换行分隔的输入拆成去重列表。
func splitSubagentList(raw string) []string {
	// 权限名（MCP 服务器/插件技能）可能包含空格，只按逗号或换行分隔；
	// 工具白名单另用 splitSubagentToolList 支持空白分隔。
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(fields))
	seen := make(map[string]bool, len(fields))
	for _, item := range fields {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

// splitSubagentToolList 拆分工具白名单：支持逗号、换行与空白分隔。
func splitSubagentToolList(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
	out := make([]string, 0, len(fields))
	seen := make(map[string]bool, len(fields))
	for _, item := range fields {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

// subagentMultilineField 渲染子代理表单的多行输入项；disabled 为 true 时禁用整行。
func subagentMultilineField(c *ui.Context, label string, value *string, placeholder string, disabled bool) {
	t := c.Theme()
	col := ui.Column(c).FillWidth().Gap(space4)
	if disabled {
		col = col.Disabled(true)
	}
	col.Children(func() {
		components.Text(c, label).FontSize(fontSmall).TextColor(t.TextMuted)
		components.TextBox(c, value, components.TextBoxOptions{Multiline: true}).
			Placeholder(placeholder).FillWidth().Height(64)
	})
}

// availableMCPHint 返回当前 MCP 服务器名称提示（供权限输入框参考）。
func availableMCPHint(list []backend.MCPServerStatus) string {
	names := make([]string, 0, len(list))
	for _, st := range list {
		if st.Name != "" {
			names = append(names, st.Name)
		}
	}
	if len(names) == 0 {
		return trText("当前没有可用的 MCP 服务器")
	}
	return trText("可用 MCP 服务器：") + strings.Join(names, trText("、"))
}

// availableSkillHint 返回当前可用的插件技能限定名提示。
func availableSkillHint(list []backend.SkillEntry) string {
	names := make([]string, 0, len(list))
	for _, s := range list {
		if s.Source != "" {
			names = append(names, s.Name)
		}
	}
	if len(names) == 0 {
		return trText("当前没有插件技能（用户技能始终可见）")
	}
	return trText("可用插件技能：") + strings.Join(names, trText("、"))
}

// subagentDialog 渲染子代理配置对话框（名称、模型、工具/权限与系统提示）。
// 字段较多，内容放入可滚动区域，窄高窗口下也不越界。
func (a *chatApp) subagentDialog(c *ui.Context) {
	st := &a.subagentEdit
	if !st.open {
		return
	}
	title := trText("新建子代理")
	if !st.isNew {
		title = trText("编辑子代理 · ") + st.originalName
	}
	frameDialog(c, &st.open, dialogLG, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			var close func()
			if !st.saving {
				close = func() { st.open = false }
			}
			dialogHeader(c, title, close)
			components.ScrollView(c, components.ScrollViewOptions{}).
				Height(settingsScrollHeight(c)).Gap(space12).Children(func() {
				if st.isNew {
					settingsField(c, trText("名称"), &st.name, trText("小写字母、数字与连字符，如 reviewer"), false,
						trText("作为 spawn_subagent 的 subagent_type；创建后不可改名"))
				} else {
					settingsRow(c, trText("名称"), st.originalName)
				}
				settingsField(c, trText("描述"), &st.description, trText("一句话说明该子代理的职责"), false, "")
				ui.Column(c).FillWidth().Gap(space4).Children(func() {
					components.Text(c, trText("模型")).FontSize(fontSmall).TextColor(c.Theme().TextMuted)
					sel := components.NativeSelect(c, &st.model,
						modelSelectOptions(a.model.models, st.model, trText("沿用默认子代理模型")))
					sel.Trigger.Label(trText("子代理模型"))
					components.Text(c, trText("留空沿用默认子代理模型（未配置时沿用当前主模型）；选项来自设置页已配置的模型。")).
						FontSize(fontCaption).TextColor(c.Theme().TextMuted)
				})
				settingsField(c, trText("轮次上限"), &st.maxTurns,
					fmt.Sprintf(trText("留空默认 %d，范围 1-%d"), backend.DefaultSubagentMaxTurns, backend.MaxSubagentMaxTurns), false,
					trText("子代理最多执行的 LLM 轮次；等价于插件 agents frontmatter 的 max_turns"))
				subagentMultilineField(c, trText("工具白名单"), &st.tools,
					trText("留空允许全部默认子代理工具；逗号或换行分隔，支持 * 后缀通配（如 mcp__server__*）"), false)
				components.Checkbox(c, &st.allMCP, trText("允许全部 MCP 服务器"))
				subagentMultilineField(c, trText("MCP 服务器"), &st.mcpServers,
					trText("指定允许的 MCP 服务器名（逗号或换行分隔）；留空不允许 MCP"), st.allMCP)
				components.Text(c, availableMCPHint(a.snapshots.mcps)).
					FontSize(fontCaption).TextColor(c.Theme().TextMuted).Selectable()
				components.Checkbox(c, &st.allSkills, trText("允许全部插件技能"))
				subagentMultilineField(c, trText("插件技能"), &st.skills,
					trText("指定允许的插件技能（如 plugin:skill，逗号或换行分隔）；留空仅用户技能可见"), st.allSkills)
				components.Text(c, availableSkillHint(a.snapshots.skills)).
					FontSize(fontCaption).TextColor(c.Theme().TextMuted).Selectable()
				components.Text(c, trText("系统提示")).FontSize(fontSmall).TextColor(c.Theme().TextMuted)
				components.TextBox(c, &st.prompt, components.TextBoxOptions{Multiline: true}).
					Placeholder(trText("子代理的系统提示与行为指令（可留空，沿用默认子代理提示）")).
					Height(180).Grow(1)
			})
			if st.err != "" {
				components.Text(c, st.err).FontSize(fontCaption).TextColor(c.Theme().Danger).Selectable()
			}
			saveLabel := trText("保存")
			if st.saving {
				saveLabel = trText("保存中…")
			}
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, disabled: st.saving, onClick: func() { st.open = false }},
				dialogAction{label: saveLabel, variant: components.ButtonPrimary, disabled: st.saving || a.subagentBusy,
					onClick: a.saveSubagent},
			)
		})
	})
}

// saveSubagent 校验并提交自定义子代理配置；失败保留对话框并就地展示原因。
func (a *chatApp) saveSubagent() {
	st := &a.subagentEdit
	if st.saving {
		return
	}
	if a.subagentBusy {
		st.err = trText("子代理操作进行中，请稍后再保存")
		return
	}
	name := strings.TrimSpace(st.originalName)
	if st.isNew {
		name = strings.TrimSpace(st.name)
		if name == "" {
			st.err = trText("名称不能为空")
			return
		}
		if !backend.ValidSubagentName(name) {
			st.err = trText("名称非法：仅允许小写字母、数字与连字符，长度 1-64")
			return
		}
		for _, d := range a.snapshots.subagents {
			if d.Name == name {
				st.err = trText("已存在同名子代理：") + name + trText("（请直接编辑，或换一个名称）")
				return
			}
		}
	}
	maxTurns := 0
	if raw := strings.TrimSpace(st.maxTurns); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > backend.MaxSubagentMaxTurns {
			st.err = fmt.Sprintf(trText("轮次上限非法：需为 1-%d 的整数，留空使用默认 %d 轮"),
				backend.MaxSubagentMaxTurns, backend.DefaultSubagentMaxTurns)
			return
		}
		maxTurns = n
	}
	def := backend.SubagentDef{
		Name:          name,
		Description:   strings.TrimSpace(st.description),
		Model:         strings.TrimSpace(st.model),
		MaxTurns:      maxTurns,
		Tools:         splitSubagentToolList(st.tools),
		Prompt:        strings.TrimSpace(st.prompt),
		MCPServers:    splitSubagentList(st.mcpServers),
		Skills:        splitSubagentList(st.skills),
		AllMCPServers: st.allMCP,
		AllSkills:     st.allSkills,
	}
	gen := st.gen.value()
	saveSeq := st.saveSeq.next()
	st.saving = true
	st.err = ""
	a.beginSubagentBusy()
	var err error
	runAsync(a, "ui.subagentSave", func() {
		err = a.backend.SaveSubagent(def)
	}, func() {
		a.endSubagentBusy()
		baseMatch := a.subagentEdit.gen.current(gen) && a.subagentEdit.saveSeq.current(saveSeq)
		if baseMatch {
			a.subagentEdit.saving = false
		}
		if err != nil {
			if baseMatch && a.subagentEdit.open {
				a.subagentEdit.err = trText("保存失败：") + err.Error()
			} else {
				a.showNotice(trText("保存子代理失败：")+err.Error(), false)
			}
			return
		}
		if baseMatch && a.subagentEdit.open {
			a.subagentEdit = subagentEditState{gen: a.subagentEdit.gen, saveSeq: a.subagentEdit.saveSeq}
		}
		a.upsertSubagentSnapshot(def)
		a.showNotice(trText("已保存子代理：")+name, true)
		a.pollSnapshotsAsync()
	})
}

// deleteSubagentAsync 后台删除自定义子代理并刷新快照。
func (a *chatApp) deleteSubagentAsync(name string) {
	if a.subagentBusy {
		a.showNotice(trText("子代理操作进行中，请稍候"), false)
		return
	}
	a.beginSubagentBusy()
	var err error
	runAsync(a, "ui.subagentDelete", func() {
		err = a.backend.DeleteSubagent(name)
	}, func() {
		a.endSubagentBusy()
		if err != nil {
			a.showNotice(trText("删除子代理失败：")+err.Error(), false)
			return
		}
		if a.subagentEdit.open && !a.subagentEdit.isNew && a.subagentEdit.originalName == name {
			gen := a.subagentEdit.gen
			gen.invalidate()
			a.subagentEdit = subagentEditState{gen: gen}
		}
		a.removeSubagentSnapshot(name)
		a.showNotice(trText("已删除子代理：")+name, true)
		a.pollSnapshotsAsync()
	})
}

func cloneSubagentView(d backend.SubagentDef) backend.SubagentDef {
	d.Tools = append([]string(nil), d.Tools...)
	d.MCPServers = append([]string(nil), d.MCPServers...)
	d.Skills = append([]string(nil), d.Skills...)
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
