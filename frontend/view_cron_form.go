package frontend

import (
	"fmt"
	"strings"
	"time"

	"desktop-agent/backend"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
)

// cronExprPreview 渲染表达式/时刻输入框旁的实时预览（新建与编辑共用）：
// 周期性任务翻译 cron 表达式（可识别 → 中文调度描述），
// 懂 cron 的用户直接输入合法表达式时同样显示翻译结果；
// 一次性任务解析时刻（将来 → 「将于 XX 执行一次」；已过 → 警告需重新选择，
// 与后端「执行时刻必须晚于当前时间」校验一致），非时刻输入提示格式。
func cronExprPreview(c *ui.Context, expr string, once bool) {
	t := c.Theme()
	e := strings.TrimSpace(expr)
	if e == "" {
		return
	}
	if once {
		if tt, ok := parseOnceTime(e); ok {
			if tt.After(time.Now()) {
				components.Text(c, trText("→ 将于 ")+fmtTime(tt)+trText(" 执行一次")).
					FontSize(fontCaption).TextColor(t.TextMuted)
			} else {
				components.Text(c, trText("→ 已过期，请选择晚于当前时间的时刻")).
					FontSize(fontCaption).TextColor(t.Warning)
			}
			return
		}
	}
	if d := cronScheduleText(e); d != e {
		components.Text(c, "→ "+d).FontSize(fontCaption).TextColor(t.TextMuted)
		return
	}
	if once {
		components.Text(c, trText("→ 格式如 2026-11-25 22:00")).
			FontSize(fontCaption).TextColor(t.Warning)
		return
	}
	components.Text(c, trText("→ 无法识别，将按原表达式调度")).FontSize(fontCaption).TextColor(t.Warning)
}

// cronFieldLabel 渲染表单字段上方的小标题：必填项在标签前加红色星号。
func cronFieldLabel(c *ui.Context, label string, required bool) {
	formFieldLabel(c, label, required, fontCaption, 0)
}

// cronTypeSelect 渲染类型下拉（新建与编辑共用）：
// 类型决定输入形态：周期性填 cron 表达式，一次性填执行时刻。
func (a *chatApp) cronTypeSelect(c *ui.Context, d *cronKindDraft) {
	sel := components.NativeSelect(c, &d.kind, []components.NativeSelectOption[string]{
		{Value: backend.CronKindRecurring, Label: trText("周期性")},
		{Value: backend.CronKindOnce, Label: trText("一次性")},
	})
	sel.Trigger.Label(trText("任务类型"))
}

// cronSpecFields 渲染新建/编辑弹窗的共用字段段：
// 类型与工作区同一行（工作区下方直接展示所选目录），调度、任务内容与可选模型依次向下；
// 工作区是必选项，决定定时任务执行时的目录与文件工具边界。
func (a *chatApp) cronSpecFields(c *ui.Context, d *cronKindDraft, expr, prompt *string, exprPH, promptPH string) {
	t := c.Theme()
	once := d.kind == backend.CronKindOnce
	ui.Row(c).FillWidth().Gap(space12).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Gap(space4).Grow(1).MinWidth(150).Children(func() {
			cronFieldLabel(c, trText("类型"), true)
			a.cronTypeSelect(c, d)
		})
		ui.Column(c).Gap(space4).Grow(1).MinWidth(200).Children(func() {
			cronFieldLabel(c, trText("工作区"), true)
			sel := components.NativeSelect(c, &d.workspace, cronWorkspaceOptions(a.workspace.list, d.workspace))
			sel.Trigger.Label(trText("任务工作区"))
			if ws := a.workspaceByID(d.workspace); ws != nil && strings.TrimSpace(ws.Path) != "" {
				components.Text(c, ws.Path).FontSize(fontCaption).TextColor(t.TextMuted).
					SingleLine().Ellipsis("…").Tooltip(ws.Path)
			} else if strings.TrimSpace(d.workspace) == "" {
				components.Text(c, trText("请选择任务运行的工作区")).FontSize(fontCaption).TextColor(t.Warning)
			}
		})
	})
	ui.Column(c).Gap(space4).Children(func() {
		cronFieldLabel(c, trText("调度"), true)
		ph := exprPH
		if once {
			ph = trText("执行时刻，如 2026-11-25 22:00")
		}
		components.TextBox(c, expr, components.TextBoxOptions{}).Placeholder(ph).FillWidth()
		cronExprPreview(c, *expr, once)
	})
	ui.Column(c).Gap(space4).Children(func() {
		cronFieldLabel(c, trText("任务内容"), true)
		components.TextBox(c, prompt, components.TextBoxOptions{Multiline: true}).
			Placeholder(promptPH).FillWidth().Height(88)
	})
	ui.Column(c).Gap(space4).Children(func() {
		cronFieldLabel(c, trText("模型"), true)
		sel := components.NativeSelect(c, &d.model, cronModelOptions(a.model.models, d.model, a.model.defaultModel))
		sel.Trigger.Label(trText("任务模型"))
		a.modelConfigHint(c)
	})
}

