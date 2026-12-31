package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// modelPanelIntent 收集本帧渲染期间触发的模型面板动作，渲染结束后统一执行：
// 立即模式 UI 遍历草稿切片时不能就地增删元素，推迟到渲染结束再改更安全。
type modelPanelIntent struct {
	addProvider      string // 待添加的 Provider 模板 kind（空 = 无）
	addModel         string // 待添加模型行的 Provider id（空 = 无）
	removeModel      int    // 待删除模型行下标（-1 = 无）
	setCurrent       int    // 待设为默认模型的行下标（-1 = 无）
	addFallback      bool
	removeFallback   int // -1 = 无
	moveFallbackUp   int // -1 = 无
	moveFallbackDown int // -1 = 无
}

// newModelPanelIntent 返回初始化为「无动作」的意图集合（索引字段为 -1）。
func newModelPanelIntent() *modelPanelIntent {
	return &modelPanelIntent{removeModel: -1, setCurrent: -1, removeFallback: -1, moveFallbackUp: -1, moveFallbackDown: -1}
}

// modelsPanel 渲染「模型与服务商」设置面板：Provider 卡片（共享连接参数 + 模型行）
// 与高级路由折叠区；渲染结束后统一应用本帧收集到的动作。
func (a *chatApp) modelsPanel(c *ui.Context) {
	intent := newModelPanelIntent()
	a.ensureModelRowIDs()
	health := make(map[string]backend.ModelHealthInfo, len(a.snapshots.modelHealth))
	for _, h := range a.snapshots.modelHealth {
		health[h.Name] = h
	}
	addOptions := providerAddOptionsFor(a.settings.draft.providers)
	validAddKind := false
	for _, o := range addOptions {
		if o.Value == a.settings.newProviderKind {
			validAddKind = true
			break
		}
	}
	if !validAddKind {
		a.settings.newProviderKind = addOptions[0].Value
	}
	settingsCard(c, func() {
		a.modelsPanelHeader(c, intent, addOptions)
		for pi := range a.settings.draft.providers {
			a.providerCard(c, pi, intent, health)
		}
		if len(a.settings.draft.providers) == 0 {
			components.Text(c, trText("尚未添加 Provider：在上方选择服务商后点击「+ 添加 Provider」。")).
				FontSize(fontCaption).TextColor(c.Theme().TextMuted)
		} else if len(a.settings.draft.models) == 0 {
			components.Text(c, trText("配置步骤：① 点「+ 添加模型」 ② 填模型 ID ③ 点「测试连接」确认连通 ④ 点「保存」后「开始对话」")).
				FontSize(fontCaption).TextColor(c.Theme().TextMuted)
		}
		a.modelsPanelRouting(c, intent)
		a.modelsPanelActions(c)
	})
	a.applyModelPanelIntent(intent)
}

// modelsPanelHeader 渲染模型面板标题行：数量、Provider 模板选择与添加按钮，以及说明文案。
func (a *chatApp) modelsPanelHeader(c *ui.Context, intent *modelPanelIntent, addOptions []components.NativeSelectOption[string]) {
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, fmt.Sprintf(trText("模型（%d）"), len(a.settings.draft.models))).FontSize(fontBody).Bold().Grow(1)
		sel := components.NativeSelect(c, &a.settings.newProviderKind, addOptions)
		sel.Trigger.Label(trText("选择要添加的 Provider")).Width(180)
		if btn := components.Button(c, trText("+ 添加 Provider"), components.ButtonOutline); btn.Clicked() {
			intent.addProvider = a.settings.newProviderKind
		}
	})
	components.Text(c, trText("按 Provider 归类：每个 Provider 填一次地址、密钥与协议；其余参数留空使用默认值。")).
		FontSize(fontCaption).TextColor(t.TextMuted)
	components.Text(c, trText("模型名称是输入区下拉和路由里显示的名字；模型 ID 是请求里发给服务商的 model 参数。新会话默认使用带「● 默认模型」标记的那个。")).
		FontSize(fontCaption).TextColor(t.TextMuted)
}

