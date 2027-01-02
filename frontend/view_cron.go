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
		return trText("运行中"), components.BadgeAccent
	case cronStatusPaused:
		// 停用状态由开关直接表达，不再重复展示徽标。
		return "", components.BadgeNeutral
	case cronStatusCompleted:
		return trText("已完成"), components.BadgeSuccess
	case cronStatusMissed:
		return trText("已错过"), components.BadgeDanger
	default:
		return "", components.BadgeNeutral
	}
}

// cronJobActionsSet 是卡片操作条中「立即运行/停止」的按钮显示集。
type cronJobActionsSet struct {
	cancelRun bool // 「停止」：运行中
	runNow    bool // 「立即运行」：空闲
}

// cronJobActions 从任务运行态推导操作：同一时刻只显示「立即运行」或「停止」。
// 手动立即运行只是按定义额外执行一次，不改调度状态，因此已完成/已错过的一次性任务
// 同样可以手动补跑；已停用任务手动运行也不会自动启用。
func cronJobActions(_ backend.CronJob, running bool) cronJobActionsSet {
	if running {
		return cronJobActionsSet{cancelRun: true}
	}
	return cronJobActionsSet{runNow: true}
}

// cronJobCanToggle 报告任务是否支持启用/停用：仅活跃与手动停用状态可切换，
// 一次性任务触发后的终态（已完成/已错过）不再提供启停。
func cronJobCanToggle(j backend.CronJob) bool {
	return j.State == backend.CronStateActive || j.State == backend.CronStatePaused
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

// cronView 渲染定时任务面板：页头 + 任务卡片列表。
// 新建与编辑都走统一表单弹窗；创建走后端校验（表达式/超时非法就地展示原因），
// 删除/触发即时生效；运行历史来自 cron 独立会话执行的落盘记录（经快照通道刷新）。
// 运行中的任务置顶：列表长了也能一眼看到正在执行的那个。
// 定时任务通常只有个位数，一屏就能看完，因此不设搜索框（省掉一整行）。
func (a *chatApp) cronView(c *ui.Context) {
	jobs := cronJobsOrdered(a.cron.jobs, a.cron.running)
	a.lists.cronList.Key = func(i int) any { return jobs[i].ID }

	widePageLayout(c, func() {
		a.cronHeader(c, len(a.cron.jobs))
		if len(jobs) == 0 {
			emptyState(c, lucide.AlarmClock(), trText("暂无定时任务"),
				trText("点右上角「新建定时任务」，或在对话里让 Agent 创建。"), "", nil)
			return
		}
		scrollList(c, &a.lists.cronList, len(jobs), func(i int) {
			a.cronJobCard(c, jobs[i])
		}).Grow(1).Gap(space10)
	})
}

// cronHeader 渲染页头：标题 + 任务计数，右侧是唯一的主按钮「新建定时任务」。
func (a *chatApp) cronHeader(c *ui.Context, count int) {
	subtitle := fmt.Sprintf(trText("%d 个任务"), count)
	if len(a.cron.running) > 0 {
		subtitle += fmt.Sprintf(trText(" · %d 个运行中"), len(a.cron.running))
	}
	pageHeader(c, trText("定时任务"), subtitle, func() {
		if btn := components.Button(c, trText("新建定时任务"), components.ButtonPrimary); btn.Clicked() {
			a.openCronCreateDialog()
		}
	})
}

// cronJobScheduleText 返回任务卡片的调度描述：
// 周期性任务翻译 cron 表达式；一次性任务展示绝对执行时刻。
func cronJobScheduleText(j backend.CronJob) string {
	if j.Kind == backend.CronKindOnce {
		if j.OnceAt.IsZero() {
			return trText("一次性任务")
		}
		return trText("一次性 · ") + fmtTime(j.OnceAt)
	}
	return cronScheduleText(j.Cron)
}

// cronJobCard 渲染单个任务卡片：压缩成两行信息 + 标题行右侧操作按钮。
// ① 标题行：状态圆点 + 任务内容（单行省略，悬浮看全文）+ 状态徽标 + 启停开关 +
// 操作按钮（立即运行/停止、执行历史、⋯），状态与开关紧邻；
// ② 元信息行：人话调度、下次运行、最近运行时间、模型（未配置时警示色）。
// 运行历史与编辑表单仍按需展开在卡片下方，默认不占高度。
func (a *chatApp) cronJobCard(c *ui.Context, j backend.CronJob) {
	t := c.Theme()
	running := a.cron.running[j.ID]
	kind := cronJobStatus(j, running)
	acts := cronJobActions(j, running)

	border := t.Border
	if running {
		border = t.Accent.Alpha(.55) // 运行中卡片用强调色描边，列表中一眼可见
	}
	ui.Box(c).Padding(space10, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, border).
		Gap(space4).Children(func() {
		// ① 标题行：状态圆点 + 任务内容 + 状态徽标 + 右侧操作按钮。
		ui.Row(c).FillWidth().Gap(space8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(7).Height(7).Shrink(0).Radius(radiusDot).
				Background(cronStatusDotColor(t, kind))
			components.Text(c, j.Prompt).FontSize(fontSmall).FontWeight(600).Grow(1).MinWidth(0).
				SingleLine().Ellipsis("…").Tooltip(j.Prompt).Selectable()
			if badge, tone := cronStatusBadge(kind); badge != "" {
				opts := components.BadgeOptions{Tone: tone}
				if kind == cronStatusRunning {
					opts.Icon = lucide.LoaderCircle()
				}
				components.Badge(c, badge, opts).Shrink(0)
			}
			if cronJobCanToggle(j) {
				a.cronPauseSwitch(c, j)
			}
			ui.Row(c).Shrink(0).Gap(space2).AlignItems(ui.Center).Children(func() {
				a.cronJobActionButtons(c, j, acts)
				a.cronOverflowMenu(c, j)
			})
		})

		// ② 元信息行：时钟图标与标题状态点左对齐，调度、下次、运行时间、模型按需换行。
		ui.Row(c).FillWidth().Wrap().Gap(space6).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.Clock()).Size(13, 13).TextColor(t.TextMuted)
			components.Text(c, cronJobScheduleText(j)).FontSize(fontCaption).FontWeight(500)
			if j.Kind != backend.CronKindOnce {
				if s := fmtNextRun(j.NextRun); s != "" {
					components.Text(c, trText("· 下次 ")+s).FontSize(fontCaption).TextColor(t.TextMuted)
				}
			}
			if !j.LastRun.IsZero() {
				components.Text(c, trText("· 最近运行")+" "+j.LastRun.Format("2006-01-02 15:04")).
					FontSize(fontCaption).TextColor(t.TextMuted)
			}
			// 工作区绑定展示在元信息行：卡片上直接可见任务归属的目录。
			components.Text(c, trText("·")).FontSize(fontCaption).TextColor(t.TextMuted)
			wsLabel, wsPath, wsMissing := a.cronWorkspaceMeta(j.WorkspaceID)
			wsColor := t.TextMuted
			if wsMissing {
				wsColor = t.Warning
			}
			wsText := components.Text(c, trText("工作区")+" "+wsLabel).FontSize(fontCaption).TextColor(wsColor)
			if wsPath != "" {
				wsText.Tooltip(wsPath)
			}
			components.Text(c, trText("·")).FontSize(fontCaption).TextColor(t.TextMuted)
			model := a.resolvedDisplayModel(j.Model)
			modelLabel := trText("模型 ") + modelOptionLabel(model, a.model.defaultModel)
			modelColor := t.TextMuted
			if model == "" {
				modelLabel = trText("模型 ") + trText("未配置")
				modelColor = t.Warning
			} else if suffix := modelUnavailableSuffix(a.model.models, model); suffix != "" {
				modelLabel += suffix
				modelColor = t.Warning
			}
			components.Text(c, modelLabel).FontSize(fontCaption).TextColor(modelColor)
		})

		a.cronRunHistory(c, j)
	})
}

