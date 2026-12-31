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
// 也是工具白名单候选项；默认全部选中，运行时仍受全局工具开关约束，MCP 工具由 MCP 服务器权限控制。
var subagentBuiltinTools = []string{
	"bash", "read_file", "write_file", "edit_file", "glob", "grep",
	"get_current_time", "send_email",
	"list_skills", "load_skill", "load_skill_resource",
	"save_artifact", "load_artifact", "list_artifacts", "list_artifact_versions", "delete_artifact",
}

// subagentsView 渲染「子代理」面板：用户自定义具名子代理列表、搜索与新建入口。
// 插件提供的子代理仍在插件页随插件安装/启停；此处只编辑用户配置的定义。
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

		components.Text(c, trText("子代理通过 spawn_subagent 的 subagent_type 调用；未指定 subagent_type 或传 default 时使用内置默认子代理 default，自定义同名子代理优先于插件短名，插件子代理仍可用 plugin:agent 限定名；插件随包提供的子代理在「插件」页查看。")).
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
			Tools:       backend.DefaultSubagentTools(),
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
// default、不提供改名与删除入口，可配置工具、MCP 服务器与系统提示。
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
	st := subagentEditState{
		open:         true,
		isDefault:    true,
		originalName: backend.DefaultSubagentName,
		name:         backend.DefaultSubagentName,
		description:  d.Description,
		model:        d.Model,
		prompt:       d.Prompt,
		gen:          oldGen,
		choiceSig:    subagentChoiceSig(toolsC, mcpsC),
		tools:        buildSubagentChoices(toolsC, d.Tools),
		mcpServers:   buildSubagentChoices(mcpsC, d.MCPServers),
	}
	if d.MaxTurns > 0 {
		st.maxTurns = strconv.Itoa(d.MaxTurns)
	}
	a.subagentEdit = st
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
				a.subagentModelBadge(c, d.Model)
			} else {
				components.Badge(c, trText("模型：跟随默认模型"), components.BadgeOptions{Tone: components.BadgeNeutral})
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
		tools := trText("无")
		if len(d.Tools) > 0 {
			tools = formatSubagentRefs(d.Tools, a.subagentToolConfigured)
		}
		pluginDetailLine(c, trText("工具"), tools)
		mcpText := trText("无")
		if len(d.MCPServers) > 0 {
			mcpText = formatSubagentRefs(d.MCPServers, a.mcpServerConfigured)
		}
		pluginDetailLine(c, "MCP", mcpText)
		if prompt := strings.Join(strings.Fields(d.Prompt), " "); prompt != "" {
			pluginDetailLine(c, trText("系统提示"), clipText(prompt, 120))
		}
	})
}

// subagentToolCandidates 返回工具白名单候选项：子代理可用的内置工具。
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

// subagentChoiceSig 生成候选项签名，用于判断快照变化后是否需要重建勾选项列表。
func subagentChoiceSig(tools, mcps []string) string {
	return strings.Join(tools, ",") + "|" + strings.Join(mcps, ",")
}

// buildSubagentChoices 按候选项顺序构建勾选项列表，并保留已选但已失效的项（标注未配置）。
func buildSubagentChoices(candidates, selected []string) []subagentChoice {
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
	sig := subagentChoiceSig(toolsC, mcpsC)
	if sig == st.choiceSig && st.tools != nil && st.mcpServers != nil {
		return
	}
	st.tools = buildSubagentChoices(toolsC, subagentChoiceValues(st.tools))
	st.mcpServers = buildSubagentChoices(mcpsC, subagentChoiceValues(st.mcpServers))
	st.choiceSig = sig
}

// subagentToolConfigured 报告工具白名单项是否仍对应子代理可用的内置工具。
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
	toolsC := subagentToolCandidates(a.snapshots.mcps)
	mcpsC := subagentMCPCandidates(a.snapshots.mcps)
	st := subagentEditState{
		open:       true,
		isNew:      isNew,
		gen:        oldGen,
		choiceSig:  subagentChoiceSig(toolsC, mcpsC),
		tools:      buildSubagentChoices(toolsC, toolsC),
		mcpServers: buildSubagentChoices(mcpsC, nil),
	}
	if isNew {
		a.subagentEdit = st
		return
	}
	for _, d := range a.snapshots.subagents {
		if d.Name != name {
			continue
		}
		st.originalName = d.Name
		st.name = d.Name
		st.description = d.Description
		st.model = d.Model
		if d.MaxTurns > 0 {
			st.maxTurns = strconv.Itoa(d.MaxTurns)
		}
		st.tools = buildSubagentChoices(toolsC, d.Tools)
		st.mcpServers = buildSubagentChoices(mcpsC, d.MCPServers)
		st.prompt = d.Prompt
		a.subagentEdit = st
		return
	}
	a.showNotice(trText("子代理不存在：")+name, false)
}

