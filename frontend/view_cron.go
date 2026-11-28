// view_cron.go：定时任务面板。
//
// 布局：
//   - cronHeader：页头（图标 + 标题 + 计数 + 「新建任务」主按钮，默认折叠）
//   - cronCreatePanel：新建面板（表达式 / 内容 / 可选行为分行，一次性任务
//     支持时刻输入「2026-11-25 22:00」，保存时规范化为 cron）
//   - cronJobCard：任务卡片 —— ① 调度头（状态图标 + 人类可读描述 + 状态徽标）
//     ② 次行（cron 原文 + 下次运行 + 运行指标）③ 任务内容 ④ 操作条
//     （主操作互斥显示 + 历史 + ⋯ 菜单收编辑/删除）。
//     运行中的任务置顶；运行历史/编辑表单按需展开。
//     状态与操作集由纯函数 cronJobStatus / cronStatusBadge / cronJobActions
//     推导，卡片渲染只消费推导结果（纯函数可表驱动测试）。
package frontend

import (
	"desktop-agent/backend"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// cronJobStatusKind 是任务卡片的单一状态种类。
type cronJobStatusKind int

const (
	cronStatusActive  cronJobStatusKind = iota // 正常调度
	cronStatusRunning                          // 正在执行
	cronStatusPaused                           // 手动停用
)

// cronJobStatus 从任务快照与运行态推导单一状态。
func cronJobStatus(j backend.CronJob, running bool) cronJobStatusKind {
	switch {
	case running:
		return cronStatusRunning
	case j.Paused:
		return cronStatusPaused
	default:
		return cronStatusActive
	}
}

// cronStatusBadge 返回状态徽标的文案与色调（空文案 = 不渲染徽标）。
func cronStatusBadge(kind cronJobStatusKind, j backend.CronJob) (string, components.BadgeTone) {
	switch kind {
	case cronStatusRunning:
		return "运行中", components.BadgeWarning
	case cronStatusPaused:
		return "已停用", components.BadgeNeutral
	default:
		return "", components.BadgeNeutral
	}
}

// cronJobActionsSet 是卡片操作条的按钮显示集。
type cronJobActionsSet struct {
	cancelRun bool // 「取消运行」：运行中
	runNow    bool // 「立即运行」：空闲且未停用
	enable    bool // 「启用」：已停用（含熔断：后端恢复时清零计数）
	pause     bool // 「停用」：未停用（运行中也可停：只影响后续调度）
}

// cronJobActions 从任务快照与运行态推导可用操作（与渲染解耦，可表驱动测试）。
// 主操作互斥：一个任务同一时刻只显示其中一个。
func cronJobActions(j backend.CronJob, running bool) cronJobActionsSet {
	acts := cronJobActionsSet{}
	if running {
		acts.cancelRun = true
	} else if !j.Paused {
		acts.runNow = true
	}
	if j.Paused {
		acts.enable = true
	} else {
		acts.pause = true
	}
	return acts
}

// cronJobsOrdered 返回渲染顺序：运行中的任务置顶，其余保持原序（稳定排序）。
func cronJobsOrdered(jobs []backend.CronJob, running map[string]bool) []backend.CronJob {
	if len(jobs) < 2 {
		return jobs
	}
	ordered := make([]backend.CronJob, len(jobs))
	copy(ordered, jobs)
	sort.SliceStable(ordered, func(x, y int) bool {
		return running[ordered[x].ID] && !running[ordered[y].ID]
	})
	return ordered
}

// cronView 渲染定时任务面板：页头 + 折叠的新建面板 + 任务卡片列表。
// 创建走后端校验（表达式/超时非法就地展示原因），删除/触发即时生效；
// 运行历史来自 cron 独立会话执行的落盘记录（经快照通道刷新）。
// 运行中的任务置顶：列表长了也能一眼看到正在执行的那个。
func (a *chatApp) cronView(c *ui.Context) {
	jobs := cronJobsOrdered(a.cron.jobs, a.cron.running)
	a.lists.cronList.Key = func(i int) any { return jobs[i].ID }

	ui.Column(c).Fill().Padding(24, 16).Gap(14).Children(func() {
		a.cronHeader(c)
		if a.cron.createOpen {
			a.cronCreatePanel(c)
		}
		if len(jobs) == 0 {
			emptyState(c, lucide.AlarmClock(), "暂无定时任务，点「新建任务」创建，或在对话里让 agent 帮你安排。",
				"新建任务", func() { a.cron.createOpen = true })
			return
		}
		components.List(c, &a.lists.cronList, len(jobs), func(i int) {
			a.cronJobCard(c, jobs[i])
		}).Grow(1).Gap(10)
	})
}

// cronHeader 渲染页头：图标 + 标题 + 计数 + 唯一的主按钮「新建任务」。
func (a *chatApp) cronHeader(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
		components.Icon(c, lucide.AlarmClock()).Size(21, 21).TextColor(t.Accent)
		components.Text(c, "定时任务").FontSize(20).Bold()
		components.Text(c, fmt.Sprintf("%d 个", len(a.cron.jobs))).
			FontSize(12).TextColor(t.TextMuted)
		ui.Box(c).Grow(1)
		newLabel := "＋ 新建任务"
		if a.cron.createOpen {
			newLabel = "收起"
		}
		if btn := components.Button(c, newLabel, components.ButtonPrimary); btn.Clicked() {
			a.cron.createOpen = !a.cron.createOpen
			if !a.cron.createOpen {
				a.cron.err = ""
			}
		}
	})
}