// cronWorkspaceOptions 返回定时任务可选工作区（每个工作区显式绑定一个任务执行目录）。
func cronWorkspaceOptions(list []backend.Workspace, current string) []components.NativeSelectOption[string] {
	opts := make([]components.NativeSelectOption[string], 0, len(list)+1)
	seen := map[string]bool{}
	for _, ws := range list {
		if ws.ID == "" || seen[ws.ID] {
			continue
		}
		seen[ws.ID] = true
		name := ws.Name
		if name == "" {
			name = workspaceBase(ws.Path)
		}
		opts = append(opts, components.NativeSelectOption[string]{Value: ws.ID, Label: name})
	}
	if cur := strings.TrimSpace(current); cur != "" && !seen[cur] {
		opts = append(opts, components.NativeSelectOption[string]{Value: cur, Label: cur + trText("（未找到）")})
	}
	return opts
}

// cronModelOptions 返回定时任务可选模型：只列真实可用的已配置模型；
// 全局默认模型后标注「· 默认」；草稿里的失效模型保留并标注「未配置/已停用」。
func cronModelOptions(models []backend.ModelEntry, current, defaultModel string) []components.NativeSelectOption[string] {
	return modelSelectOptions(models, current, defaultModel)
}

// modelConfigured 报告模型名是否仍在当前配置的模型列表中（含已停用条目）；
// 用于卡片/选择器提示「未配置」，避免模型被删后只剩一个看不出问题的名字。
func modelConfigured(models []backend.ModelEntry, name string) bool {
	_, ok := modelEntry(models, name)
	return ok
}

// modelEntry 按名称查找模型配置条目（含已停用），用于区分「未配置」与「已停用」。
func modelEntry(models []backend.ModelEntry, name string) (backend.ModelEntry, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return backend.ModelEntry{}, false
	}
	for _, m := range models {
		if strings.TrimSpace(m.Name) == name {
			return m, true
		}
	}
	return backend.ModelEntry{}, false
}

// modelUnavailableSuffix 返回模型不可用时的提示后缀：未配置或已停用；可用时返回空串。
func modelUnavailableSuffix(models []backend.ModelEntry, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	m, ok := modelEntry(models, name)
	if !ok {
		return trText("（未配置）")
	}
	if m.Disabled {
		return trText("（已停用）")
	}
	return ""
}

// hasUsableModel 报告当前是否存在可选的已配置且未停用模型。
func hasUsableModel(models []backend.ModelEntry) bool {
	for _, m := range models {
		if strings.TrimSpace(m.Name) != "" && !m.Disabled {
			return true
		}
	}
	return false
}

// modelOptionLabel 为全局默认模型追加「· 默认」标记；格式与输入区模型选择器一致。
func modelOptionLabel(name, defaultModel string) string {
	if name != "" && strings.TrimSpace(defaultModel) == name {
		return name + trText(" · 默认")
	}
	return name
}

