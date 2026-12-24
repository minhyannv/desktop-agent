package frontend

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"desktop-agent/backend"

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

	widePageLayout(c, func() {
		a.cronHeader(c, len(a.cron.jobs))
		components.Text(c, "结果保存在任务卡历史中；需要邮件时，在任务内容里让 Agent 调用 send_email。").
			FontSize(fontCaption).TextColor(c.Theme().TextMuted)
		if len(a.cron.jobs) > 0 {
			listSearch(c, &a.lists.cronSearch, "搜索内容 / 调度 / 状态")
		}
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
		}).Grow(1).Gap(space10)
	})
}

// cronHeader 渲染页头：标题 + 任务计数，右侧是唯一的主按钮「新建任务」。
// 按钮文案固定不随面板展开改名（语义稳定）；面板展开时按钮禁用，由面板内「取消」收起。
func (a *chatApp) cronHeader(c *ui.Context, count int) {
	subtitle := fmt.Sprintf("%d 个任务", count)
	if len(a.cron.running) > 0 {
		subtitle += fmt.Sprintf(" · %d 个运行中", len(a.cron.running))
	}
	pageHeader(c, "定时任务", subtitle, func() {
		if btn := components.Button(c, "新建任务", components.ButtonPrimary).
			Disabled(a.cron.createOpen); btn.Clicked() {
			a.cron.createOpen = true
		}
	})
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

	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space10).Children(func() {
		// ① 调度头：状态图标 + 人类可读描述 + 一次性徽标；右侧单一状态徽标。
		ui.Row(c).FillWidth().Wrap().Gap(space8).AlignItems(ui.Center).Children(func() {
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
		if j.Model != "" {
			meta = append(meta, "模型 "+j.Model)
		}
		if j.RunCount > 0 {
			meta = append(meta, fmt.Sprintf("已运行 %d 次", j.RunCount))
		}
		components.Text(c, strings.Join(meta, "   ·   ")).
			FontSize(fontCaption).TextColor(t.TextMuted).Selectable()

		// ③ 任务内容（主视觉）。
		components.Text(c, j.Prompt).FontSize(fontSmall).Selectable().Grow(1)

		// ④ 操作条：主操作在左（互斥），历史与「⋯」菜单靠右。
		ui.Box(c).FillWidth().Padding(space10, space12).Radius(radiusMD).
			Background(t.Background.Mix(t.Text, .03)).Children(func() {
			ui.Row(c).FillWidth().Wrap().Gap(space8).AlignItems(ui.Center).Children(func() {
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
							// 本地即时置位运行态，并记录本次提交后的服务端版本水印：
							// 版本不足的在途快照不会把刚点亮的运行态抹掉。
							a.cron.running[j.ID] = true
							a.domains.running.markCommitted(a.backend.StateVersion())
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
							a.pollSnapshotsAsync()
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
							a.pollSnapshotsAsync()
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
	cardMenuButton(c, func(m *ui.Menu) {
		if m.Item("编辑任务").Chosen() && a.cron.editDraft[j.ID] == nil {
			a.cron.editDraft[j.ID] = newCronEditDraft(j)
		}
		if it := m.Item("删除任务").Danger(); it.Chosen() {
			name := cronJobScheduleText(j)
			a.askConfirm("删除定时任务",
				"将删除「"+name+" · "+clipText(j.Prompt, 40)+"」及其运行历史，此操作不可撤销。",
				"删除", func() {
					if a.backend.DeleteCronJob(j.ID) {
						for i := range a.cron.jobs {
							if a.cron.jobs[i].ID == j.ID {
								a.cron.jobs = append(a.cron.jobs[:i], a.cron.jobs[i+1:]...)
								break
							}
						}
						delete(a.cron.editDraft, j.ID)
						delete(a.cron.expanded, j.ID)
						a.clearCronRunState(j.ID)
						a.pollSnapshotsAsync()
					} else {
						a.showNotice("删除失败：任务可能已被删除", false)
					}
				})
		}
	})
}

// cronRunningBanner 渲染卡片下方的就地运行状态提示，任务执行时明确展示。
func (a *chatApp) cronRunningBanner(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Padding(space12, space14).Radius(radiusMD).
		Background(t.Accent.Mix(t.Background, .9)).
		Gap(8).AlignItems(ui.Center).Children(func() {
		components.Icon(c, lucide.LoaderCircle()).Size(16, 16).TextColor(t.Accent)
		components.Text(c, "正在运行…").FontSize(fontCaption).Bold().TextColor(t.Accent)
	})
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
	ui.Column(c).FillWidth().Gap(space4).Children(func() {
		for _, r := range runs[:n] {
			ui.Row(c).FillWidth().Wrap().Gap(space8).AlignItems(ui.Baseline).Children(func() {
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

// clearCronRunState 删除任务时清掉全部运行态（含 pending）。
// 已删除的周期性任务不会收到 EventCronEnd（后端 shouldReport 会吞掉迟到结果），
// 残留的 pending 会在每次快照合并时把页头复活成「运行中」。
func (a *chatApp) clearCronRunState(id string) {
	delete(a.cron.running, id)
	v := a.backend.StateVersion()
	a.domains.running.markCommitted(v)
	a.domains.jobs.markCommitted(v)
}

// updateJobLocal 乐观更新本地任务快照行（启停/编辑即时生效，
// 轮询以后端快照为准覆盖）。任务已不在列表时静默跳过。
func (a *chatApp) updateJobLocal(id string, fn func(*backend.CronJob)) {
	for i := range a.cron.jobs {
		if a.cron.jobs[i].ID == id {
			fn(&a.cron.jobs[i])
			// 记下乐观更新后的服务端版本水印：版本更早的在途快照不得覆盖它。
			a.domains.jobs.markCommitted(a.backend.StateVersion())
			return
		}
	}
}