// cronExprPreview 渲染表达式/时刻输入框旁的实时预览（新建与编辑共用）：
// 周期性任务翻译 cron 表达式（可识别 → 中文调度描述），
// 懂 cron 的用户直接输入合法表达式时同样显示翻译结果；
// 一次性任务解析时刻（将来 → 「将于 XX 执行一次」；已过 → 警告
// cron 不含年份、明年才会触发），非时刻输入提示格式。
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
					FontSize(12).TextColor(t.Accent)
			} else {
				components.Text(c, "→ 时刻已过：cron 不含年份，明年才会触发").
					FontSize(12).TextColor(t.Warning)
			}
			return
		}
	}
	if d := cronScheduleText(e); d != e {
		components.Text(c, "→ "+d).FontSize(12).TextColor(t.Accent)
		return
	}
	if once {
		components.Text(c, "→ 请输入 2026-11-25 22:00 这样的时刻").
			FontSize(12).TextColor(t.Warning)
		return
	}
	components.Text(c, "→ 无法识别，将按原表达式调度").FontSize(12).TextColor(t.Warning)
}

// cronTypeSelect 渲染类型下拉（新建与编辑共用）：
// 类型决定输入形态：周期性填 cron 表达式，一次性填执行时刻。
func (a *chatApp) cronTypeSelect(c *ui.Context, d *cronOptionsDraft) {
	t := c.Theme()
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		components.Text(c, "类型").FontSize(12).TextColor(t.TextMuted)
		sel := components.NativeSelect(c, &d.recurring, []components.NativeSelectOption[string]{
			{Value: "recurring", Label: "周期性"},
			{Value: "once", Label: "一次性"},
		})
		sel.Trigger.Label("任务类型")
		if d.recurring == "once" {
			components.Text(c, "到点执行一次后自动删除").
				FontSize(12).TextColor(t.TextMuted)
		}
	})
}

