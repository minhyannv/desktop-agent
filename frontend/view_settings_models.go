package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// cfgDraft 是设置页「模型列表」的编辑草稿。
// 字段所见即所得：初始化带入当前值（含密钥，界面掩码显示），提交时空值即最终值。
type cfgDraft struct {
	models []modelDraftRow
}

// modelDraftRow 是一行模型编辑草稿。current 标记哪一行是当前选中模型，
// 跟着行走：即使把当前模型改名，保存时也能用新名字作为 active。
type modelDraftRow struct {
	name    string
	baseURL string
	apiKey  string
	current bool
}

// initModelDraft 从配置快照重建模型列表草稿（initCfgDraft 的 models 面板）。
func (a *chatApp) initModelDraft(cfg backend.ConfigInfo) {
	rows := make([]modelDraftRow, 0, len(cfg.Models))
	for _, m := range cfg.Models {
		rows = append(rows, modelDraftRow{
			name: m.Name, baseURL: m.BaseURL, apiKey: m.APIKey,
			current: m.Name == cfg.ActiveModel,
		})
	}
	if len(rows) == 0 { // 防御：配置被手工改坏时至少给一行可编辑
		rows = append(rows, modelDraftRow{name: cfg.ActiveModel, current: true})
	}
	if !hasCurrentRow(rows) {
		rows[0].current = true
	}
	a.settings.draft = cfgDraft{models: rows}
}

func hasCurrentRow(rows []modelDraftRow) bool {
	for _, r := range rows {
		if r.current {
			return true
		}
	}
	return false
}

// currentDraftName 返回草稿里被标记为当前的模型名（保存时的 active）。
func (a *chatApp) currentDraftName() string {
	for _, r := range a.settings.draft.models {
		if r.current {
			return r.name
		}
	}
	if len(a.settings.draft.models) > 0 {
		return a.settings.draft.models[0].name
	}
	return ""
}

// addModelRow 追加一行空模型草稿（名称由用户填写）。
func (a *chatApp) addModelRow() {
	a.settings.draft.models = append(a.settings.draft.models, modelDraftRow{})
}

// removeModelRow 删除一行；删掉当前行时把「当前」标记移到第一行。
func (a *chatApp) removeModelRow(i int) {
	if i < 0 || i >= len(a.settings.draft.models) {
		return
	}
	wasCurrent := a.settings.draft.models[i].current
	a.settings.draft.models = append(a.settings.draft.models[:i], a.settings.draft.models[i+1:]...)
	if wasCurrent && len(a.settings.draft.models) > 0 {
		a.settings.draft.models[0].current = true
	}
}

// setCurrentRow 把「当前」标记移到指定行。
// 名称未填的行不能作为当前模型：保存校验会拦，但标记先行会让用户
// 误以为设置成功（「● 当前模型」亮了），这里提前不给点。
func (a *chatApp) setCurrentRow(i int) {
	if i < 0 || i >= len(a.settings.draft.models) {
		return
	}
	if strings.TrimSpace(a.settings.draft.models[i].name) == "" {
		return
	}
	for j := range a.settings.draft.models {
		a.settings.draft.models[j].current = j == i
	}
}

