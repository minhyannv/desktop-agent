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
				components.Text(c, "→ 将于 "+fmtTime(tt)+" 执行一次").
					FontSize(fontCaption).TextColor(t.TextMuted)
			} else {
				components.Text(c, "→ 已过期，请选择晚于当前时间的时刻").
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
		components.Text(c, "→ 格式如 2026-11-25 22:00").
			FontSize(fontCaption).TextColor(t.Warning)
		return
	}
	components.Text(c, "→ 无法识别，将按原表达式调度").FontSize(fontCaption).TextColor(t.Warning)
}

// cronTypeSelect 渲染类型下拉（新建与编辑共用）：
// 类型决定输入形态：周期性填 cron 表达式，一次性填执行时刻。
func (a *chatApp) cronTypeSelect(c *ui.Context, d *cronKindDraft) {
	t := c.Theme()
	ui.Row(c).Gap(space8).AlignItems(ui.Center).Children(func() {
		components.Text(c, "类型").FontSize(fontCaption).TextColor(t.TextMuted)
		sel := components.NativeSelect(c, &d.kind, []components.NativeSelectOption[string]{
			{Value: backend.CronKindRecurring, Label: "周期性"},
			{Value: backend.CronKindOnce, Label: "一次性"},
		})
		sel.Trigger.Label("任务类型")
		if d.kind == backend.CronKindOnce {
			components.Text(c, "执行一次后停止，保留记录").
				FontSize(fontCaption).TextColor(t.TextMuted)
		}
	})
}

// cronSpecFields 渲染新建/编辑表单的共用字段段：类型下拉、
// 表达式/时刻输入与实时预览、触发内容输入。
// 占位文案由调用方传入：新建面板带示例引导，编辑面板保持简洁。
func (a *chatApp) cronSpecFields(c *ui.Context, d *cronKindDraft, expr, prompt *string, exprPH, promptPH string) {
	t := c.Theme()
	once := d.kind == backend.CronKindOnce
	a.cronTypeSelect(c, d)
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		ph := exprPH
		if once {
			ph = "执行时刻，如 2026-11-25 22:00"
		}
		components.TextBox(c, expr, components.TextBoxOptions{}).
			Placeholder(ph).Width(300)
		cronExprPreview(c, *expr, once)
	})
	components.TextBox(c, prompt, components.TextBoxOptions{}).
		Placeholder(promptPH).FillWidth()
	ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		components.Text(c, "模型").FontSize(fontCaption).TextColor(t.TextMuted)
		components.TextBox(c, &d.model, components.TextBoxOptions{}).
			Placeholder("可选：指定模型名，留空跟随当前模型").Width(280)
	})
}

// cronCreatePanel 渲染新建面板（仅展开时占地方）。
// 交互顺序与用户心智一致：先选类型 → 类型决定下一行输入
// （周期性 = cron 表达式 + 实时调度预览；一次性 = 执行时刻）→
// 内容 → 可选行为。
func (a *chatApp) cronCreatePanel(c *ui.Context) {
	t := c.Theme()
	ui.Box(c).FillWidth().Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space10).Children(func() {
		components.Text(c, "新建任务").FontSize(fontBody).Bold()

		a.cronSpecFields(c, &a.cron.draftOpts, &a.cron.draftExpr, &a.cron.draftPrompt,
			"cron 表达式，如 0 9 * * *", "触发时执行的内容，如 总结昨天的任务进展")

		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, "创建任务", components.ButtonPrimary); btn.Clicked() {
				a.createCronJob()
			}
			if btn := components.Button(c, "取消", components.ButtonGhost); btn.Clicked() {
				a.cron.createOpen = false
				a.cron.err = ""
			}
			if a.cron.err != "" {
				components.Text(c, "创建失败："+a.cron.err).
					FontSize(fontCaption).TextColor(t.Danger).Selectable()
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
	a.showNotice("定时任务已创建", true)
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
		Background(t.Background.Mix(t.Text, .04)).Gap(space8).Children(func() {
		components.Text(c, "编辑任务").FontSize(fontCaption).Bold()

		a.cronSpecFields(c, &d.opts, &d.expr, &d.prompt, "cron 表达式", "触发时执行的内容")

		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, "保存", components.ButtonPrimary); btn.Clicked() {
				a.saveCronEdit(j)
			}
			if btn := components.Button(c, "取消", components.ButtonOutline); btn.Clicked() {
				delete(a.cron.editDraft, j.ID)
				delete(a.cron.editErr, j.ID)
			}
			if msg := a.cron.editErr[j.ID]; msg != "" {
				components.Text(c, msg).FontSize(fontCaption).TextColor(t.Danger).Selectable()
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
	a.showNotice("定时任务已更新", true)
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
		return backend.JobSpec{}, fmt.Errorf("表达式或时刻不能为空")
	}
	if prompt == "" {
		return backend.JobSpec{}, fmt.Errorf("内容不能为空")
	}
	if d.kind == backend.CronKindOnce {
		at, ok := parseOnceTime(expr)
		if !ok {
			return backend.JobSpec{}, fmt.Errorf("无法解析时刻 %q，请用 2026-11-25 22:00 格式", expr)
		}
		return backend.JobSpec{Kind: backend.CronKindOnce, OnceAt: at, Prompt: prompt, Model: strings.TrimSpace(d.model)}, nil
	}
	return backend.JobSpec{Kind: backend.CronKindRecurring, Cron: expr, Prompt: prompt, Model: strings.TrimSpace(d.model)}, nil
}

// defaultCronKindDraft 是新建表单的默认类型。
func defaultCronKindDraft() cronKindDraft {
	return cronKindDraft{kind: backend.CronKindRecurring}
}