// cronCreatePanel 渲染新建面板（仅展开时占地方）。
// 交互顺序与用户心智一致：先选类型 → 类型决定下一行输入
// （周期性 = cron 表达式 + 实时调度预览；一次性 = 执行时刻）→
// 内容 → 可选行为。
func (a *chatApp) cronCreatePanel(c *ui.Context) {
	t := c.Theme()
	once := a.cron.draftOpts.recurring == "once"
	ui.Box(c).FillWidth().Padding(16).Radius(12).Background(t.Surface).Gap(10).Children(func() {
		components.Text(c, "新建定时任务").FontSize(14).Bold()

		a.cronTypeSelect(c, &a.cron.draftOpts)

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ph := "cron 表达式，如 0 9 * * *"
			if once {
				ph = "执行时刻，如 2026-11-25 22:00"
			}
			components.TextBox(c, &a.cron.draftExpr, components.TextBoxOptions{}).
				Placeholder(ph).Width(300)
			cronExprPreview(c, a.cron.draftExpr, once)
		})

		components.TextBox(c, &a.cron.draftPrompt, components.TextBoxOptions{}).
			Placeholder("触发时执行的内容，如 总结昨天的任务进展").FillWidth()

		a.cronOptionsForm(c, &a.cron.draftOpts)

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, "创建任务", components.ButtonPrimary); btn.Clicked() {
				a.createCronJob()
			}
			if btn := components.Button(c, "取消", components.ButtonGhost); btn.Clicked() {
				a.cron.createOpen = false
				a.cron.err = ""
			}
			if a.cron.err != "" {
				components.Text(c, "创建失败："+a.cron.err).
					FontSize(12).TextColor(t.Danger).Selectable()
			}
		})
	})
}

// createCronJob 校验并创建定时任务：空字段与非法超时就地报错并阻止提交，
// 一次性任务的时刻输入先规范化为 cron 表达式；
// 成功后清空草稿、收起面板并经快照通道刷新列表。
func (a *chatApp) createCronJob() {
	expr := strings.TrimSpace(a.cron.draftExpr)
	prompt := strings.TrimSpace(a.cron.draftPrompt)
	if expr == "" || prompt == "" {
		a.cron.err = "表达式和内容都不能为空"
		return
	}
	opts, err := a.cron.draftOpts.toJobOptions()
	if err != nil {
		a.cron.err = err.Error()
		return
	}
	if !opts.Recurring {
		expr = parseOnceExpr(expr)
	}
	if _, err := a.backend.CreateCronJob(expr, prompt, opts); err != nil {
		a.cron.err = err.Error()
		return
	}
	a.cron.err = ""
	a.cron.draftExpr, a.cron.draftPrompt = "", ""
	a.cron.draftOpts = defaultCronOptionsDraft()
	a.cron.createOpen = false
	a.pollSnapshotsAsync()
	a.showNotice("定时任务已创建", true)
}

