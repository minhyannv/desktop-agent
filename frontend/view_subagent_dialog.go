package frontend

// 子代理编辑弹窗：新建/编辑表单渲染、权限（工具/MCP/技能）选择与保存、删除流程。

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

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
	toolsC := subagentToolCandidates(a.snapshots.subagentTools)
	mcpsC := subagentMCPCandidates(a.snapshots.mcps)
	skillsC := subagentSkillCandidates(a.snapshots.skills)
	toolOn := subagentToolEnabledMap(a.snapshots.subagentTools, a.snapshots.tools)
	mcpOn := subagentMCPEnabledMap(a.snapshots.mcps)
	skillOn := subagentSkillEnabledMap(a.snapshots.skills)
	st := subagentEditState{
		open:       true,
		isNew:      isNew,
		gen:        oldGen,
		choiceSig:  subagentChoiceSig(toolsC, mcpsC, skillsC, toolOn, mcpOn, skillOn),
		tools:      buildSubagentChoices(toolsC, toolOn, nil),
		mcpServers: buildSubagentChoices(mcpsC, mcpOn, nil),
		skills:     buildSubagentChoices(skillsC, skillOn, nil),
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
		st.tools = buildSubagentChoices(toolsC, toolOn, d.Tools)
		st.mcpServers = buildSubagentChoices(mcpsC, mcpOn, d.MCPServers)
		st.skills = buildSubagentChoices(skillsC, skillOn, d.Skills)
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
			if list[i].Disabled {
				components.Badge(c, label+trText("（已停用）"), components.BadgeOptions{Tone: components.BadgeWarning})
				continue
			}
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

// subagentSelectSummary 生成权限分组右侧的一行摘要（已选/候选项总数）。
func subagentSelectSummary(list []subagentChoice) string {
	if n := subagentSelectedCount(list); n > 0 {
		return fmt.Sprintf(trText("已选 %d / %d"), n, len(list))
	}
	if len(list) > 0 {
		return fmt.Sprintf(trText("未选择（共 %d 项）"), len(list))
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
							trText("子代理最多执行的 LLM 轮次（1-100，默认 30）"), func() {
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
					trText("默认不勾选，按需开启；仍受设置页「工具」「技能」全局开关限制。MCP 工具由下方服务器选择控制。"), func() {
						ui.Column(c).FillWidth().Gap(space6).Children(func() {
							subagentPermissionHeader(c, trText("可用工具"), subagentSelectSummary(st.tools), nil, "")
							subagentChoiceChips(c, st.tools)
							if subagentChoicesHaveStale(st.tools) {
								components.Text(c, trText("标有「未配置」的工具已失效，取消勾选即可移除。")).
									FontSize(fontCaption).TextColor(c.Theme().Warning)
							}
						})
						formDialogDivider(c)

						ui.Column(c).FillWidth().Gap(space6).Children(func() {
							subagentPermissionHeader(c, trText("可用技能"), subagentSelectSummary(st.skills), nil, "")
							if len(st.skills) == 0 {
								components.Text(c, trText("当前没有可用技能，请先在「技能」页创建。")).
									FontSize(fontCaption).TextColor(c.Theme().TextMuted)
								return
							}
							subagentChoiceChips(c, st.skills)
							if subagentChoicesHaveStale(st.skills) {
								components.Text(c, trText("标有「未配置」的技能已失效，取消勾选即可移除。")).
									FontSize(fontCaption).TextColor(c.Theme().Warning)
							}
						})
						formDialogDivider(c)

						ui.Column(c).FillWidth().Gap(space6).Children(func() {
							subagentPermissionHeader(c, trText("可用 MCP 服务器"), subagentSelectSummary(st.mcpServers), nil, "")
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
					promptCaption = trText("已填入内置通用子代理提示，可直接修改；清空保存将恢复内置提示，运行时会补充工作目录与可用技能说明。")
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
	description := strings.TrimSpace(st.description)
	if utf8.RuneCountInString(description) > backend.MaxSubagentDescRunes {
		st.err = fmt.Sprintf(trText("描述不能超过 %d 字"), backend.MaxSubagentDescRunes)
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
		Description: description,
		Model:       model,
		MaxTurns:    maxTurns,
		Tools:       tools,
		Prompt:      prompt,
		MCPServers:  subagentChoiceValues(st.mcpServers),
		Skills:      subagentChoiceValues(st.skills),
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
				a.subagentEdit.err = trText("保存失败：") + trErr(err)
			} else {
				a.showNotice(trText("保存子代理失败：")+trErr(err), false)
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
			a.showNotice(trText("删除子代理失败：")+trErr(err), false)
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