// cronWorkspaceMeta 返回任务绑定工作区的展示名、路径与异常标记。
// 空绑定或已删除的工作区以警示色显示，避免任务静默跑错/无法执行却看不出来。
func (a *chatApp) cronWorkspaceMeta(id string) (label, path string, missing bool) {
	if strings.TrimSpace(id) == "" {
		return trText("未绑定"), "", true
	}
	ws := a.workspaceByID(id)
	if ws == nil {
		return trText("不存在"), "", true
	}
	label = ws.Name
	if label == "" {
		label = workspaceBase(ws.Path)
	}
	return label, ws.Path, false
}

// cronJobActionButtons 渲染标题行右侧的高频操作：
// 运行中显示「停止」，空闲显示「立即运行」，另有启停开关与固定占位的「执行历史」；
// 统一用紧凑文字按钮保证可读性，低频的编辑/删除收在「⋯」菜单里。
func (a *chatApp) cronJobActionButtons(c *ui.Context, j backend.CronJob, acts cronJobActionsSet) {
	if acts.cancelRun {
		if btn := components.Button(c, trText("停止"), components.ButtonOutline); btn.Clicked() {
			if a.backend.CancelCronRun(j.ID) {
				// 取消只是发信号，回合在检查点才结束；运行态交由 CronEnd 清除，
				// 避免本地先删又被在途快照写回。
				a.pollSnapshotsAsync() // 运行历史即将新增一条「已取消」记录
			} else {
				a.showNotice(trText("取消失败：该任务当前没有运行中的执行"), false)
			}
		}
	} else if acts.runNow {
		if btn := components.Button(c, trText("立即运行"), components.ButtonOutline); btn.Clicked() {
			if a.backend.RunCronNow(j.ID) {
				// 本地即时置位运行态，并记录本次提交后的服务端版本水印：
				// 版本不足的在途快照不会把刚点亮的运行态抹掉。
				a.cron.running[j.ID] = true
				a.domains.running.markCommitted(a.backend.StateVersion())
				a.pollSnapshotsAsync()
			} else {
				a.showNotice(trText("未能触发：任务可能已被删除、正在执行或执行器已关闭"), false)
			}
		}
	}
	// 「执行历史」固定占位：没有历史时禁用而不是隐藏，保证各卡片操作按钮右对齐。
	hasRuns := len(a.cron.runs[j.ID]) > 0
	label := trText("执行历史")
	if hasRuns && a.cron.expanded[j.ID] {
		label = trText("收起历史")
	}
	btn := components.Button(c, label, components.ButtonGhost).Disabled(!hasRuns)
	if hasRuns {
		if btn.Clicked() {
			a.cron.expanded[j.ID] = !a.cron.expanded[j.ID]
		}
	} else {
		components.Tooltip(c, btn, trText("暂无执行记录"))
	}
}