// cronJobCard 渲染单个任务卡片。
func (a *chatApp) cronJobCard(c *ui.Context, j backend.CronJob) {
	t := c.Theme()
	running := a.cron.running[j.ID]
	kind := cronJobStatus(j, running)
	acts := cronJobActions(j, running)

	ui.Box(c).Padding(14).Radius(12).Background(t.Surface).Gap(10).Children(func() {
		// ① 调度头：状态图标 + 人类可读描述 + 一次性徽标；右侧单一状态徽标
		ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			statusIcon, statusColor := lucide.AlarmClock(), t.Accent
			switch kind {
			case cronStatusRunning:
				statusIcon, statusColor = lucide.CirclePlay(), t.Accent
			case cronStatusPaused:
				statusIcon, statusColor = lucide.CirclePause(), t.TextMuted
			}
			components.Icon(c, statusIcon).Size(18, 18).TextColor(statusColor)
			components.Text(c, cronScheduleText(j.Cron)).FontSize(14).Bold()
			if !j.Recurring {
				components.Badge(c, "一次性", components.BadgeOptions{Tone: components.BadgeNeutral})
			}
			ui.Box(c).Grow(1)
			if badge, tone := cronStatusBadge(kind, j); badge != "" {
				components.Badge(c, badge, components.BadgeOptions{Tone: tone})
			}
		})

		// ② 次行：cron 原文 + 下次运行 + 运行指标（一行次要文字）
		meta := []string{j.Cron}
		if s := fmtNextRun(j.NextRun); s != "" {
			meta = append(meta, "下次运行 "+s)
		}
		if j.RunCount > 0 {
			meta = append(meta, fmt.Sprintf("已运行 %d 次", j.RunCount))
		}
		if j.TimeoutSec > 0 {
			meta = append(meta, fmt.Sprintf("超时 %d 秒", j.TimeoutSec))
		}
		if j.Notify {
			label := "邮件通知"
			if j.NotifyEmail != "" {
				label = "邮件 → " + j.NotifyEmail
			}
			meta = append(meta, label)
		}
		components.Text(c, strings.Join(meta, "   ·   ")).
			FontSize(12).TextColor(t.TextMuted).Selectable()

		// ③ 任务内容（主视觉）
		components.Text(c, j.Prompt).FontSize(13).Selectable().Grow(1)

		// ④ 操作条：主操作在左（互斥），历史与「⋯」菜单靠右
		ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
			Background(t.Background.Mix(t.Text, .03)).Children(func() {
			ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				if acts.cancelRun {
					if btn := components.Button(c, "取消运行", components.ButtonSecondary); btn.Clicked() {
						if a.backend.CancelCronRun(j.ID) {
							// 取消只是发信号，回合在检查点才结束；运行态交由 CronEnd 清除，
							// 避免本地先删又被在途快照写回。
							a.pollSnapshotsAsync() // 运行历史即将新增一条「已取消」记录
						} else {
							a.showNotice("取消失败：该任务当前没有运行中的执行", false)
						}
					}
				} else if acts.runNow {
					if btn := components.Button(c, "立即运行", components.ButtonSecondary); btn.Clicked() {
						if a.backend.RunCronNow(j.ID) {
							// 乐观置位运行态：后台触发到 EventCronFire 之间有窗口。
							// 记入 pending 并推进 runningSeq，补拉快照不会把刚点亮的态抹掉。
							a.cron.pending[j.ID] = true
							a.cron.running[j.ID] = true
							a.cron.runningSeq = a.snapshotSeq.Load()
							a.pollSnapshotsAsync()
						} else {
							a.showNotice("触发失败：任务可能已被删除", false)
						}
					}
				}
				// 启停即时生效并落盘；本地乐观更新，轮询以后端快照为准覆盖
				if acts.enable {
					if btn := components.Button(c, "启用", components.ButtonOutline); btn.Clicked() {
						if a.backend.PauseCronJob(j.ID, false) {
							a.updateJobLocal(j.ID, func(u *backend.CronJob) {
								u.Paused = false
							})
						} else {
							a.showNotice("启用失败：任务可能已被删除", false)
						}
					}
				} else if acts.pause {
					if btn := components.Button(c, "停用", components.ButtonGhost); btn.Clicked() {
						if a.backend.PauseCronJob(j.ID, true) {
							a.updateJobLocal(j.ID, func(u *backend.CronJob) {
								u.Paused = true
							})
						} else {
							a.showNotice("停用失败：任务可能已被删除", false)
						}
					}
				}
				ui.Box(c).Grow(1)
				if n := len(a.cron.runs[j.ID]); n > 0 {
					label := "历史"
					if a.cron.expanded[j.ID] {
						label = "收起"
					}
					if btn := components.Button(c, fmt.Sprintf("%s · %d", label, n), components.ButtonGhost); btn.Clicked() {
						a.cron.expanded[j.ID] = !a.cron.expanded[j.ID]
					}
				}
				a.cronOverflowMenu(c, j)
			})
		})

		if running {
			a.cronRunningBanner(c)
		}
		if a.cron.editing[j.ID] {
			a.cronEditForm(c, j)
		}
		a.cronRunHistory(c, j.ID)
	})
}

// cronOverflowMenu 渲染卡片操作条右端的「⋯」菜单：
// 编辑任务（全字段表单）与删除任务（红色项，仍走二次确认）。
func (a *chatApp) cronOverflowMenu(c *ui.Context, j backend.CronJob) {
	ui.PopoverMenuButton(c, "⋯", func(m *ui.Menu) {
		if m.Item("编辑任务").Chosen() {
			if a.cron.editDraft[j.ID] == nil {
				a.cron.editDraft[j.ID] = newCronEditDraft(j)
			}
			a.cron.editing[j.ID] = true
		}
		if it := m.Item("删除任务").Danger(); it.Chosen() {
			name := cronScheduleText(j.Cron)
			a.askConfirm("删除定时任务",
				"将删除「"+name+" · "+clipText(j.Prompt, 40)+"」及其运行历史，此操作不可撤销。",
				"删除", func() {
					if a.backend.DeleteCronJob(j.ID) {
						delete(a.cron.editDraft, j.ID)
						delete(a.cron.editing, j.ID)
						delete(a.cron.expanded, j.ID)
						delete(a.cron.running, j.ID)
						a.pollSnapshotsAsync()
					} else {
						a.showNotice("删除失败：任务可能已被删除", false)
					}
				})
		}
	}, ui.PopoverMenuButtonOptions{})
}

