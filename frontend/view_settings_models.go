package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

func (a *chatApp) modelsPanel(c *ui.Context) {
	t := c.Theme()
	pendingAdd, pendingRemove, pendingCurrent := false, -1, -1
	pendingCopy, pendingUp, pendingDown := -1, -1, -1
	health := make(map[string]backend.ModelHealthInfo, len(a.snapshots.modelHealth))
	for _, h := range a.snapshots.modelHealth {
		health[h.Name] = h
	}
	a.ensureModelRowIDs()

	settingsCard(c, func() {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, fmt.Sprintf("模型（%d）", len(a.settings.draft.models))).FontSize(fontBody).Bold().Grow(1)
			if btn := components.Button(c, "+ 添加模型", components.ButtonOutline); btn.Clicked() {
				pendingAdd = true
			}
		})
		components.Text(c, "支持 OpenAI Chat Completions / Responses API、Azure OpenAI 与 Anthropic 原生协议；留空项使用默认值。").
			FontSize(fontCaption).TextColor(t.TextMuted)

		for i := range a.settings.draft.models {
			i := i
			r := &a.settings.draft.models[i]
			rowID := r.id
			advancedOpen := a.settings.modelAdvanced[rowID]
			h, hasHealth := health[r.name]
			// 按稳定行 ID 绑定 key：排序/复制/删除行后输入框焦点与内部状态不错位。
			ui.Box(c.Key(r.id)).FillWidth().Padding(space12, space14).Radius(radiusMD).Border(1, t.Border).Gap(space6).Children(func() {
				// 预设与行操作。
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					components.Text(c, "预设").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					sel := components.NativeSelect(c, &r.preset, modelPresetOptions)
					sel.Trigger.Label("模型预设 " + r.name).Width(230)
					if sel.Changed() {
						applyModelPreset(r)
					}
					if r.current {
						components.Text(c, "● 当前模型").FontSize(fontCaption).TextColor(t.Accent)
					} else if btn := components.Button(c, "设为当前", components.ButtonGhost).
						Disabled(strings.TrimSpace(r.name) == "" || r.disabled); btn.Clicked() {
						pendingCurrent = i
					}
					components.Text(c, "停用").FontSize(fontCaption).TextColor(t.TextMuted)
					components.Switch(c, &r.disabled, "停用模型 "+r.name, components.SwitchOptions{HideLabel: true, Compact: true})
					if btn := components.Button(c, "复制", components.ButtonGhost); btn.Clicked() {
						pendingCopy = i
					}
					if btn := components.Button(c, "上移", components.ButtonGhost).Disabled(i == 0); btn.Clicked() {
						pendingUp = i
					}
					if btn := components.Button(c, "下移", components.ButtonGhost).Disabled(i == len(a.settings.draft.models)-1); btn.Clicked() {
						pendingDown = i
					}
					if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
						pendingRemove = i
					}
				})
				// 连接信息：显示名 / API 模型 ID / 地址 / 密钥。
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					components.Text(c, "名称").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.name, components.TextBoxOptions{}).
						Placeholder("显示名/引用键").Width(150)
					components.Text(c, "模型 ID").FontSize(fontCaption).TextColor(t.TextMuted).Width(50)
					components.TextBox(c, &r.modelID, components.TextBoxOptions{}).
						Placeholder("发给 API 的 model").Width(170)
					components.Text(c, "地址").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.baseURL, components.TextBoxOptions{}).
						Placeholder("留空默认 OpenAI 官方地址").Grow(1).MinWidth(180)
					components.Text(c, "密钥").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.apiKey, components.TextBoxOptions{}).
						Placeholder("该模型的 API Key").Password().Grow(1).MinWidth(160)
				})
				// 测试连接与拉取模型列表。
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					if btn := components.Button(c, "测试连接", components.ButtonOutline); btn.Clicked() {
						a.testModelRow(i)
					}
					if btn := components.Button(c, "拉取模型", components.ButtonOutline); btn.Clicked() {
						a.fetchModelsRow(i)
					}
					if status := a.settings.modelTest[rowID]; status != "" {
						components.Text(c, status).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
					}
					if hasHealth && h.Unavailable {
						components.Badge(c, fmt.Sprintf("暂不可用（%d 次失败）", h.Failures), components.BadgeOptions{Tone: components.BadgeDanger})
						if h.LastError != "" {
							components.Text(c, h.LastError).FontSize(fontCaption).TextColor(t.Danger).SingleLine().Ellipsis("…")
						}
					}
				})
				if fetched := a.settings.modelFetch[rowID]; len(fetched) > 0 {
					ui.Row(c).FillWidth().Wrap().Gap(space4).AlignItems(ui.Center).Children(func() {
						components.Text(c, "拉取结果：").FontSize(fontCaption).TextColor(t.TextMuted)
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
							components.Text(c, fmt.Sprintf("…共 %d 个", len(fetched))).FontSize(fontCaption).TextColor(t.TextMuted)
						}
					})
				}
				// 高级参数摘要与折叠开关。
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					components.Text(c, "高级参数："+modelAdvancedSummary(*r)).
						FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).MinWidth(0)
					toggleLabel := "高级参数"
					if advancedOpen {
						toggleLabel = "收起高级参数"
					}
					if btn := components.Button(c, toggleLabel, components.ButtonGhost); btn.Clicked() {
						if a.settings.modelAdvanced == nil {
							a.settings.modelAdvanced = make(map[uint64]bool)
						}
						a.settings.modelAdvanced[rowID] = !advancedOpen
					}
				})
				if advancedOpen {
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "温度").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.temperature, components.TextBoxOptions{}).Placeholder("默认").Width(72)
						components.Text(c, "Top P").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.topP, components.TextBoxOptions{}).Placeholder("默认").Width(72)
						components.Text(c, "最大 tokens").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.maxTokens, components.TextBoxOptions{}).Placeholder("默认 8192").Width(96)
						components.Text(c, "种子").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.seed, components.TextBoxOptions{}).Placeholder("默认").Width(76)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "频率惩罚").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.frequencyPenalty, components.TextBoxOptions{}).Placeholder("默认").Width(72)
						components.Text(c, "存在惩罚").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.presencePenalty, components.TextBoxOptions{}).Placeholder("默认").Width(72)
						components.Text(c, "思考").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						sel := components.NativeSelect(c, &r.reasoningEffort, reasoningEffortOptions)
						sel.Trigger.Label("思考强度 " + r.name).Width(156)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "上下文窗口").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.contextWindow, components.TextBoxOptions{}).Placeholder("默认").Width(96)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "能力").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.Switch(c, &r.vision, "支持图片输入", components.SwitchOptions{HideLabel: true, Compact: true})
						components.Text(c, "视觉输入").FontSize(fontCaption).TextColor(t.TextMuted)
						components.Switch(c, &r.supportsTools, "支持工具调用", components.SwitchOptions{HideLabel: true, Compact: true})
						components.Text(c, "工具调用").FontSize(fontCaption).TextColor(t.TextMuted)
						components.Switch(c, &r.streamEnabled, "启用流式输出", components.SwitchOptions{HideLabel: true, Compact: true})
						components.Text(c, "流式输出").FontSize(fontCaption).TextColor(t.TextMuted)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "协议").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						sel := components.NativeSelect(c, &r.apiKind, apiKindOptions)
						sel.Trigger.Label("API 协议 " + r.name).Width(200)
						components.Text(c, "Azure 版本").FontSize(fontCaption).TextColor(t.TextMuted).Width(72)
						components.TextBox(c, &r.apiVersion, components.TextBoxOptions{}).Placeholder("2024-06-01").Width(110)
						components.Text(c, "超时(秒)").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.timeoutSeconds, components.TextBoxOptions{}).Placeholder("默认").Width(72)
						components.Text(c, "并发上限").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.maxConcurrency, components.TextBoxOptions{}).Placeholder("不限").Width(72)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "代理").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.proxyURL, components.TextBoxOptions{}).Placeholder("http://127.0.0.1:7890").Grow(1).MinWidth(180)
						components.Text(c, "停止词").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.stop, components.TextBoxOptions{}).Placeholder("逗号分隔").Width(160)
					})
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, "响应格式").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						sel := components.NativeSelect(c, &r.responseFormat, responseFormatOptions)
						sel.Trigger.Label("响应格式 " + r.name).Width(130)
						components.Text(c, "工具选择").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						sel2 := components.NativeSelect(c, &r.toolChoice, toolChoiceOptions)
						sel2.Trigger.Label("工具选择 " + r.name).Width(120)
						components.Text(c, "推理预算").FontSize(fontCaption).TextColor(t.TextMuted).Width(64)
						components.TextBox(c, &r.reasoningBudget, components.TextBoxOptions{}).Placeholder("tokens").Width(90)
					})
					components.Text(c, "自定义请求头（每行 Key: Value）").FontSize(fontCaption).TextColor(t.TextMuted)
					components.TextBox(c, &r.headers, components.TextBoxOptions{Multiline: true}).
						Placeholder("Authorization: Bearer ...").FillWidth().Height(48)
					components.Text(c, "额外请求体（JSON 对象）").FontSize(fontCaption).TextColor(t.TextMuted)
					components.TextBox(c, &r.extraBody, components.TextBoxOptions{Multiline: true}).
						Placeholder(`{"chat_template_kwargs": {"enable_thinking": false}}`).FillWidth().Height(48)
				}
			})
		}

		// 模型路由与回退链。
		components.Text(c, "路由与回退").FontSize(fontSmall).Bold().Margin(space8, 0, 0, 0)
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "辅助模型").FontSize(fontCaption).TextColor(t.TextMuted).Width(80)
			components.TextBox(c, &a.settings.draft.utilityModel, components.TextBoxOptions{}).
				Placeholder("留空跟随当前模型（用于压缩/摘要）").Width(200)
			components.Text(c, "子代理模型").FontSize(fontCaption).TextColor(t.TextMuted).Width(80)
			components.TextBox(c, &a.settings.draft.subagentModel, components.TextBoxOptions{}).
				Placeholder("留空跟随当前模型").Width(200)
		})
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "回退链").FontSize(fontCaption).TextColor(t.TextMuted).Width(80)
			components.TextBox(c, &a.settings.draft.fallbackModels, components.TextBoxOptions{}).
				Placeholder("失败时依次尝试的模型名（逗号分隔）").Grow(1).MinWidth(260)
		})

		settingsActionRow(c, a.settings.status, a.settings.statusOK, func() {
			if btn := components.Button(c, "重置", components.ButtonOutline); btn.Clicked() {
				cfg := a.backend.Config()
				a.settings.cfg = &cfg
				a.initCfgDraft(cfg)
				setStatus(&a.settings.status, &a.settings.statusOK, "已恢复为当前生效配置", true)
			}
			saveLabel := "保存"
			if a.settings.modelSaving {
				saveLabel = "保存中…"
			}
			if btn := components.Button(c, saveLabel, components.ButtonPrimary); btn.Disabled(a.settings.modelSaving).Clicked() {
				a.saveConfig()
			}
		})
	})

	if pendingRemove >= 0 {
		a.removeModelRow(pendingRemove)
	} else if pendingCopy >= 0 {
		a.copyModelRow(pendingCopy)
	} else if pendingUp >= 0 {
		a.moveModelRow(pendingUp, -1)
	} else if pendingDown >= 0 {
		a.moveModelRow(pendingDown, 1)
	} else if pendingCurrent >= 0 {
		a.setCurrentRow(pendingCurrent)
	}
	if pendingAdd {
		a.addModelRow()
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
	entry, reason := buildModelEntryFromRow(rows[i])
	if reason != "" {
		a.settings.modelTest[rowID] = "配置无效：" + reason
		return
	}
	a.settings.modelTest[rowID] = "测试中…"
	var err error
	runAsync(a, "ui.testModel", func() {
		err = a.backend.TestModel(entry)
	}, func() {
		status := "连接正常"
		if err != nil {
			status = "连接失败：" + err.Error()
		}
		a.applyModelTestResult(rowID, seq, status)
	})
}