// modelSelectOptions 返回通用模型下拉选项：只列未停用的已配置模型；
// 全局默认模型作为空值选项（表示跟随默认模型）并带「· 默认」标记，
// 其余模型保存具体名称；当前值失效时保留并标注「未配置/已停用」。
func modelSelectOptions(models []backend.ModelEntry, current, defaultModel string) []components.NativeSelectOption[string] {
	opts := make([]components.NativeSelectOption[string], 0, len(models)+1)
	seen := map[string]bool{}
	defaultModel = strings.TrimSpace(defaultModel)
	defaultUsable := modelUsable(models, defaultModel)
	for _, m := range models {
		name := strings.TrimSpace(m.Name)
		if name == "" || m.Disabled || seen[name] {
			continue
		}
		seen[name] = true
		if defaultUsable && name == defaultModel {
			opts = append(opts, components.NativeSelectOption[string]{
				Value: "",
				Label: modelOptionLabel(name, defaultModel),
			})
			continue
		}
		opts = append(opts, components.NativeSelectOption[string]{
			Value: name,
			Label: modelOptionLabel(name, defaultModel),
		})
	}
	if cur := strings.TrimSpace(current); cur != "" && !seen[cur] {
		label := cur
		if suffix := modelUnavailableSuffix(models, cur); suffix != "" {
			label += suffix
		}
		opts = append(opts, components.NativeSelectOption[string]{Value: cur, Label: label})
	}
	return opts
}

// normalizeModelDraft 把表单模型草稿归一化为「空 = 跟随默认模型」：
// 显式值等于当前全局默认模型时也视为默认项，避免默认模型切换后仍固化旧名称。
func (a *chatApp) normalizeModelDraft(name string) string {
	name = strings.TrimSpace(name)
	if name != "" && name == a.defaultSelectableModel() {
		return ""
	}
	return name
}

// resolvedDisplayModel 返回用于展示的模型名：任务/子代理未指定时解析为当前默认模型。
func (a *chatApp) resolvedDisplayModel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return a.defaultSelectableModel()
	}
	return model
}

// defaultSelectableModel 返回可直接预选的全局默认模型；未配置或已停用时返回空串。
func (a *chatApp) defaultSelectableModel() string {
	name := strings.TrimSpace(a.model.defaultModel)
	if modelUsable(a.model.models, name) {
		return name
	}
	return ""
}

// modelConfigHint 在没有可用模型时给出配置提示，避免只显示一个空下拉框。
func (a *chatApp) modelConfigHint(c *ui.Context) {
	if hasUsableModel(a.model.models) {
		return
	}
	components.Text(c, trText("请先在设置中配置模型")).FontSize(fontCaption).TextColor(c.Theme().Warning)
}

// modelUsable 报告模型中是否存在同名且未停用的条目（保存模型引用前校验用）。
func modelUsable(models []backend.ModelEntry, name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, m := range models {
		if strings.TrimSpace(m.Name) == name && !m.Disabled {
			return true
		}
	}
	return false
}

// cronCreateDialog 渲染新建定时任务弹窗：与其他新建/编辑弹窗一致，
// 标题栏 + 可滚动表单正文 + 右下角取消/创建操作区，报错就地展示。
func (a *chatApp) cronCreateDialog(c *ui.Context) {
	st := &a.cron
	if !st.createOpen {
		return
	}
	closeDialog := func() {
		st.createOpen = false
		st.err = ""
	}
	dlg := frameDialog(c, &st.createOpen, dialogLG, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, trText("新建定时任务"), closeDialog)
			scrollView(c).
				MaxHeight(dialogBodyMaxHeight(c)).Gap(space12).Children(func() {
				a.cronSpecFields(c, &st.draftOpts, &st.draftExpr, &st.draftPrompt,
					trText("cron 表达式，如 0 9 * * *"), trText("触发时执行的内容，如 总结昨天的任务进展"))
				if st.err != "" {
					components.Text(c, trText("创建失败：")+st.err).
						FontSize(fontCaption).TextColor(c.Theme().Danger).Selectable()
				}
			})
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, onClick: closeDialog},
				dialogAction{label: trText("保存"), variant: components.ButtonPrimary, onClick: a.createCronJob},
			)
		})
	})
	// Esc / 遮罩关闭只清错误，保留草稿便于重新填写；程序化关闭不重复处理。
	if dlg.Dismissed() {
		st.err = ""
	}
}