// cronRunningBanner 渲染卡片下方的就地运行状态提示：
// 任务正在执行时明确展示，不再只靠侧栏底部那行全局指示。
func (a *chatApp) cronRunningBanner(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Padding(10, 12).Radius(8).
		Background(t.Accent.Mix(t.Background, .9)).
		Gap(8).AlignItems(ui.Center).Children(func() {
		components.Icon(c, lucide.LoaderCircle()).Size(16, 16).TextColor(t.Accent)
		components.Text(c, "正在运行…").FontSize(12).Bold().TextColor(t.Accent)
	})
}

// cronOptionsForm 渲染定时任务的可选行为表单（新建与编辑共用）：
// 单次超时与完成通知。类型选择见 cronTypeSelect。
func (a *chatApp) cronOptionsForm(c *ui.Context, d *cronOptionsDraft) {
	t := c.Theme()
	if d.notify == nil {
		v := false
		d.notify = &v
	}
	ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
		components.Text(c, "超时").FontSize(12).TextColor(t.TextMuted)
		components.TextBox(c, &d.timeout, components.TextBoxOptions{}).
			Placeholder("秒（0 = 默认 600）").Width(150)
		components.Text(c, "邮件通知").FontSize(12).TextColor(t.TextMuted)
		components.Switch(c, d.notify, "完成后发送邮件通知",
			components.SwitchOptions{HideLabel: true, Compact: true})
	})
	// 通知开启时显示收件人输入框（邮件通知必须有收件人）。
	if d.notify != nil && *d.notify {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			components.Text(c, "收件人").FontSize(12).TextColor(t.TextMuted).Width(40)
			components.TextBox(c, &d.notifyEmail, components.TextBoxOptions{}).
				Placeholder("通知邮箱，如 me@example.com").Grow(1)
		})
	}
}

// cronEditForm 渲染行内编辑表单：表达式、内容与可选行为全字段可改，
// 保存走 Reschedule（保任务 ID 与运行状态）。
// 草稿先本地校验：非法值就地报错并阻止提交，不落盘。
func (a *chatApp) cronEditForm(c *ui.Context, j backend.CronJob) {
	d := a.cron.editDraft[j.ID]
	if d == nil {
		d = newCronEditDraft(j)
		a.cron.editDraft[j.ID] = d
	}
	t := c.Theme()
	once := d.opts.recurring == "once"
	ui.Box(c).FillWidth().Padding(10, 12).Radius(8).
		Background(t.Background.Mix(t.Text, .04)).Gap(8).Children(func() {
		components.Text(c, "编辑任务").FontSize(12).Bold()

		a.cronTypeSelect(c, &d.opts)

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ph := "cron 表达式"
			if once {
				ph = "执行时刻，如 2026-11-25 22:00"
			}
			components.TextBox(c, &d.expr, components.TextBoxOptions{}).
				Placeholder(ph).Width(300)
			cronExprPreview(c, d.expr, once)
		})
		components.TextBox(c, &d.prompt, components.TextBoxOptions{}).
			Placeholder("触发时执行的内容").FillWidth()
		a.cronOptionsForm(c, &d.opts)

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, "保存", components.ButtonPrimary); btn.Clicked() {
				a.saveCronEdit(j)
			}
			if btn := components.Button(c, "取消", components.ButtonOutline); btn.Clicked() {
				a.cron.editing[j.ID] = false
				delete(a.cron.editDraft, j.ID)
				delete(a.cron.editErr, j.ID)
			}
			if msg := a.cron.editErr[j.ID]; msg != "" {
				components.Text(c, msg).FontSize(12).TextColor(t.Danger).Selectable()
			}
		})
	})
}