// subagentChoiceChips 渲染可换行的胶囊式多选控件；失效项追加「未配置」标注。
func subagentChoiceChips(c *ui.Context, list []subagentChoice) {
	ui.Row(c).FillWidth().Wrap().Gap(space6).AlignItems(ui.Center).Children(func() {
		for i := range list {
			label := list[i].Name
			if !list[i].Configured {
				label += trText("（未配置）")
			}
			components.ToggleButton(c, &list[i].On, label)
		}
	})
}

// subagentChoicesHaveStale 报告勾选项里是否含已失效引用。
func subagentChoicesHaveStale(list []subagentChoice) bool {
	for _, ch := range list {
		if !ch.Configured {
			return true
		}
	}
	return false
}

// subagentSelectedCount 返回已勾选数量。
func subagentSelectedCount(list []subagentChoice) int {
	n := 0
	for _, ch := range list {
		if ch.On {
			n++
		}
	}
	return n
}

// subagentSelectSummary 生成权限分组右侧的一行摘要。
func subagentSelectSummary(list []subagentChoice) string {
	if n := subagentSelectedCount(list); n > 0 {
		return fmt.Sprintf(trText("已选 %d 项"), n)
	}
	return trText("未选择")
}

// subagentPermissionHeader 渲染权限子分组标题 + 右侧摘要（可附带「允许全部」胶囊开关）。
func subagentPermissionHeader(c *ui.Context, title, summary string, all *bool, allLabel string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, title).FontSize(fontSmall).Bold().TextColor(t.Text)
		if summary != "" {
			components.Text(c, summary).FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).MinWidth(0)
		} else {
			ui.Box(c).Grow(1)
		}
		if all != nil {
			components.ToggleButton(c, all, allLabel)
		}
	})
}