// providerCard 渲染单个 Provider 卡：共享连接参数（高级连接默认折叠）、模型行与添加入口。
func (a *chatApp) providerCard(c *ui.Context, pi int, intent *modelPanelIntent, health map[string]backend.ModelHealthInfo) {
	t := c.Theme()
	p := &a.settings.draft.providers[pi]
	pid := p.id
	rowIdxs := make([]int, 0)
	for i := range a.settings.draft.models {
		if a.settings.draft.models[i].provider == pid {
			rowIdxs = append(rowIdxs, i)
		}
	}
	ui.Box(c).Key("provider-"+pid).FillWidth().Padding(space12, space14).Radius(radiusMD).Border(1, t.Border).Gap(space8).Children(func() {
		// Provider 标题与添加模型。
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, providerDisplayLabel(p.label)).FontSize(fontBody).Bold()
			components.Text(c, fmt.Sprintf(trText("· %d 个模型"), len(rowIdxs))).FontSize(fontCaption).TextColor(t.TextMuted).Grow(1)
			if btn := components.Button(c, trText("+ 添加模型"), components.ButtonOutline); btn.Clicked() {
				intent.addModel = pid
			}
		})
		// Provider 级连接参数：同一 Provider 下的所有模型共享。
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("地址")).FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
			components.TextBox(c, &p.baseURL, components.TextBoxOptions{}).
				Placeholder(trText("API Base URL，如 https://api.openai.com/v1")).Grow(1).MinWidth(220)
			components.Text(c, trText("密钥")).FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
			components.TextBox(c, &p.apiKey, components.TextBoxOptions{}).
				Placeholder(trText("该 Provider 的 API Key")).Password().Grow(1).MinWidth(170)
		})
		// 高级连接摘要与折叠开关。
		connOpen := a.settings.providerAdvanced[pid]
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("高级连接：")+providerAdvancedSummary(*p)).
				FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).MinWidth(0)
			toggleLabel := trText("高级连接")
			if connOpen {
				toggleLabel = trText("收起高级连接")
			}
			if btn := components.Button(c, toggleLabel, components.ButtonGhost); btn.Clicked() {
				if a.settings.providerAdvanced == nil {
					a.settings.providerAdvanced = make(map[string]bool)
				}
				a.settings.providerAdvanced[pid] = !connOpen
			}
		})
		if connOpen {
			a.providerAdvancedFields(c, p)
		}

		if len(rowIdxs) == 0 {
			components.Text(c, trText("暂无模型，点击「+ 添加模型」创建。")).FontSize(fontCaption).TextColor(t.TextMuted)
		}
		for _, i := range rowIdxs {
			a.modelRowCard(c, i, intent, health)
		}
	})
}

// providerAdvancedFields 渲染 Provider 的折叠高级连接参数：协议、Azure 版本、超时、代理、
// 自定义请求头与额外请求体。
func (a *chatApp) providerAdvancedFields(c *ui.Context, p *providerDraft) {
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("协议")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		sel := components.NativeSelect(c, &p.apiKind, apiKindOptions)
		sel.Trigger.Label(trText("API 协议 ") + providerDisplayLabel(p.label)).Width(200)
		components.Text(c, trText("Azure 版本")).FontSize(fontCaption).TextColor(t.TextMuted).Width(72)
		components.TextBox(c, &p.apiVersion, components.TextBoxOptions{}).Placeholder("2024-06-01").Width(110)
		components.Text(c, trText("超时(秒)")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &p.timeoutSeconds, components.TextBoxOptions{}).Placeholder(trText("默认")).Width(72)
	})
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("代理")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &p.proxyURL, components.TextBoxOptions{}).Placeholder("http://127.0.0.1:7890").Grow(1).MinWidth(220)
	})
	components.Text(c, trText("自定义请求头（每行 Key: Value）")).FontSize(fontCaption).TextColor(t.TextMuted)
	components.TextBox(c, &p.headers, components.TextBoxOptions{Multiline: true}).
		Placeholder("Authorization: Bearer ...").FillWidth().Height(48)
	components.Text(c, trText("额外请求体（JSON 对象）")).FontSize(fontCaption).TextColor(t.TextMuted)
	components.TextBox(c, &p.extraBody, components.TextBoxOptions{Multiline: true}).
		Placeholder(`{"chat_template_kwargs": {"enable_thinking": false}}`).FillWidth().Height(48)
}