// saveCronEdit 校验并提交编辑：空字段/非法超时就地报错；
// 一次性任务的时刻输入先规范化；成功后乐观更新本地快照行并补拉。
func (a *chatApp) saveCronEdit(j backend.CronJob) {
	d := a.cron.editDraft[j.ID]
	if d == nil {
		return
	}
	expr := strings.TrimSpace(d.expr)
	prompt := strings.TrimSpace(d.prompt)
	opts, err := d.opts.toJobOptions()
	switch {
	case expr == "":
		a.cron.editErr[j.ID] = "表达式不能为空"
		return
	case prompt == "":
		a.cron.editErr[j.ID] = "内容不能为空"
		return
	case err != nil:
		a.cron.editErr[j.ID] = err.Error()
		return
	}
	if !opts.Recurring {
		expr = parseOnceExpr(expr)
	}
	if err := a.backend.UpdateCronJob(j.ID, expr, prompt, opts); err != nil {
		a.cron.editErr[j.ID] = err.Error()
		return
	}
	delete(a.cron.editErr, j.ID)
	a.cron.editing[j.ID] = false
	delete(a.cron.editDraft, j.ID)
	a.updateJobLocal(j.ID, func(u *backend.CronJob) { u.Cron, u.Prompt = expr, prompt })
	a.pollSnapshotsAsync()
	a.showNotice("定时任务已更新", true)
}

// cronRunHistory 渲染运行历史：默认显示最近 1 条预览，展开后最多 10 条
// 并放宽文本截断，让「详情可查看」真正有入口。
func (a *chatApp) cronRunHistory(c *ui.Context, jobID string) {
	t := c.Theme()
	runs := a.cron.runs[jobID]
	if len(runs) == 0 {
		return
	}
	n, limit := 1, 80
	if a.cron.expanded[jobID] {
		// 展开后不再二次截断：后端落盘已把输出压到 cronOutputLimit，
		// 前端全量展示即可（且复制走选择文本，不需要按钮）。
		n, limit = 10, 4096
	}
	if len(runs) < n {
		n = len(runs)
	}
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		for _, r := range runs[:n] {
			ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Baseline).Children(func() {
				components.Badge(c, cronRunStatusText(r.Status),
					components.BadgeOptions{Tone: cronRunTone(r.Status)})
				components.Text(c, r.StartedAt.Format("01-02 15:04:05")).
					FontSize(12).TextColor(t.TextMuted)
				components.Text(c, r.Duration.Truncate(time.Second).String()).
					FontSize(12).TextColor(t.TextMuted)
				preview := r.Output
				if preview == "" {
					preview = r.Error
				}
				if preview != "" {
					components.Text(c, clipText(preview, limit)).
						FontSize(12).TextColor(t.TextMuted).Grow(1).Selectable()
				}
			})
		}
	})
}

// cronRunStatusText 将定时任务运行状态转为中文文案。
func cronRunStatusText(status string) string {
	switch status {
	case "completed":
		return "完成"
	case "failed":
		return "失败"
	case "timeout":
		return "超时"
	case "cancelled":
		return "已取消"
	default: // skipped
		return "跳过"
	}
}

// cronRunTone 返回定时任务运行状态徽标的色调。
func cronRunTone(status string) components.BadgeTone {
	switch status {
	case "completed":
		return components.BadgeSuccess
	case "failed":
		return components.BadgeDanger
	case "timeout":
		return components.BadgeWarning
	default: // skipped
		return components.BadgeNeutral
	}
}