// subagentDialog 渲染子代理配置对话框：卡片式分组（基本信息 / 执行 / 权限 / 系统提示），
// 权限候选项用胶囊多选替代整屏复选框；内容放入可滚动区域，窄高窗口下也不越界。
func (a *chatApp) subagentDialog(c *ui.Context) {
	st := &a.subagentEdit
	if !st.open {
		return
	}
	a.syncSubagentChoices()
	title := trText("新建子代理")
	if st.isDefault {
		title = trText("默认子代理 · ") + backend.DefaultSubagentName
	} else if !st.isNew {
		title = trText("编辑子代理 · ") + st.originalName
	}
	frameDialog(c, &st.open, dialogXL, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			var close func()
			if !st.saving {
				close = func() { st.open = false }
			}
			dialogHeader(c, title, close)
			scrollView(c, components.ScrollViewOptions{}).
				Height(settingsScrollHeight(c)).Gap(space12).Children(func() {
				formDialogCard(c, trText("基本信息"), "", func() {
					ui.Row(c).FillWidth().Wrap().Gap(space12).AlignItems(ui.Start).Children(func() {
						nameHint := trText("作为 spawn_subagent 的 subagent_type；创建后不可改名")
						if st.isDefault {
							nameHint = trText("内置子代理的固定名称，不可修改")
						}
						formFieldColumn(c, trText("名称"), nameHint, func() {
							if st.isNew {
								components.TextBox(c, &st.name, components.TextBoxOptions{}).
									Placeholder(trText("小写字母、数字与连字符，如 reviewer")).FillWidth()
								return
							}
							ui.Box(c).FillWidth().Padding(space8, space10).Radius(radiusSM).
								Background(c.Theme().Background).Border(1, c.Theme().Border).Children(func() {
								components.Text(c, st.originalName).Selectable()
							})
						})
						formFieldColumn(c, trText("描述"), "", func() {
							components.TextBox(c, &st.description, components.TextBoxOptions{}).
								Placeholder(trText("一句话说明该子代理的职责")).FillWidth()
						})
					})
				})

				formDialogCard(c, trText("执行"), "", func() {
					ui.Row(c).FillWidth().Wrap().Gap(space12).AlignItems(ui.Start).Children(func() {
						formFieldColumn(c, trText("轮次上限"),
							trText("子代理最多执行的 LLM 轮次；等价于插件 agents frontmatter 的 max_turns"), func() {
								components.TextBox(c, &st.maxTurns, components.TextBoxOptions{}).
									Placeholder(fmt.Sprintf(trText("留空默认 %d，范围 1-%d"),
										backend.DefaultSubagentMaxTurns, backend.MaxSubagentMaxTurns)).
									FillWidth()
							})
						modelHint := trText("留空跟随默认模型；选择具体模型时使用该模型的独立端点与参数。")
						modelLabel := trText("子代理模型")
						if st.isDefault {
							modelHint = trText("默认子代理使用的模型；留空跟随默认模型。")
							modelLabel = trText("默认子代理模型")
						}
						formFieldColumn(c, trText("模型"), modelHint, func() {
							sel := components.NativeSelect(c, &st.model,
								modelSelectOptions(a.model.models, st.model, trText("跟随默认模型")))
							sel.Trigger.Label(modelLabel).Width(260)
						})
					})
				})

				formDialogCard(c, trText("权限"),
					trText("工具白名单默认全选，取消勾选即可移除；仍受设置页「工具」全局开关限制。MCP 工具由下方 MCP 服务器选择控制。"), func() {
						ui.Column(c).FillWidth().Gap(space6).Children(func() {
							subagentPermissionHeader(c, trText("工具白名单"), subagentSelectSummary(st.tools), nil, "")
							subagentChoiceChips(c, st.tools)
							if subagentChoicesHaveStale(st.tools) {
								components.Text(c, trText("标有「未配置」的工具已失效，取消勾选即可移除。")).
									FontSize(fontCaption).TextColor(c.Theme().Warning)
							}
						})
						formDialogDivider(c)

						ui.Column(c).FillWidth().Gap(space6).Children(func() {
							subagentPermissionHeader(c, trText("MCP 服务器"), subagentSelectSummary(st.mcpServers), nil, "")
							if len(st.mcpServers) == 0 {
								components.Text(c, trText("当前没有配置 MCP 服务器，请先在「工具」页添加。")).
									FontSize(fontCaption).TextColor(c.Theme().TextMuted)
								return
							}
							subagentChoiceChips(c, st.mcpServers)
							if subagentChoicesHaveStale(st.mcpServers) {
								components.Text(c, trText("标有「未配置」的 MCP 服务器已失效，取消勾选即可移除。")).
									FontSize(fontCaption).TextColor(c.Theme().Warning)
							}
						})
					})

				promptCaption := trText("必填：请明确描述该子代理的职责与输出要求。")
				promptPlaceholder := trText("子代理的系统提示与行为指令")
				if st.isDefault {
					promptCaption = trText("已填入内置通用子代理提示，可直接修改；清空保存将恢复内置提示，运行时会补充工作目录、人格设定与工具/技能说明。")
					promptPlaceholder = trText("默认子代理的系统提示与行为指令")
				}
				formDialogCard(c, trText("系统提示"), promptCaption, func() {
					components.TextBox(c, &st.prompt, components.TextBoxOptions{Multiline: true}).
						Placeholder(promptPlaceholder).
						Height(160).Grow(1)
				})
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
	isDefault := st.isDefault
	name := strings.TrimSpace(st.originalName)
	if isDefault {
		name = backend.DefaultSubagentName
	} else if st.isNew {
		name = strings.TrimSpace(st.name)
		if name == "" {
			st.err = trText("名称不能为空")
			return
		}
		if !backend.ValidSubagentName(name) {
			st.err = trText("名称非法：仅允许小写字母、数字与连字符，长度 1-64")
			return
		}
		if name == backend.DefaultSubagentName {
			st.err = trText("名称 default 为内置默认子代理保留，请换一个名称")
			return
		}
		for _, d := range a.snapshots.subagents {
			if d.Name == name {
				st.err = trText("已存在同名子代理：") + name + trText("（请直接编辑，或换一个名称）")
				return
			}
		}
	}
	model := strings.TrimSpace(st.model)
	prompt := strings.TrimSpace(st.prompt)
	if model != "" && !modelUsable(a.model.models, model) {
		if isDefault {
			st.err = trText("默认子代理模型不存在或已停用，请重新选择")
		} else {
			st.err = trText("子代理模型不存在或已停用，请重新选择，或改为跟随默认模型")
		}
		return
	}
	if !isDefault && prompt == "" {
		st.err = trText("请填写系统提示：自定义子代理必须明确描述职责与行为")
		return
	}
	tools := subagentChoiceValues(st.tools)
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
		Name:        name,
		Description: strings.TrimSpace(st.description),
		Model:       model,
		MaxTurns:    maxTurns,
		Tools:       tools,
		Prompt:      prompt,
		MCPServers:  subagentChoiceValues(st.mcpServers),
	}
	gen := st.gen.value()
	saveSeq := st.saveSeq.next()
	st.saving = true
	st.err = ""
	a.beginSubagentBusy()
	var err error
	runAsync(a, "ui.subagentSave", func() {
		if isDefault {
			err = a.backend.SaveDefaultSubagent(def)
			return
		}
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
		if isDefault {
			a.snapshots.defaultSubagent = cloneSubagentView(def)
			a.model.subagentModel = model
			a.showNotice(trText("已保存默认子代理"), true)
			a.pollSnapshotsAsync()
			return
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