// modelRowCard 渲染一行模型：名称/模型 ID、行操作、连接测试与拉取结果、
// 高级参数摘要与折叠区（默认折叠）。
func (a *chatApp) modelRowCard(c *ui.Context, i int, intent *modelPanelIntent, health map[string]backend.ModelHealthInfo) {
	t := c.Theme()
	r := &a.settings.draft.models[i]
	rowID := r.id
	advancedOpen := a.settings.modelAdvanced[rowID]
	h, hasHealth := health[r.name]
	// 按稳定行 ID 绑定 key：排序/复制/删除行后输入框焦点与内部状态不错位。
	ui.Box(c.Key(r.id)).FillWidth().Padding(space10, space12).Radius(radiusSM).Border(1, t.Border).Gap(space6).Children(func() {
		// 模型名称与模型 ID：全部由用户手填，不做预设自动填充。
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("模型名称")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
			components.TextBox(c, &r.name, components.TextBoxOptions{}).
				Placeholder(trText("显示名称（下拉/路由中显示）")).Width(190)
			components.Text(c, trText("模型 ID")).FontSize(fontCaption).TextColor(t.TextMuted).Width(54)
			components.TextBox(c, &r.modelID, components.TextBoxOptions{}).
				Placeholder(trText("API 的 model 参数")).Grow(1).MinWidth(190)
		})
		// 行操作：设为默认、删除。
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if r.current {
				components.Text(c, trText("● 默认模型")).FontSize(fontCaption).TextColor(t.Accent)
			} else if btn := components.Button(c, trText("设为默认"), components.ButtonGhost).
				Disabled(strings.TrimSpace(r.name) == ""); btn.Clicked() {
				intent.setCurrent = i
			}
			if btn := components.Button(c, trText("删除"), components.ButtonGhost); btn.Clicked() {
				intent.removeModel = i
			}
		})
		// 测试连接与拉取模型列表（拉取到 ID 后可点击填入模型 ID）。
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, trText("测试连接"), components.ButtonOutline); btn.Clicked() {
				a.testModelRow(i)
			}
			if btn := components.Button(c, trText("拉取模型"), components.ButtonOutline); btn.Clicked() {
				a.fetchModelsRow(i)
			}
			if status := a.settings.modelTest[rowID]; status != "" {
				components.Text(c, status).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
			}
			if hasHealth && h.Unavailable {
				components.Badge(c, fmt.Sprintf(trText("暂不可用（%d 次失败）"), h.Failures), components.BadgeOptions{Tone: components.BadgeDanger})
				if h.LastError != "" {
					components.Text(c, h.LastError).FontSize(fontCaption).TextColor(t.Danger).SingleLine().Ellipsis("…")
				}
			}
		})
		if fetched := a.settings.modelFetch[rowID]; len(fetched) > 0 {
			ui.Row(c).FillWidth().Wrap().Gap(space4).AlignItems(ui.Center).Children(func() {
				components.Text(c, trText("拉取结果：")).FontSize(fontCaption).TextColor(t.TextMuted)
				limit := len(fetched)
				if limit > 16 {
					limit = 16
				}
				for _, id := range fetched[:limit] {
					id := id
					if btn := components.Button(c, id, components.ButtonGhost); btn.Clicked() {
						r.modelID = id
						delete(a.settings.modelFetch, rowID)
					}
				}
				if len(fetched) > limit {
					components.Text(c, fmt.Sprintf(trText("…共 %d 个"), len(fetched))).FontSize(fontCaption).TextColor(t.TextMuted)
				}
			})
		}
		// 模型高级参数摘要与折叠开关。
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("高级参数：")+modelAdvancedSummary(*r)).
				FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).MinWidth(0)
			toggleLabel := trText("高级参数")
			if advancedOpen {
				toggleLabel = trText("收起高级参数")
			}
			if btn := components.Button(c, toggleLabel, components.ButtonGhost); btn.Clicked() {
				if a.settings.modelAdvanced == nil {
					a.settings.modelAdvanced = make(map[uint64]bool)
				}
				a.settings.modelAdvanced[rowID] = !advancedOpen
			}
		})
		if advancedOpen {
			a.modelAdvancedFields(c, r)
		}
	})
}