// cronScheduleText 把常见 5 字段 cron 表达式翻译成
// 人类可读的中文调度描述。只覆盖能安全判断的常用模式；复杂/多字段表达式
// 原样返回，避免给出与真实调度不符的误导性描述。
func cronScheduleText(expr string) string {
	e := strings.TrimSpace(expr)
	switch e {
	case "@yearly", "@annually":
		return "每年 1 月 1 日 00:00"
	case "@monthly":
		return "每月 1 日 00:00"
	case "@weekly":
		return "每周日 00:00"
	case "@daily", "@midnight":
		return "每天 00:00"
	case "@hourly":
		return "每小时整点"
	}
	if strings.HasPrefix(e, "@every ") {
		return e // @every 1h30m 已经足够可读
	}
	f := strings.Fields(e)
	if len(f) != 5 {
		return expr
	}
	min, hour, dom, mon, dow := f[0], f[1], f[2], f[3], f[4]
	every := func(x string) (int, bool) {
		if !strings.HasPrefix(x, "*/") {
			return 0, false
		}
		n, err := strconv.Atoi(strings.TrimPrefix(x, "*/"))
		return n, err == nil && n > 0
	}
	allStar := func(fields ...string) bool {
		for _, v := range fields {
			if v != "*" {
				return false
			}
		}
		return true
	}
	if allStar(min, hour, dom, mon, dow) {
		return "每分钟"
	}
	if n, ok := every(min); ok && allStar(hour, dom, mon, dow) {
		return fmt.Sprintf("每 %d 分钟", n)
	}
	if min == "0" {
		if n, ok := every(hour); ok && allStar(dom, mon, dow) {
			return fmt.Sprintf("每 %d 小时", n)
		}
	}
	if !cronNumList(min) || !cronNumList(hour) {
		return expr
	}
	when := cronJoinTime(hour, min)
	if allStar(dom, mon, dow) {
		return "每天 " + when
	}
	if (dow == "1-5" || strings.EqualFold(dow, "MON-FRI")) && allStar(dom, mon) {
		return "工作日 " + when
	}
	if d, err := strconv.Atoi(dow); err == nil && d >= 0 && d <= 7 && allStar(dom, mon) {
		names := []string{"日", "一", "二", "三", "四", "五", "六", "日"}
		return fmt.Sprintf("每周%s %s", names[d], when)
	}
	if d, err := strconv.Atoi(dom); err == nil && d >= 1 && d <= 31 && mon == "*" && dow == "*" {
		return fmt.Sprintf("每月 %d 日 %s", d, when)
	}
	return expr
}