// modelsPanel 渲染模型列表面板：逐行编辑（名称/地址/密钥）、设为当前、删除
// 与添加，以及保存/重置操作行与回执。
// 列表编辑动作延迟到面板渲染结束后执行，避免在遍历切片时增删元素。
func (a *chatApp) modelsPanel(c *ui.Context) {
	t := c.Theme()
	pendingAdd, pendingRemove, pendingCurrent := false, -1, -1

	settingsCard(c, func() {
		components.Text(c, fmt.Sprintf("可切换模型（%d）", len(a.settings.draft.models))).FontSize(fontBody).Bold()
		components.Text(c, "API 地址与密钥须为 OpenAI API 兼容格式").FontSize(fontCaption).TextColor(t.TextMuted)

		for i := range a.settings.draft.models {
			i := i
			r := &a.settings.draft.models[i]
			ui.Box(c).FillWidth().Padding(12, 14).Radius(10).Border(1, t.Border).Gap(6).Children(func() {
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					components.Text(c, "名称").FontSize(fontCaption).TextColor(t.TextMuted).Width(40)
					components.TextBox(c, &r.name, components.TextBoxOptions{}).
						Placeholder("模型 ID").Width(190)
					components.Text(c, "地址").FontSize(fontCaption).TextColor(t.TextMuted).Width(30)
					components.TextBox(c, &r.baseURL, components.TextBoxOptions{}).
						Placeholder("不填默认 OpenAI 官方地址").Grow(1).MinWidth(180)
					components.Text(c, "密钥").FontSize(fontCaption).TextColor(t.TextMuted).Width(30)
					components.TextBox(c, &r.apiKey, components.TextBoxOptions{}).
						Placeholder("该模型的 API Key").Password().Grow(1).MinWidth(180)
				})
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					if r.current {
						components.Text(c, "● 当前模型").FontSize(fontCaption).TextColor(t.Accent)
					} else if btn := components.Button(c, "设为当前", components.ButtonGhost).
						Disabled(strings.TrimSpace(r.name) == ""); btn.Clicked() {
						// 名称未填时禁用：current 标记先行会让用户误以为设置成功，
						// 实际保存时才被「模型名称不能为空」拦下。
						pendingCurrent = i
					}
					ui.Box(c).Grow(1)
					if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
						pendingRemove = i
					}
				})
			})
		}
		if btn := components.Button(c, "+ 添加模型", components.ButtonOutline); btn.Clicked() {
			pendingAdd = true
		}
		settingsActionRow(c, a.settings.status, a.settings.statusOK, func() {
			if btn := components.Button(c, "重置", components.ButtonOutline); btn.Clicked() {
				a.settings.loaded = false
				setStatus(&a.settings.status, &a.settings.statusOK, "已恢复为当前生效配置", true)
			}
			if btn := components.Button(c, "保存模型与连接配置", components.ButtonPrimary); btn.Clicked() {
				a.saveConfig()
			}
		})
	})

	// 面板渲染结束后再改草稿切片，下一帧重新绑定控件指针。
	if pendingRemove >= 0 {
		a.removeModelRow(pendingRemove)
	} else if pendingCurrent >= 0 {
		a.setCurrentRow(pendingCurrent)
	}
	if pendingAdd {
		a.addModelRow()
	}
}

// validateModelDraft 在提交前做本地校验，避免非法列表导致半截写入：
// 名称非空唯一、BaseURL / APIKey 必填（后端同样校验，前端先拦、错误文案指明具体模型）。
func (a *chatApp) validateModelDraft() string {
	rows := a.settings.draft.models
	if len(rows) == 0 {
		return "至少保留一个模型"
	}
	seen := make(map[string]bool, len(rows))
	for _, r := range rows {
		name := strings.TrimSpace(r.name)
		if name == "" {
			return "模型名称不能为空"
		}
		if seen[name] {
			return "模型名称重复：" + name
		}
		seen[name] = true
		// API 地址可选：不填默认 OpenAI 官方地址。
		if strings.TrimSpace(r.apiKey) == "" {
			return "模型 " + name + " 缺少 API Key"
		}
	}
	if !hasCurrentRow(rows) {
		return "请指定一个当前模型"
	}
	return ""
}

// saveConfig 提交模型列表，校验写盘错误并回读比对。
// 后端 setter 返回真实写盘错误（内存可能已生效但配置文件没写成功），
// 叠加 Config() 回读比对，给用户明确的成功/失败回执。
func (a *chatApp) saveConfig() {
	a.settings.cfg = nil // 保存必然改配置：快照缓存失效
	if reason := a.validateModelDraft(); reason != "" {
		setStatus(&a.settings.status, &a.settings.statusOK, "保存失败："+reason, false)
		return
	}

	wantActive := a.currentDraftName()
	models := make([]backend.ModelEntry, 0, len(a.settings.draft.models))
	for _, r := range a.settings.draft.models {
		models = append(models, backend.ModelEntry{
			Name: strings.TrimSpace(r.name), BaseURL: r.baseURL, APIKey: r.apiKey,
		})
	}

	if err := a.backend.SaveModels(models, wantActive); err != nil {
		setStatus(&a.settings.status, &a.settings.statusOK, "保存失败："+err.Error()+"（本进程内已生效，重启会丢失）", false)
		a.refreshCfgPanel("models")
		return
	}

	after := a.backend.Config()
	matched := after.ActiveModel == wantActive && len(after.Models) == len(models)
	if matched {
		for i := range models {
			if after.Models[i].Name != models[i].Name ||
				after.Models[i].BaseURL != models[i].BaseURL ||
				after.Models[i].APIKey != models[i].APIKey {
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
	// 回读不匹配只代表写盘失败：内存配置已生效，选择器仍需即时跟上
	// 实际生效的列表与选中项，与其他失败路径对齐。
	a.syncConfigNow()
	a.refreshCfgPanel("models")
}