// modelAdvancedFields 渲染模型行展开的高级参数：采样、输出、上下文与能力开关。
func (a *chatApp) modelAdvancedFields(c *ui.Context, r *modelDraftRow) {
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("温度")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &r.temperature, components.TextBoxOptions{}).Placeholder(trText("默认")).Width(72)
		components.Text(c, "Top P").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &r.topP, components.TextBoxOptions{}).Placeholder(trText("默认")).Width(72)
		components.Text(c, trText("最大 tokens")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &r.maxTokens, components.TextBoxOptions{}).Placeholder(trText("默认 8192")).Width(96)
		components.Text(c, trText("种子")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &r.seed, components.TextBoxOptions{}).Placeholder(trText("默认")).Width(76)
	})
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("频率惩罚")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &r.frequencyPenalty, components.TextBoxOptions{}).Placeholder(trText("默认")).Width(72)
		components.Text(c, trText("存在惩罚")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &r.presencePenalty, components.TextBoxOptions{}).Placeholder(trText("默认")).Width(72)
		components.Text(c, trText("思考")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		sel := components.NativeSelect(c, &r.reasoningEffort, reasoningEffortOptions())
		sel.Trigger.Label(trText("思考强度 ") + r.name).Width(156)
	})
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("上下文窗口")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &r.contextWindow, components.TextBoxOptions{}).Placeholder(trText("默认")).Width(96)
		components.Text(c, trText("并发上限")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &r.maxConcurrency, components.TextBoxOptions{}).Placeholder(trText("不限")).Width(72)
	})
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("能力")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.Switch(c, &r.vision, trText("支持图片输入"), components.SwitchOptions{HideLabel: true, Compact: true})
		components.Text(c, trText("视觉输入")).FontSize(fontCaption).TextColor(t.TextMuted)
		components.Switch(c, &r.supportsTools, trText("支持工具调用"), components.SwitchOptions{HideLabel: true, Compact: true})
		components.Text(c, trText("工具调用")).FontSize(fontCaption).TextColor(t.TextMuted)
		components.Switch(c, &r.streamEnabled, trText("启用流式输出"), components.SwitchOptions{HideLabel: true, Compact: true})
		components.Text(c, trText("流式输出")).FontSize(fontCaption).TextColor(t.TextMuted)
	})
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("停止词")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &r.stop, components.TextBoxOptions{}).Placeholder(trText("逗号分隔")).Width(160)
	})
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("响应格式")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		sel := components.NativeSelect(c, &r.responseFormat, responseFormatOptions())
		sel.Trigger.Label(trText("响应格式 ") + r.name).Width(130)
		components.Text(c, trText("工具选择")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		sel2 := components.NativeSelect(c, &r.toolChoice, toolChoiceOptions())
		sel2.Trigger.Label(trText("工具选择 ") + r.name).Width(120)
		components.Text(c, trText("推理预算")).FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
		components.TextBox(c, &r.reasoningBudget, components.TextBoxOptions{}).Placeholder("tokens").Width(90)
	})
}

// modelsPanelRouting 渲染高级路由折叠区：辅助模型与回退链（默认收起，
// 默认子代理模型在子代理页的内置默认子代理卡片上配置）。
func (a *chatApp) modelsPanelRouting(c *ui.Context, intent *modelPanelIntent) {
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("高级路由（可选）：")+a.routingSummary()).
			FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).MinWidth(0)
		toggleLabel := trText("高级路由")
		if a.settings.routingOpen {
			toggleLabel = trText("收起高级路由")
		}
		if btn := components.Button(c, toggleLabel, components.ButtonGhost); btn.Clicked() {
			a.settings.routingOpen = !a.settings.routingOpen
		}
	})
	if !a.settings.routingOpen {
		return
	}
	routingOpts := a.routingModelOptions()
	components.Text(c, trText("辅助模型用于上下文压缩与摘要；回退链在当前模型调用失败时按顺序依次尝试；默认子代理模型在「子代理」页的默认子代理卡片中配置。")).
		FontSize(fontCaption).TextColor(t.TextMuted)
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("辅助模型")).FontSize(fontCaption).TextColor(t.TextMuted).Width(80)
		sel := components.NativeSelect(c, &a.settings.draft.utilityRow, routingOpts)
		sel.Trigger.Label(trText("辅助模型")).Width(220)
	})
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("回退链")).FontSize(fontCaption).TextColor(t.TextMuted).Width(80)
		components.Text(c, trText("默认模型调用失败时按下面的顺序逐个尝试")).
			FontSize(fontCaption).TextColor(t.TextMuted)
	})
	if len(a.settings.draft.fallbackRows) == 0 {
		components.Text(c, trText("未设置回退模型")).FontSize(fontCaption).TextColor(t.TextMuted)
	}
	for k, id := range a.settings.draft.fallbackRows {
		k, id := k, id
		name := a.routingRowName(id)
		if name == "" {
			name = trText("（已失效的模型）")
		}
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, fmt.Sprintf("%d. %s", k+1, name)).
				FontSize(fontCaption).Grow(1).MinWidth(0)
			if btn := components.Button(c, trText("上移"), components.ButtonGhost).Disabled(k == 0); btn.Clicked() {
				intent.moveFallbackUp = k
			}
			if btn := components.Button(c, trText("下移"), components.ButtonGhost).Disabled(k == len(a.settings.draft.fallbackRows)-1); btn.Clicked() {
				intent.moveFallbackDown = k
			}
			if btn := components.Button(c, trText("移除"), components.ButtonGhost); btn.Clicked() {
				intent.removeFallback = k
			}
		})
	}
	candidates := a.fallbackCandidateOptions()
	if len(candidates) == 0 {
		components.Text(c, trText("没有可添加为回退的模型：需要已填写模型名称、不是默认模型且未在回退链中。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		return
	}
	validPick := false
	for _, o := range candidates {
		if o.Value == a.settings.fallbackPick {
			validPick = true
			break
		}
	}
	if !validPick {
		a.settings.fallbackPick = candidates[0].Value
	}
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, trText("添加回退")).FontSize(fontCaption).TextColor(t.TextMuted).Width(80)
		sel := components.NativeSelect(c, &a.settings.fallbackPick, candidates)
		sel.Trigger.Label(trText("选择要添加的回退模型")).Width(200)
		if btn := components.Button(c, trText("+ 添加回退"), components.ButtonOutline); btn.Clicked() {
			intent.addFallback = true
		}
	})
}

