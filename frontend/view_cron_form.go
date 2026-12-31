package frontend

import (
	"fmt"
	"strings"
	"time"

	"desktop-agent/backend"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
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

// cronFieldLabel 渲染表单字段上方的小标题（弱化色，统一字号）。
func cronFieldLabel(c *ui.Context, label string) {
	components.Text(c, label).FontSize(fontCaption).TextColor(c.Theme().TextMuted)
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

// cronSpecFields 渲染新建/编辑表单的共用字段段：类型与调度同一行、
// 任务内容多行输入、可选模型；每个字段带小标题，主次与设置页表单一致。
// 占位文案由调用方传入：新建面板带示例引导，编辑面板保持简洁。
func (a *chatApp) cronSpecFields(c *ui.Context, d *cronKindDraft, expr, prompt *string, exprPH, promptPH string) {
	t := c.Theme()
	once := d.kind == backend.CronKindOnce
	ui.Row(c).FillWidth().Wrap().Gap(space16).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Gap(space4).Children(func() {
			cronFieldLabel(c, trText("类型"))
			a.cronTypeSelect(c, d)
		})
		ui.Column(c).Gap(space4).Grow(1).MinWidth(260).Children(func() {
			cronFieldLabel(c, trText("调度"))
			ph := exprPH
			if once {
				ph = trText("执行时刻，如 2026-11-25 22:00")
			}
			ui.Row(c).FillWidth().Wrap().Gap(space8).AlignItems(ui.Center).Children(func() {
				components.TextBox(c, expr, components.TextBoxOptions{}).
					Placeholder(ph).Width(300)
				cronExprPreview(c, *expr, once)
			})
			if once {
				components.Text(c, trText("执行一次后停止，保留记录")).
					FontSize(fontCaption).TextColor(t.TextMuted)
			}
		})
	})
	ui.Column(c).Gap(space4).Children(func() {
		cronFieldLabel(c, trText("任务内容"))
		components.TextBox(c, prompt, components.TextBoxOptions{Multiline: true}).
			Placeholder(promptPH).FillWidth().Height(64)
	})
	ui.Column(c).Gap(space4).Children(func() {
		cronFieldLabel(c, trText("模型（可选）"))
		sel := components.NativeSelect(c, &d.model, cronModelOptions(a.model.models, d.model))
		sel.Trigger.Label(trText("任务模型"))
	})
}

// cronModelOptions 返回定时任务可选模型：空值 = 跟随默认模型，其后是设置页已配置的模型名。
// 当前草稿里的模型若不在已配置列表（被删除或由 Agent 指定），仍保留为一项并标注，
// 避免打开编辑表单时下拉显示错位，或保存时把原值悄悄清空。
func cronModelOptions(models []backend.ModelEntry, current string) []components.NativeSelectOption[string] {
	return modelSelectOptions(models, current, trText("跟随默认模型"))
}

// modelConfigured 报告模型名是否仍在当前配置的模型列表中；
// 用于卡片/选择器提示「未配置」，避免模型被删后只剩一个看不出问题的名字。
func modelConfigured(models []backend.ModelEntry, name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, m := range models {
		if strings.TrimSpace(m.Name) == name {
			return true
		}
	}
	return false
}

// modelSelectOptions 返回「空值默认项 + 设置页已配置模型名」的通用下拉选项。
// 当前值不在已配置列表（被删除或由 Agent 指定）时仍保留并标注「未配置」，
// 避免打开编辑表单时下拉显示错位，或保存时把原值悄悄清空。
func modelSelectOptions(models []backend.ModelEntry, current, emptyLabel string) []components.NativeSelectOption[string] {
	opts := []components.NativeSelectOption[string]{{Value: "", Label: emptyLabel}}
	seen := map[string]bool{"": true}
	for _, m := range models {
		name := strings.TrimSpace(m.Name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		opts = append(opts, components.NativeSelectOption[string]{Value: name, Label: name})
	}
	if cur := strings.TrimSpace(current); cur != "" && !seen[cur] {
		opts = append(opts, components.NativeSelectOption[string]{Value: cur, Label: cur + trText("（未配置）")})
	}
	return opts
}

// modelUsable 报告模型中是否存在同名且未停用的条目（保存路由引用前校验用）。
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

// cronCreatePanel 渲染新建面板（仅展开时占地方）：
// 字段带小标题、底部细分隔线隔开操作区，主按钮「创建任务」靠右，
// 取消/关闭走弱化按钮，报错就地展示在操作区左侧。
func (a *chatApp) cronCreatePanel(c *ui.Context) {
	t := c.Theme()
	ui.Box(c).FillWidth().Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space12).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("新建任务")).FontSize(fontBody).Bold().Grow(1)
			if btn := components.IconButton(c, lucide.X(), trText("关闭新建面板"), components.IconButtonPlain); btn.Clicked() {
				a.cron.createOpen = false
				a.cron.err = ""
			}
		})

		a.cronSpecFields(c, &a.cron.draftOpts, &a.cron.draftExpr, &a.cron.draftPrompt,
			trText("cron 表达式，如 0 9 * * *"), trText("触发时执行的内容，如 总结昨天的任务进展"))

		ui.Box(c).FillWidth().Height(1).Background(t.Border)
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if a.cron.err != "" {
				components.Text(c, trText("创建失败：")+a.cron.err).
					FontSize(fontCaption).TextColor(t.Danger).Selectable().Grow(1).MinWidth(120)
			} else {
				ui.Box(c).Grow(1)
			}
			if btn := components.Button(c, trText("取消"), components.ButtonGhost); btn.Clicked() {
				a.cron.createOpen = false
				a.cron.err = ""
			}
			if btn := components.Button(c, trText("创建任务"), components.ButtonPrimary); btn.Clicked() {
				a.createCronJob()
			}
		})
	})
}