// fetchModelsRow 异步拉取某行端点的模型列表，供点击选择模型 ID。
func (a *chatApp) fetchModelsRow(i int) {
	a.ensureModelRowIDs()
	rows := a.settings.draft.models
	if i < 0 || i >= len(rows) {
		return
	}
	rowID := rows[i].id
	seq := a.beginModelAction(rowID)
	delete(a.settings.modelFetch, rowID)
	entry, reason := buildModelEntryFromRow(rows[i])
	if reason != "" {
		a.settings.modelTest[rowID] = "配置无效：" + reason
		return
	}
	a.settings.modelTest[rowID] = "拉取中…"
	var ids []string
	var err error
	runAsync(a, "ui.fetchModels", func() {
		ids, err = a.backend.FetchModelList(entry)
	}, func() {
		status := fmt.Sprintf("已拉取 %d 个模型", len(ids))
		if err != nil {
			a.applyModelTestResult(rowID, seq, "拉取失败："+err.Error())
			return
		}
		if len(ids) == 0 {
			a.applyModelTestResult(rowID, seq, "端点返回空模型列表")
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
		setStatus(&a.settings.status, &a.settings.statusOK, "保存失败："+reason, false)
		return
	}
	wantActive := a.currentDraftName()
	utility := strings.TrimSpace(a.settings.draft.utilityModel)
	subagent := strings.TrimSpace(a.settings.draft.subagentModel)
	fallbacks := append([]string(nil), splitListText(a.settings.draft.fallbackModels)...)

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
			setStatus(&a.settings.status, &a.settings.statusOK, "保存失败："+saveErr.Error(), false)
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
			setStatus(&a.settings.status, &a.settings.statusOK, "保存未生效：请检查配置文件是否可写", false)
		} else {
			setStatus(&a.settings.status, &a.settings.statusOK, "已保存并写入配置文件，下一回合完全生效", true)
		}
		a.syncConfigNow()
		a.refreshCfgPanel("models")
	})
}