// modelsPanelActions 渲染模型面板底部操作行：重置与保存。
func (a *chatApp) modelsPanelActions(c *ui.Context) {
	settingsActionRow(c, a.settings.status, a.settings.statusOK, func() {
		if btn := components.Button(c, trText("重置"), components.ButtonOutline); btn.Clicked() {
			cfg := a.backend.Config()
			a.settings.cfg = &cfg
			a.initCfgDraft(cfg)
			setStatus(&a.settings.status, &a.settings.statusOK, trText("已恢复为当前生效配置"), true)
		}
		saveLabel := trText("保存")
		if a.settings.modelSaving {
			saveLabel = trText("保存中…")
		}
		// 保存后直接回到对话：完成「配模型 → 测试连通 → 开始对话」的引导闭环。
		if len(a.settings.draft.models) > 0 {
			if btn := components.Button(c, trText("开始对话"), components.ButtonOutline); btn.Clicked() {
				a.leaveSettingsForChat()
			}
		}
		if btn := components.Button(c, saveLabel, components.ButtonPrimary); btn.Disabled(a.settings.modelSaving).Clicked() {
			a.saveConfig()
		}
	})
}

// leaveSettingsForChat 从设置回到对话页：还有未保存修改时先提示保存，避免静默丢弃草稿。
func (a *chatApp) leaveSettingsForChat() {
	if a.settingsDirty() {
		a.showNotice(trText("还有未保存的修改，请先保存或重置后再开始对话"), false)
		return
	}
	a.settings.open = false
	a.setNav("chat")
}

// applyModelPanelIntent 执行本帧收集到的模型面板动作（渲染结束后统一调用）。
func (a *chatApp) applyModelPanelIntent(intent *modelPanelIntent) {
	if intent.removeModel >= 0 {
		a.removeModelRow(intent.removeModel)
	} else if intent.setCurrent >= 0 {
		a.setCurrentRow(intent.setCurrent)
	}
	if intent.addProvider != "" {
		a.addProvider(intent.addProvider)
	}
	if intent.addModel != "" {
		a.addModelRow(intent.addModel)
	}
	if intent.removeFallback >= 0 {
		a.removeFallbackRow(intent.removeFallback)
	} else if intent.moveFallbackUp >= 0 {
		a.moveFallbackRow(intent.moveFallbackUp, -1)
	} else if intent.moveFallbackDown >= 0 {
		a.moveFallbackRow(intent.moveFallbackDown, 1)
	} else if intent.addFallback {
		a.addFallbackRow(a.settings.fallbackPick)
	}
}

// testModelRow 异步测试某行模型配置（使用当前未保存草稿）。
// 结果按稳定行 ID + 请求序号回写：行被移动/删除或更新请求已发出时旧结果丢弃。
func (a *chatApp) testModelRow(i int) {
	a.ensureModelRowIDs()
	rows := a.settings.draft.models
	if i < 0 || i >= len(rows) {
		return
	}
	rowID := rows[i].id
	seq := a.beginModelAction(rowID)
	p := a.findProvider(rows[i].provider)
	if p == nil {
		a.settings.modelTest[rowID] = trText("配置无效：未归属有效的 Provider")
		return
	}
	entry, reason := buildModelEntryFromRow(rows[i], *p)
	if reason != "" {
		a.settings.modelTest[rowID] = trText("配置无效：") + reason
		return
	}
	a.settings.modelTest[rowID] = trText("测试中…")
	var err error
	runAsync(a, "ui.testModel", func() {
		err = a.backend.TestModel(entry)
	}, func() {
		status := trText("连接正常")
		if err != nil {
			status = trText("连接失败：") + trErr(err)
		}
		a.applyModelTestResult(rowID, seq, status)
	})
}