// cronPauseSwitch 渲染启停开关（右开 = 启用，左关 = 停用）。
// 拨动后即时落盘并本地乐观更新，后端快照刷新以后端返回为准覆盖；失败时控件随快照回落。
func (a *chatApp) cronPauseSwitch(c *ui.Context, j backend.CronJob) {
	on := j.State != backend.CronStatePaused
	label := trText("启用 ") + clipText(j.Prompt, 20)
	// 提示描述点击后的动作：关闭时提示启用，开启时提示关闭。
	hint := trText("点击关闭")
	if !on {
		hint = trText("点击启用")
	}
	sw := ui.Switch(c, &on).Label(label).Shrink(0)
	components.Tooltip(c, sw, hint)
	if !sw.Changed() {
		return
	}
	paused := !on
	if a.backend.PauseCronJob(j.ID, paused) {
		next := backend.CronStateActive
		if paused {
			next = backend.CronStatePaused
		}
		a.updateJobLocal(j.ID, func(u *backend.CronJob) {
			u.State = next
		})
		a.pollSnapshotsAsync()
		return
	}
	if paused {
		a.showNotice(trText("停用失败：任务可能已被删除"), false)
	} else {
		a.showNotice(trText("启用失败：任务可能已被删除"), false)
	}
}

// cronStatusDotColor 返回标题行状态圆点的颜色：正常运行/完成用成功色，
// 运行中用强调色，停用弱化为次要文字色，错过用危险色。
func cronStatusDotColor(t *ui.Theme, kind cronJobStatusKind) ui.Color {
	switch kind {
	case cronStatusRunning:
		return t.Accent
	case cronStatusPaused:
		return t.TextMuted
	case cronStatusMissed:
		return t.Danger
	default:
		return t.Success
	}
}

// cronOverflowMenu 渲染卡片操作条右端的「⋯」菜单：
// 编辑任务（全字段表单）与删除任务（红色项，仍走二次确认）。
func (a *chatApp) cronOverflowMenu(c *ui.Context, j backend.CronJob) {
	cardMenuButton(c, func(m *ui.Menu) {
		if m.Item(trText("编辑任务")).Chosen() {
			a.openCronEditDialog(j)
		}
		if it := m.Item(trText("删除任务")).Danger(); it.Chosen() {
			name := cronJobScheduleText(j)
			a.askConfirm(trText("删除定时任务"),
				trText("将删除「")+name+" · "+clipText(j.Prompt, 40)+trText("」及其运行历史，此操作不可撤销。"),
				trText("删除"), func() {
					if a.backend.DeleteCronJob(j.ID) {
						for i := range a.cron.jobs {
							if a.cron.jobs[i].ID == j.ID {
								a.cron.jobs = append(a.cron.jobs[:i], a.cron.jobs[i+1:]...)
								break
							}
						}
						if a.cron.editOpen && a.cron.editID == j.ID {
							a.cancelCronEdit()
						}
						delete(a.cron.expanded, j.ID)
						a.clearCronRunState(j.ID)
						a.pollSnapshotsAsync()
					} else {
						a.showNotice(trText("删除失败：任务可能已被删除"), false)
					}
				})
		}
	})
}

