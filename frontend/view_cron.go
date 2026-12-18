package frontend

import (
	"desktop-agent/backend"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// cronJobStatusKind 是任务卡片的单一状态种类。
type cronJobStatusKind int

const (
	cronStatusActive    cronJobStatusKind = iota // 正常调度
	cronStatusRunning                            // 正在执行
	cronStatusPaused                             // 手动停用
	cronStatusCompleted                          // 一次性任务已触发
	cronStatusMissed                             // 一次性任务到点未执行
)

// cronJobStatus 从任务快照与运行态推导单一状态。
func cronJobStatus(j backend.CronJob, running bool) cronJobStatusKind {
	if running {
		return cronStatusRunning
	}
	switch j.State {
	case backend.CronStatePaused:
		return cronStatusPaused
	case backend.CronStateCompleted:
		return cronStatusCompleted
	case backend.CronStateMissed:
		return cronStatusMissed
	default:
		return cronStatusActive
	}
}

// cronStatusBadge 返回状态徽标的文案与色调（空文案 = 不渲染徽标）。
func cronStatusBadge(kind cronJobStatusKind) (string, components.BadgeTone) {
	switch kind {
	case cronStatusRunning:
		return "运行中", components.BadgeAccent
	case cronStatusPaused:
		return "已停用", components.BadgeNeutral
	case cronStatusCompleted:
		return "已完成", components.BadgeSuccess
	case cronStatusMissed:
		return "已错过", components.BadgeDanger
	default:
		return "", components.BadgeNeutral
	}
}

// cronJobActionsSet 是卡片操作条的按钮显示集。
type cronJobActionsSet struct {
	cancelRun bool // 「停止」：运行中
	runNow    bool // 「立即运行」：空闲且未停用
	enable    bool // 「启用」：已停用（后端 SetPaused(false) 即恢复调度）
	pause     bool // 「停用」：未停用（运行中也可停：只影响后续调度）
}

// cronJobActions 从任务快照与运行态推导可用操作（与渲染解耦，可表驱动测试）。
// 主操作互斥：一个任务同一时刻只显示其中一个。已停用任务也可以手动立即运行
// （后端 RunCronNow 只按任务 ID 执行，不改变启停状态）。
func cronJobActions(j backend.CronJob, running bool) cronJobActionsSet {
	acts := cronJobActionsSet{}
	if running {
		acts.cancelRun = true
	} else if j.State == backend.CronStateActive || j.State == backend.CronStatePaused {
		acts.runNow = true
	}
	switch j.State {
	case backend.CronStatePaused:
		acts.enable = true
	case backend.CronStateActive:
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

// cronJobFilterText 汇总任务可搜索文本：内容、调度表达式/描述与状态。
func cronJobFilterText(j backend.CronJob, running bool) string {
	status, _ := cronStatusBadge(cronJobStatus(j, running))
	if status == "" {
		status = "正常调度 启用"
	} else if j.State == backend.CronStatePaused {
		status += " 停用"
	}
	return j.Prompt + " " + j.Cron + " " + cronJobScheduleText(j) + " " + status
}

// cronView 渲染定时任务面板：页头 + 折叠的新建面板 + 任务卡片列表。
// 创建走后端校验（表达式/超时非法就地展示原因），删除/触发即时生效；
// 运行历史来自 cron 独立会话执行的落盘记录（经快照通道刷新）。
// 运行中的任务置顶：列表长了也能一眼看到正在执行的那个。
func (a *chatApp) cronView(c *ui.Context) {
	ordered := cronJobsOrdered(a.cron.jobs, a.cron.running)
	jobs := filterByKey(ordered, a.lists.cronSearch, func(j backend.CronJob) string {
		return cronJobFilterText(j, a.cron.running[j.ID])
	})
	a.lists.cronList.Key = func(i int) any { return jobs[i].ID }

	pageLayout(c, func() {
		a.cronHeader(c, len(a.cron.jobs))
		components.Text(c, "结果保存在任务卡历史中；需要邮件时，在任务内容里让 Agent 调用 send_email。").
			FontSize(fontCaption).TextColor(c.Theme().TextMuted)
		if a.cron.createOpen {
			a.cronCreatePanel(c)
		}
		if len(a.cron.jobs) == 0 {
			emptyState(c, lucide.AlarmClock(), "暂无定时任务", "点「新建任务」，或在对话里让 Agent 创建。",
				"新建任务", func() { a.cron.createOpen = true })
			return
		}
		if len(jobs) == 0 {
			emptyState(c, lucide.AlarmClock(), "没有匹配的定时任务", "换个关键词试试。",
				"清空搜索", func() { a.lists.cronSearch = "" })
			return
		}
		components.List(c, &a.lists.cronList, len(jobs), func(i int) {
			a.cronJobCard(c, jobs[i])
		}).Grow(1).Gap(10)
	})
}

// cronHeader 渲染页头：标题 + 任务计数，右侧是搜索框与唯一的主按钮「新建任务」。
// 按钮文案固定不随面板展开改名（语义稳定）；面板展开时按钮禁用，由面板内「取消」收起。
func (a *chatApp) cronHeader(c *ui.Context, count int) {
	subtitle := fmt.Sprintf("%d 个任务", count)
	if len(a.cron.running) > 0 {
		subtitle += fmt.Sprintf(" · %d 个运行中", len(a.cron.running))
	}
	pageHeader(c, "定时任务", subtitle, func() {
		if len(a.cron.jobs) > 0 {
			components.TextBox(c, &a.lists.cronSearch, components.TextBoxOptions{}).
				Placeholder("搜索内容 / 调度 / 状态").Width(220)
		}
		if btn := components.Button(c, "新建任务", components.ButtonPrimary).
			Disabled(a.cron.createOpen); btn.Clicked() {
			a.cron.createOpen = true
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
					FontSize(fontCaption).TextColor(t.TextMuted)
			} else {
				components.Text(c, "→ 已过期，将在明年触发").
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
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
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
}

// cronCreatePanel 渲染新建面板（仅展开时占地方）。
// 交互顺序与用户心智一致：先选类型 → 类型决定下一行输入
// （周期性 = cron 表达式 + 实时调度预览；一次性 = 执行时刻）→
// 内容 → 可选行为。
func (a *chatApp) cronCreatePanel(c *ui.Context) {
	t := c.Theme()
	ui.Box(c).FillWidth().Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(10).Children(func() {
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
	a.pollSnapshotsAsync()
	a.showNotice("定时任务已创建", true)
}

// cronJobScheduleText 返回任务卡片的调度描述：
// 周期性任务翻译 cron 表达式；一次性任务展示绝对执行时刻。
func cronJobScheduleText(j backend.CronJob) string {
	if j.Kind == backend.CronKindOnce {
		if j.OnceAt.IsZero() {
			return "一次性任务"
		}
		return "一次性 · " + fmtTime(j.OnceAt)
	}
	return cronScheduleText(j.Cron)
}

// cronJobCard 渲染单个任务卡片。
func (a *chatApp) cronJobCard(c *ui.Context, j backend.CronJob) {
	t := c.Theme()
	running := a.cron.running[j.ID]
	kind := cronJobStatus(j, running)
	acts := cronJobActions(j, running)

	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(10).Children(func() {
		// ① 调度头：状态图标 + 人类可读描述 + 一次性徽标；右侧单一状态徽标。
		ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			statusIcon, statusColor := lucide.AlarmClock(), t.Accent
			switch kind {
			case cronStatusRunning:
				statusIcon, statusColor = lucide.CirclePlay(), t.Accent
			case cronStatusPaused:
				statusIcon, statusColor = lucide.CirclePause(), t.TextMuted
			}
			components.Icon(c, statusIcon).Size(18, 18).TextColor(statusColor)
			components.Text(c, cronJobScheduleText(j)).FontSize(fontBody).Bold()
			if j.Kind == backend.CronKindOnce {
				components.Badge(c, "一次性", components.BadgeOptions{Tone: components.BadgeNeutral})
			}
			ui.Box(c).Grow(1)
			if badge, tone := cronStatusBadge(kind); badge != "" {
				components.Badge(c, badge, components.BadgeOptions{Tone: tone})
			}
		})

		// ② 次行：调度原文 + 下次运行 + 运行指标（一行次要文字）。
		var meta []string
		if j.Kind == backend.CronKindRecurring && j.Cron != "" {
			meta = append(meta, j.Cron)
		}
		if s := fmtNextRun(j.NextRun); s != "" {
			meta = append(meta, "下次运行 "+s)
		}
		if j.RunCount > 0 {
			meta = append(meta, fmt.Sprintf("已运行 %d 次", j.RunCount))
		}
		components.Text(c, strings.Join(meta, "   ·   ")).
			FontSize(fontCaption).TextColor(t.TextMuted).Selectable()

		// ③ 任务内容（主视觉）。
		components.Text(c, j.Prompt).FontSize(fontSmall).Selectable().Grow(1)

		// ④ 操作条：主操作在左（互斥），历史与「⋯」菜单靠右。
		ui.Box(c).FillWidth().Padding(10, 12).Radius(10).
			Background(t.Background.Mix(t.Text, .03)).Children(func() {
			ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				if acts.cancelRun {
					if btn := components.Button(c, "停止", components.ButtonSecondary); btn.Clicked() {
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
				// 启停即时生效并落盘；本地乐观更新，轮询以后端快照为准覆盖。
				if acts.enable {
					if btn := components.Button(c, "启用", components.ButtonOutline); btn.Clicked() {
						if a.backend.PauseCronJob(j.ID, false) {
							a.updateJobLocal(j.ID, func(u *backend.CronJob) {
								u.State = backend.CronStateActive
							})
							a.pollSnapshotsAsync() // 带新序号的补拉压过在途旧快照
						} else {
							a.showNotice("启用失败：任务可能已被删除", false)
						}
					}
				} else if acts.pause {
					if btn := components.Button(c, "停用", components.ButtonGhost); btn.Clicked() {
						if a.backend.PauseCronJob(j.ID, true) {
							a.updateJobLocal(j.ID, func(u *backend.CronJob) {
								u.State = backend.CronStatePaused
							})
							a.pollSnapshotsAsync() // 带新序号的补拉压过在途旧快照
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
		if a.cron.editDraft[j.ID] != nil {
			a.cronEditForm(c, j)
		}
		a.cronRunHistory(c, j.ID)
	})
}

// cronOverflowMenu 渲染卡片操作条右端的「⋯」菜单：
// 编辑任务（全字段表单）与删除任务（红色项，仍走二次确认）。
func (a *chatApp) cronOverflowMenu(c *ui.Context, j backend.CronJob) {
	ui.PopoverMenuButton(c, "⋯", func(m *ui.Menu) {
		if m.Item("编辑任务").Chosen() && a.cron.editDraft[j.ID] == nil {
			a.cron.editDraft[j.ID] = newCronEditDraft(j)
		}
		if it := m.Item("删除任务").Danger(); it.Chosen() {
			name := cronJobScheduleText(j)
			a.askConfirm("删除定时任务",
				"将删除「"+name+" · "+clipText(j.Prompt, 40)+"」及其运行历史，此操作不可撤销。",
				"删除", func() {
					if a.backend.DeleteCronJob(j.ID) {
						delete(a.cron.editDraft, j.ID)
						delete(a.cron.expanded, j.ID)
						a.clearCronRunState(j.ID)
						a.pollSnapshotsAsync()
					} else {
						a.showNotice("删除失败：任务可能已被删除", false)
					}
				})
		}
	}, ui.PopoverMenuButtonOptions{})
}

// cronRunningBanner 渲染卡片下方的就地运行状态提示，任务执行时明确展示。
func (a *chatApp) cronRunningBanner(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Padding(12, 14).Radius(10).
		Background(t.Accent.Mix(t.Background, .9)).
		Gap(8).AlignItems(ui.Center).Children(func() {
		components.Icon(c, lucide.LoaderCircle()).Size(16, 16).TextColor(t.Accent)
		components.Text(c, "正在运行…").FontSize(fontCaption).Bold().TextColor(t.Accent)
	})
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
	ui.Box(c).FillWidth().Padding(12, 14).Radius(10).
		Background(t.Background.Mix(t.Text, .04)).Gap(8).Children(func() {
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
		u.Kind, u.Cron, u.OnceAt, u.Prompt = spec.Kind, spec.Cron, spec.OnceAt, spec.Prompt
	})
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
		// 展开后全量展示：后端落盘已把输出压到 cronOutputLimit，复制走选择文本即可。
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
					FontSize(fontCaption).TextColor(t.TextMuted)
				components.Text(c, r.Duration.Truncate(time.Second).String()).
					FontSize(fontCaption).TextColor(t.TextMuted)
				preview := r.Output
				if preview == "" {
					preview = r.Error
				}
				if preview != "" {
					components.Text(c, clipText(preview, limit)).
						FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).Selectable()
				}
			})
		}
	})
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

// clearCronRunState 删除任务时清掉全部运行态（含 pending）。
// 已删除的周期性任务不会收到 EventCronEnd（后端 shouldReport 会吞掉迟到结果），
// 残留的 pending 会在每次快照合并时把页头复活成「运行中」。
func (a *chatApp) clearCronRunState(id string) {
	delete(a.cron.running, id)
	delete(a.cron.pending, id)
	a.cron.runningSeq = a.snapshotSeq.Load()
}

// updateJobLocal 乐观更新本地任务快照行（启停/编辑即时生效，
// 轮询以后端快照为准覆盖）。任务已不在列表时静默跳过。
func (a *chatApp) updateJobLocal(id string, fn func(*backend.CronJob)) {
	for i := range a.cron.jobs {
		if a.cron.jobs[i].ID == id {
			fn(&a.cron.jobs[i])
			// 记下乐观态对应的快照序号：更早的在途快照不得覆盖它。
			a.cron.jobsSeq = a.snapshotSeq.Load()
			return
		}
	}
}

// cronKindDraft 是定时任务类型的 UI 草稿（新建与编辑共用）。
type cronKindDraft struct {
	kind string // "recurring" | "once"
}

// newCronKindDraft 按当前任务类型构造编辑草稿。
func newCronKindDraft(j backend.CronJob) *cronKindDraft {
	kind := j.Kind
	if kind != backend.CronKindOnce {
		kind = backend.CronKindRecurring
	}
	return &cronKindDraft{kind: kind}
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
		return backend.JobSpec{Kind: backend.CronKindOnce, OnceAt: at, Prompt: prompt}, nil
	}
	return backend.JobSpec{Kind: backend.CronKindRecurring, Cron: expr, Prompt: prompt}, nil
}

// defaultCronKindDraft 是新建表单的默认类型。
func defaultCronKindDraft() cronKindDraft {
	return cronKindDraft{kind: backend.CronKindRecurring}
}