// createCronJob 校验并创建定时任务：空字段与非法时刻就地报错并阻止提交；
// 成功后清空草稿、关闭弹窗并经快照通道刷新列表。
func (a *chatApp) createCronJob() {
	spec, err := a.cron.draftOpts.toJobSpec(a.cron.draftExpr, a.cron.draftPrompt)
	if err != nil {
		a.cron.err = trErr(err)
		return
	}
	if model := strings.TrimSpace(spec.Model); model != "" {
		if !modelUsable(a.model.models, model) {
			a.cron.err = trText("所选模型不存在或已停用，请重新选择")
			return
		}
	} else if a.defaultSelectableModel() == "" {
		a.cron.err = trText("请选择模型")
		return
	}
	if _, err := a.backend.CreateCronJob(spec); err != nil {
		a.cron.err = trErr(err)
		return
	}
	a.cron.err = ""
	a.cron.draftExpr, a.cron.draftPrompt = "", ""
	a.cron.draftOpts = defaultCronKindDraft()
	a.cron.createOpen = false
	a.domains.jobs.markCommitted(a.backend.StateVersion())
	a.pollSnapshotsAsync()
	a.showNotice(trText("定时任务已创建"), true)
}

// openCronCreateDialog 打开新建弹窗；未选择工作区时默认当前会话所属工作区（否则第一个工作区）。
func (a *chatApp) openCronCreateDialog() {
	if a.rejectOtherOrdinaryDialog(dialogCronCreate) {
		return
	}
	if a.cron.draftOpts.workspace == "" || a.workspaceByID(a.cron.draftOpts.workspace) == nil {
		a.cron.draftOpts.workspace = a.defaultWorkspaceID()
	}
	a.cron.draftOpts.model = a.normalizeModelDraft(a.cron.draftOpts.model)
	a.cron.err = ""
	a.cron.createOpen = true
}

// cronJobByID 返回当前任务快照中的指定任务（找不到返回 nil）。
func (a *chatApp) cronJobByID(id string) *backend.CronJob {
	for i := range a.cron.jobs {
		if a.cron.jobs[i].ID == id {
			return &a.cron.jobs[i]
		}
	}
	return nil
}

// openCronEditDialog 打开编辑弹窗并初始化该任务的完整草稿（含当前绑定工作区）。
func (a *chatApp) openCronEditDialog(j backend.CronJob) {
	if a.rejectOtherOrdinaryDialog(dialogCronEdit) {
		return
	}
	a.cron.editID = j.ID
	a.cron.editDraft = newCronEditDraft(j)
	a.cron.editDraft.opts.model = a.normalizeModelDraft(a.cron.editDraft.opts.model)
	a.cron.editErr = ""
	a.cron.editOpen = true
}

// cancelCronEdit 关闭编辑弹窗并丢弃草稿与错误。
func (a *chatApp) cancelCronEdit() {
	a.cron.editOpen = false
	a.cron.editID = ""
	a.cron.editDraft = nil
	a.cron.editErr = ""
}

// cronEditDialog 渲染编辑定时任务弹窗：字段与新建一致（含工作区选择），
// 保存走 Reschedule（保任务 ID 与运行状态），失败保留弹窗与草稿并就地展示原因。
func (a *chatApp) cronEditDialog(c *ui.Context) {
	st := &a.cron
	if !st.editOpen || st.editDraft == nil {
		return
	}
	job := a.cronJobByID(st.editID)
	title := trText("编辑定时任务")
	if job != nil && strings.TrimSpace(job.Prompt) != "" {
		title += " · " + clipText(job.Prompt, 20)
	}
	dlg := frameDialog(c, &st.editOpen, dialogLG, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, title, a.cancelCronEdit)
			scrollView(c).
				MaxHeight(dialogBodyMaxHeight(c)).Gap(space12).Children(func() {
				a.cronSpecFields(c, &st.editDraft.opts, &st.editDraft.expr, &st.editDraft.prompt,
					trText("cron 表达式"), trText("触发时执行的内容"))
				if st.editErr != "" {
					components.Text(c, trText("保存失败：")+st.editErr).
						FontSize(fontCaption).TextColor(c.Theme().Danger).Selectable()
				}
			})
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, onClick: a.cancelCronEdit},
				dialogAction{label: trText("保存"), variant: components.ButtonPrimary, onClick: func() {
					if job != nil {
						a.saveCronEdit(*job)
					}
				}},
			)
		})
	})
	// Esc / 遮罩只把 editOpen 置 false；这里补清理编辑态与草稿，避免残留。
	if dlg.Dismissed() {
		a.cancelCronEdit()
	}
}

