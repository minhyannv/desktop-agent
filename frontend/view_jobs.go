package frontend

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// jobsView 渲染后台 shell 任务面板：列出由 bash 后台模式启动的任务，
// 支持展开查看输出与终止运行中的任务。
func (a *chatApp) jobsView(c *ui.Context) {
	t := c.Theme()
	jobs := a.snapshots.jobs
	running := 0
	for _, j := range jobs {
		if j.Status == backend.JobStatusRunning {
			running++
		}
	}
	pageLayout(c, func() {
		pageHeader(c, a.tr("后台任务"), fmt.Sprintf("%d 个任务（%d 运行中）", len(jobs), running), nil)
		components.Text(c, "在 bash 中设置 background=true 可让长命令在后台持续运行；任务输出与状态每 2 秒刷新。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		if len(jobs) == 0 {
			emptyState(c, lucide.Terminal(), a.tr("暂无后台任务"), "让模型运行长时间命令（如 dev server、构建）时会出现在这里。", "", nil)
			return
		}
		components.ScrollView(c, components.ScrollViewOptions{}).
			FillWidth().Grow(1).Gap(space8).Children(func() {
			for _, j := range jobs {
				j := j
				ui.Box(c).FillWidth().Padding(cardPadY, cardPadX).Radius(cardRadius).
					Background(t.Surface).Border(1, t.Border).Gap(space4).Children(func() {
					ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Icon(c, lucide.Terminal()).Size(14, 14).TextColor(t.TextMuted)
						components.Text(c, j.ID).FontSize(fontCaption).TextColor(t.TextMuted)
						components.Text(c, j.Command).FontSize(fontSmall).Bold().Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						tone := components.BadgeNeutral
						label := j.Status
						switch j.Status {
						case backend.JobStatusRunning:
							tone = components.BadgeAccent
							label = a.tr("运行中")
						case backend.JobStatusExited:
							tone = components.BadgeSuccess
							label = a.tr("已完成")
						case backend.JobStatusFailed:
							tone = components.BadgeDanger
							label = fmt.Sprintf("失败(exit %d)", j.ExitCode)
						case backend.JobStatusKilled:
							tone = components.BadgeWarning
							label = a.tr("已终止")
						}
						components.Badge(c, label, components.BadgeOptions{Tone: tone})
						expandLabel := a.tr("展开输出")
						if a.jobExpanded[j.ID] {
							expandLabel = a.tr("收起输出")
						}
						if btn := components.Button(c, expandLabel, components.ButtonGhost); btn.Clicked() {
							a.jobExpanded[j.ID] = !a.jobExpanded[j.ID]
						}
						if j.Status == backend.JobStatusRunning {
							if btn := components.Button(c, a.tr("终止"), components.ButtonGhost); btn.Clicked() {
								id := j.ID
								a.askConfirm("终止后台任务", "将终止任务 "+id+" 及其子进程，此操作不可撤销。", "终止", func() {
									if !a.backend.KillJob(id) {
										a.showNotice("终止失败：任务不存在", false)
										return
									}
									a.pollSnapshotsAsync()
								})
							}
						}
					})
					ui.Row(c).FillWidth().Gap(controlGap).AlignItems(ui.Center).Children(func() {
						components.Text(c, fmtTime(time.Unix(j.StartedAt, 0))).FontSize(fontCaption).TextColor(t.TextMuted)
						if j.Dir != "" {
							components.Text(c, j.Dir).FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						}
					})
					if a.jobExpanded[j.ID] && j.Output != "" {
						ui.Box(c).FillWidth().Padding(space8, space10).Radius(radiusSM).
							Background(t.Background.Mix(t.Text, .03)).Children(func() {
							ui.Text(c, j.Output).FontSize(fontCaption).Selectable()
						})
					}
				})
			}
		})
	})
}