// cronRunHistory 渲染运行历史列表：默认折叠不占空间，点「执行历史」展开最近
// 10 次运行的紧凑列表（状态、时间、耗时一行）；点某一条打开详情弹窗查看完整
// 输出或错误，列表本身保持紧凑不内联撑高卡片。
func (a *chatApp) cronRunHistory(c *ui.Context, j backend.CronJob) {
	t := c.Theme()
	runs := a.cron.runs[j.ID]
	if len(runs) == 0 || !a.cron.expanded[j.ID] {
		return
	}
	const maxRuns = 10
	n := min(len(runs), maxRuns)
	ui.Box(c).FillWidth().Height(1).Background(t.Border)
	ui.Column(c).FillWidth().Gap(space6).Children(func() {
		for _, r := range runs[:n] {
			run := r
			key := fmt.Sprintf("cron-run-%s-%d-%s", j.ID, run.StartedAt.UnixNano(), run.Status)
			ui.Box(c).Key(key).FillWidth().Radius(radiusSM).
				Background(t.Background.Mix(t.Text, .03)).Children(func() {
				summary := cronRunStatusText(run.Status) + " · " + run.StartedAt.Format("2006-01-02 15:04:05") + " · " +
					run.Duration.Truncate(time.Second).String()
				btn := ui.ButtonBase(c).Label(summary).FillWidth().MinWidth(0).
					Padding(space8, space10).Background(ui.Color{}).AlignItems(ui.Center).Gap(space8)
				btn.Children(func() {
					components.Badge(c, cronRunStatusText(run.Status),
						components.BadgeOptions{Tone: cronRunTone(run.Status)}).Shrink(0)
					components.Text(c, run.StartedAt.Format("2006-01-02 15:04:05")).
						FontSize(fontCaption).TextColor(t.TextMuted)
					components.Text(c, run.Duration.Truncate(time.Second).String()).
						FontSize(fontCaption).TextColor(t.TextMuted)
					ui.Box(c).Grow(1)
					components.Icon(c, lucide.ChevronRight).Size(13, 13).Shrink(0).TextColor(t.TextMuted)
				})
				if btn.Clicked() {
					if a.rejectOtherOrdinaryDialog(dialogCronRun) {
						return
					}
					a.cron.runView = cronRunDialogState{open: true, jobPrompt: j.Prompt, run: run}
				}
			})
		}
	})
}

// cronRunDialog 渲染单次执行记录详情弹窗：顶部展示任务内容、状态、开始时间与
// 耗时，正文限高滚动展示完整输出（失败时展示错误原因），底部提供关闭按钮。
func (a *chatApp) cronRunDialog(c *ui.Context) {
	st := &a.cron.runView
	t := c.Theme()
	closeDialog := func() { st.open = false }
	frameDialog(c, &st.open, dialogLG, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, trText("执行记录"), closeDialog)
			ui.Column(c).FillWidth().Gap(space6).Children(func() {
				if st.jobPrompt != "" {
					components.Text(c, st.jobPrompt).FontSize(fontSmall).TextColor(t.Text).
						SingleLine().Ellipsis("…").Tooltip(st.jobPrompt)
				}
				ui.Row(c).FillWidth().Wrap().Gap(space8).AlignItems(ui.Center).Children(func() {
					components.Badge(c, cronRunStatusText(st.run.Status),
						components.BadgeOptions{Tone: cronRunTone(st.run.Status)})
					components.Text(c, st.run.StartedAt.Format("2006-01-02 15:04:05")).
						FontSize(fontCaption).TextColor(t.TextMuted)
					components.Text(c, "· "+st.run.Duration.Truncate(time.Second).String()).
						FontSize(fontCaption).TextColor(t.TextMuted)
				})
			})
			ui.Box(c).FillWidth().Padding(space12, space14).Radius(radiusSM).
				Background(t.Background.Mix(t.Text, .03)).Border(1, t.Border).Children(func() {
				scrollView(c).
					FillWidth().MaxHeight(dialogBodyMaxHeight(c)).Children(func() {
					ui.Column(c).FillWidth().Gap(space8).Children(func() {
						if st.run.Output != "" {
							components.Text(c, st.run.Output).FontSize(fontSmall).TextColor(t.Text).Selectable()
						}
						if st.run.Error != "" {
							components.Text(c, trBackendText(st.run.Error)).
								FontSize(fontSmall).TextColor(t.Danger).Selectable()
						}
						if st.run.Output == "" && st.run.Error == "" {
							components.Text(c, trText("无输出内容")).FontSize(fontSmall).TextColor(t.TextMuted)
						}
					})
				})
			})
			dialogActions(c,
				dialogAction{
					label: trText("复制结果"), variant: components.ButtonSecondary, onClick: func() {
						body := st.run.Output
						if st.run.Error != "" {
							if body != "" {
								body += "\n"
							}
							body += trBackendText(st.run.Error)
						}
						a.copyText(body, trText("已复制执行结果"))
					},
				},
				dialogAction{label: trText("关闭"), variant: components.ButtonPrimary, onClick: closeDialog},
			)
		})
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
// 快照刷新以后端返回为准覆盖）。任务已不在列表时静默跳过。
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