// saveCronEdit 校验并提交编辑：空字段/非法时刻就地报错并保留弹窗；
// 成功后关闭弹窗、乐观更新本地快照行并补拉。
func (a *chatApp) saveCronEdit(j backend.CronJob) {
	d := a.cron.editDraft
	if d == nil {
		return
	}
	spec, err := d.opts.toJobSpec(d.expr, d.prompt)
	if err != nil {
		a.cron.editErr = trErr(err)
		return
	}
	if model := strings.TrimSpace(spec.Model); model != "" {
		if !modelUsable(a.model.models, model) {
			a.cron.editErr = trText("所选模型不存在或已停用，请重新选择")
			return
		}
	} else if a.defaultSelectableModel() == "" {
		a.cron.editErr = trText("请选择模型")
		return
	}
	if err := a.backend.UpdateCronJob(j.ID, spec); err != nil {
		a.cron.editErr = trErr(err)
		return
	}
	a.cancelCronEdit()
	a.updateJobLocal(j.ID, func(u *backend.CronJob) {
		u.Kind, u.Cron, u.OnceAt, u.Prompt, u.Model, u.WorkspaceID = spec.Kind, spec.Cron, spec.OnceAt, spec.Prompt, spec.Model, spec.WorkspaceID
	})
	a.pollSnapshotsAsync()
	a.showNotice(trText("定时任务已更新"), true)
}

// newCronEditDraft 按当前任务构造编辑草稿。
func newCronEditDraft(j backend.CronJob) *cronEditDraft {
	expr := j.Cron
	if j.Kind == backend.CronKindOnce && !j.OnceAt.IsZero() {
		expr = j.OnceAt.Format("2006-01-02 15:04")
	}
	return &cronEditDraft{
		expr:   expr,
		prompt: j.Prompt,
		opts:   *newCronKindDraft(j),
	}
}

// cronKindDraft 是定时任务类型的 UI 草稿（新建与编辑共用）。
type cronKindDraft struct {
	kind      string // "recurring" | "once"
	model     string // 空 = 跟随默认模型；非空 = 任务指定的具体模型名
	workspace string // 绑定的工作区 ID（必选）
}

// newCronKindDraft 按当前任务类型构造编辑草稿（保留任务绑定工作区）。
func newCronKindDraft(j backend.CronJob) *cronKindDraft {
	kind := j.Kind
	if kind != backend.CronKindOnce {
		kind = backend.CronKindRecurring
	}
	return &cronKindDraft{kind: kind, model: strings.TrimSpace(j.Model), workspace: strings.TrimSpace(j.WorkspaceID)}
}

// toJobSpec 把类型草稿与输入转换为后端 JobSpec：
// 周期性任务要求 cron 表达式，一次性任务要求可解析的绝对时刻。
func (d cronKindDraft) toJobSpec(expr, prompt string) (backend.JobSpec, error) {
	expr = strings.TrimSpace(expr)
	prompt = strings.TrimSpace(prompt)
	workspace := strings.TrimSpace(d.workspace)
	model := strings.TrimSpace(d.model)
	if workspace == "" {
		return backend.JobSpec{}, fmt.Errorf("%s", trText("请选择工作区"))
	}
	if expr == "" {
		return backend.JobSpec{}, fmt.Errorf("%s", trText("表达式或时刻不能为空"))
	}
	if prompt == "" {
		return backend.JobSpec{}, fmt.Errorf("%s", trText("内容不能为空"))
	}
	if d.kind == backend.CronKindOnce {
		at, ok := parseOnceTime(expr)
		if !ok {
			return backend.JobSpec{}, fmt.Errorf(trText("无法解析时刻 %q，请用 2026-11-25 22:00 格式"), expr)
		}
		return backend.JobSpec{Kind: backend.CronKindOnce, OnceAt: at, Prompt: prompt, Model: model, WorkspaceID: workspace}, nil
	}
	return backend.JobSpec{Kind: backend.CronKindRecurring, Cron: expr, Prompt: prompt, Model: model, WorkspaceID: workspace}, nil
}

// defaultCronKindDraft 是新建表单的默认类型。
func defaultCronKindDraft() cronKindDraft {
	return cronKindDraft{kind: backend.CronKindRecurring}
}