// fetchModelsRow 异步拉取该行所属 Provider 端点的模型列表，供点击选择模型 ID。
func (a *chatApp) fetchModelsRow(i int) {
	a.ensureModelRowIDs()
	rows := a.settings.draft.models
	if i < 0 || i >= len(rows) {
		return
	}
	rowID := rows[i].id
	seq := a.beginModelAction(rowID)
	delete(a.settings.modelFetch, rowID)
	p := a.findProvider(rows[i].provider)
	if p == nil {
		a.settings.modelTest[rowID] = trText("配置无效：未归属有效的 Provider")
		return
	}
	entry, reason := buildModelEntryFromRow(rows[i], *p)
	if reason != "" {
		a.settings.modelTest[rowID] = trText("配置无效：") + reason
		return
	}
	a.settings.modelTest[rowID] = trText("拉取中…")
	var ids []string
	var err error
	runAsync(a, "ui.fetchModels", func() {
		ids, err = a.backend.FetchModelList(entry)
	}, func() {
		status := fmt.Sprintf(trText("已拉取 %d 个模型"), len(ids))
		if err != nil {
			a.applyModelTestResult(rowID, seq, trText("拉取失败：")+trErr(err))
			return
		}
		if len(ids) == 0 {
			a.applyModelTestResult(rowID, seq, trText("端点返回空模型列表"))
			return
		}
		a.applyModelFetchResult(rowID, seq, ids, status)
	})
}

// parseOptionalFloat 等参数校验的区间与后端 backend/config/models.go
// normalizeModels 保持一致：前端即时给出行内错误，后端保存时再次兜底。
func (a *chatApp) saveConfig() {
	if a.settings.modelSaving {
		return
	}
	a.settings.cfg = nil // 保存必然改配置：快照缓存失效
	models, reason := a.buildModelEntries()
	if reason != "" {
		setStatus(&a.settings.status, &a.settings.statusOK, trText("保存失败：")+reason, false)
		return
	}
	wantActive := a.currentDraftName()
	utility := a.routingRowName(a.settings.draft.utilityRow)
	// 默认子代理模型改在子代理页配置；保存模型/路由时原样保留已保存值，
	// 若本次删掉了该模型则清空，避免后端校验失败。
	subagent := strings.TrimSpace(a.model.subagentModel)
	if subagent != "" && !modelUsable(models, subagent) {
		subagent = ""
	}
	fallbacks := a.fallbackRowNames()

	a.settings.modelSaving = true
	var saveErr error
	var after backend.ConfigInfo
	runAsync(a, "ui.saveModels", func() {
		// 模型与路由一次原子保存：不会出现模型已落盘而路由保存失败的半截状态；
		// keychain 与磁盘写均在后台执行，不在 UI 主线程卡窗口。
		saveErr = a.backend.SaveModelsAndRouting(models, wantActive, utility, subagent, fallbacks)
		if saveErr == nil {
			after = a.backend.Config()
		}
	}, func() {
		a.settings.modelSaving = false
		if saveErr != nil {
			setStatus(&a.settings.status, &a.settings.statusOK, trText("保存失败：")+trErr(saveErr), false)
			a.refreshCfgPanel("models")
			return
		}
		matched := after.ActiveModel == wantActive && len(after.Models) == len(models)
		if matched {
			useKeychain := after.KeychainKind != ""
			for i := range models {
				want := models[i]
				if useKeychain {
					if strings.TrimSpace(want.APIKey) != "" {
						want.Keychain = true
					} else if want.Keychain {
						want.APIKey = after.Models[i].APIKey
					}
				}
				if !sameModelEntry(after.Models[i], want) {
					matched = false
					break
				}
			}
		}
		if !matched {
			setStatus(&a.settings.status, &a.settings.statusOK, trText("保存未生效：请检查配置文件是否可写"), false)
		} else {
			setStatus(&a.settings.status, &a.settings.statusOK, trText("已保存，下一回合生效；可点「测试连接」确认连通后「开始对话」"), true)
		}
		a.syncConfigNow()
		a.refreshCfgPanel("models")
	})
}