// cronNumList 判断字符串是否为纯数字或逗号分隔的纯数字（如 "9"、"9,18"）。
func cronNumList(s string) bool {
	if s == "" {
		return false
	}
	for _, part := range strings.Split(s, ",") {
		if part == "" {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// cronJoinTime 把小时与分钟的（列表）值组合成 "09:00、18:00"。
func cronJoinTime(hours, mins string) string {
	hs, ms := strings.Split(hours, ","), strings.Split(mins, ",")
	parts := make([]string, 0, len(hs)*len(ms))
	for _, h := range hs {
		for _, m := range ms {
			hi, _ := strconv.Atoi(h)
			mi, _ := strconv.Atoi(m)
			parts = append(parts, fmt.Sprintf("%02d:%02d", hi, mi))
		}
	}
	return strings.Join(parts, "、")
}

// 以下为定时任务的草稿/时间格式化辅助：与任务卡片同属本文件，
// 不再散落在 frontend.go 的总装配区。

// sameDay 判断两个时刻是否同一天（自然日，非 24 小时窗口）。
func sameDay(a, b time.Time) bool {
	return a.Year() == b.Year() && a.Month() == b.Month() && a.Day() == b.Day()
}

// fmtNextRun 格式化下次触发时刻（定时任务卡片次行）：
// 今天/明天用相对说法，7 天内带星期，更远回退绝对时间。
// 零值（停用/熔断）返回空串，由调用方决定占位文案。
func fmtNextRun(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	now := time.Now()
	switch {
	case sameDay(t, now):
		return "今天 " + t.Format("15:04")
	case sameDay(t, now.AddDate(0, 0, 1)):
		return "明天 " + t.Format("15:04")
	case t.Sub(now) < 7*24*time.Hour:
		weekdays := []rune("日一二三四五六")
		return "周" + string(weekdays[int(t.Weekday())]) + " " + t.Format("15:04")
	default:
		return fmtTime(t)
	}
}

// parseOnceTime 解析一次性任务的时刻输入：
// 完整格式「2026-11-25 22:00」直接解析；短格式「11-25 22:00」补当前年份。
func parseOnceTime(s string) (time.Time, bool) {
	e := strings.TrimSpace(s)
	if t, err := time.ParseInLocation("2006-01-02 15:04", e, time.Local); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("01-02 15:04", e, time.Local); err == nil {
		return t.AddDate(time.Now().Year(), 0, 0), true
	}
	return time.Time{}, false
}

// parseOnceExpr 把一次性任务的时刻输入规范化为 cron 表达式：
// 「2026-11-25 22:00」直接转 5 字段（秒位留空即不重复触发），
// 「11-25 22:00」补当前年份；其余原样返回（已是 cron 表达式或 @descriptor）。
// 只在一次性任务保存时调用：周期性任务误敲时刻不应被静默转换。
func parseOnceExpr(s string) string {
	if t, ok := parseOnceTime(s); ok {
		return fmt.Sprintf("%d %d %d %d *", t.Minute(), t.Hour(), t.Day(), int(t.Month()))
	}
	return strings.TrimSpace(s)
}

// newCronEditDraft 按当前任务构造编辑草稿。
func newCronEditDraft(j backend.CronJob) *cronEditDraft {
	return &cronEditDraft{
		expr:   j.Cron,
		prompt: j.Prompt,
		opts:   *newCronOptionsDraft(j),
	}
}

// updateJobLocal 乐观更新本地任务快照行（启停/编辑即时生效，
// 轮询以后端快照为准覆盖）。任务已不在列表时静默跳过。
func (a *chatApp) updateJobLocal(id string, fn func(*backend.CronJob)) {
	for i := range a.cron.jobs {
		if a.cron.jobs[i].ID == id {
			fn(&a.cron.jobs[i])
			return
		}
	}
}

// cronOptionsDraft 是定时任务可选行为的 UI 草稿（新建与编辑共用）。
// 下拉用字符串，超时用文本（提交时校验），开关绑定 *bool。
type cronOptionsDraft struct {
	recurring   string // "recurring" | "once"
	timeout     string // 单次超时秒数（"0" 或空 = 默认 600 秒）
	notify      *bool  // 完成后是否发送邮件通知
	notifyEmail string // 邮件通知收件人
}

// newCronOptionsDraft 按当前任务配置构造编辑草稿。
func newCronOptionsDraft(j backend.CronJob) *cronOptionsDraft {
	recurring := "recurring"
	if !j.Recurring {
		recurring = "once"
	}
	v := j.Notify
	return &cronOptionsDraft{
		recurring:   recurring,
		timeout:     fmt.Sprint(j.TimeoutSec),
		notify:      &v,
		notifyEmail: j.NotifyEmail,
	}
}

// timeoutSeconds 解析超时草稿：空或 "0" = 默认（后端按 600 秒处理）。
// 非法值（非数字 / 负数）返回错误就地反馈并阻止提交，不再静默回退默认值；
// strconv.Atoi 对「12abc」这类前缀数字串同样报错，比 Sscanf 的宽松截断更严格。
func (d cronOptionsDraft) timeoutSeconds() (int, error) {
	s := strings.TrimSpace(d.timeout)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("超时必须是 0 或正整数秒数，当前为 %q", d.timeout)
	}
	return n, nil
}

// toJobOptions 把草稿转换为后端选项；超时非法时返回错误（由调用方就地反馈）。
func (d cronOptionsDraft) toJobOptions() (backend.JobOptions, error) {
	seconds, err := d.timeoutSeconds()
	if err != nil {
		return backend.JobOptions{}, err
	}
	notify := d.notify != nil && *d.notify
	return backend.JobOptions{
		Recurring:   d.recurring != "once",
		TimeoutSec:  seconds,
		Notify:      notify,
		NotifyEmail: strings.TrimSpace(d.notifyEmail),
	}, nil
}

// defaultCronOptionsDraft 是新建表单的默认选项。
func defaultCronOptionsDraft() cronOptionsDraft {
	notify := false
	return cronOptionsDraft{recurring: "recurring", timeout: "0", notify: &notify, notifyEmail: ""}
}