// createCronJob 校验并创建定时任务：空字段与非法时刻就地报错并阻止提交；
// 成功后清空草稿、收起面板并经快照通道刷新列表。
func (a *chatApp) createCronJob() {
	spec, err := a.cron.draftOpts.toJobSpec(a.cron.draftExpr, a.cron.draftPrompt)
	if err != nil {
		a.cron.err = err.Error()
		return
	}
	if _, err := a.backend.CreateCronJob(spec); err != nil {
		a.cron.err = err.Error()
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

// cronEditForm 渲染行内编辑表单：类型、表达式/时刻与内容可改，
// 保存走 Reschedule（保任务 ID 与运行状态）。
// 草稿先本地校验：非法值就地报错并阻止提交，不落盘。
func (a *chatApp) cronEditForm(c *ui.Context, j backend.CronJob) {
	d := a.cron.editDraft[j.ID]
	if d == nil {
		d = newCronEditDraft(j)
		a.cron.editDraft[j.ID] = d
	}
	t := c.Theme()
	ui.Box(c).FillWidth().Padding(space12, space14).Radius(radiusMD).
		Background(t.Background.Mix(t.Text, .04)).Gap(space10).Children(func() {
		components.Text(c, trText("编辑任务")).FontSize(fontCaption).Bold().TextColor(t.TextMuted)

		a.cronSpecFields(c, &d.opts, &d.expr, &d.prompt, trText("cron 表达式"), trText("触发时执行的内容"))

		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if msg := a.cron.editErr[j.ID]; msg != "" {
				components.Text(c, msg).FontSize(fontCaption).TextColor(t.Danger).Selectable().Grow(1).MinWidth(120)
			} else {
				ui.Box(c).Grow(1)
			}
			if btn := components.Button(c, trText("取消"), components.ButtonGhost); btn.Clicked() {
				delete(a.cron.editDraft, j.ID)
				delete(a.cron.editErr, j.ID)
			}
			if btn := components.Button(c, trText("保存"), components.ButtonPrimary); btn.Clicked() {
				a.saveCronEdit(j)
			}
		})
	})
}

// saveCronEdit 校验并提交编辑：空字段/非法时刻就地报错；
// 成功后乐观更新本地快照行并补拉。
func (a *chatApp) saveCronEdit(j backend.CronJob) {
	d := a.cron.editDraft[j.ID]
	if d == nil {
		return
	}
	spec, err := d.opts.toJobSpec(d.expr, d.prompt)
	if err != nil {
		a.cron.editErr[j.ID] = err.Error()
		return
	}
	if err := a.backend.UpdateCronJob(j.ID, spec); err != nil {
		a.cron.editErr[j.ID] = err.Error()
		return
	}
	delete(a.cron.editErr, j.ID)
	delete(a.cron.editDraft, j.ID)
	a.updateJobLocal(j.ID, func(u *backend.CronJob) {
		u.Kind, u.Cron, u.OnceAt, u.Prompt, u.Model = spec.Kind, spec.Cron, spec.OnceAt, spec.Prompt, spec.Model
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
	kind  string // "recurring" | "once"
	model string // 可选：任务指定模型（空=跟随当前模型）
}

// newCronKindDraft 按当前任务类型构造编辑草稿。
func newCronKindDraft(j backend.CronJob) *cronKindDraft {
	kind := j.Kind
	if kind != backend.CronKindOnce {
		kind = backend.CronKindRecurring
	}
	return &cronKindDraft{kind: kind, model: strings.TrimSpace(j.Model)}
}

// toJobSpec 把类型草稿与输入转换为后端 JobSpec：
// 周期性任务要求 cron 表达式，一次性任务要求可解析的绝对时刻。
func (d cronKindDraft) toJobSpec(expr, prompt string) (backend.JobSpec, error) {
	expr = strings.TrimSpace(expr)
	prompt = strings.TrimSpace(prompt)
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
		return backend.JobSpec{Kind: backend.CronKindOnce, OnceAt: at, Prompt: prompt, Model: strings.TrimSpace(d.model)}, nil
	}
	return backend.JobSpec{Kind: backend.CronKindRecurring, Cron: expr, Prompt: prompt, Model: strings.TrimSpace(d.model)}, nil
}

// defaultCronKindDraft 是新建表单的默认类型。
func defaultCronKindDraft() cronKindDraft {
	return cronKindDraft{kind: backend.CronKindRecurring}
}
