package frontend

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// changesView 渲染文件变更审阅面板：列出 write_file / edit_file 产生的变更，
// 支持展开 unified diff 与一键回滚；虚拟列表按记录 ID 绑定稳定 Key（展开状态存 changeExpanded 映射）。
func (a *chatApp) changesView(c *ui.Context) {
	t := c.Theme()
	changes := a.snapshots.changes
	widePageLayout(c, func() {
		pageHeader(c, a.tr("文件变更"), fmt.Sprintf("%d 条变更", len(changes)), func() {
			if len(changes) > 0 {
				if btn := components.Button(c, a.tr("清空记录"), components.ButtonOutline); btn.Clicked() {
					a.askConfirm("清空文件变更", "将清空变更记录与备份（不会改动文件内容），此操作不可撤销。", "清空", func() {
						a.backend.ClearFileChanges()
						a.pollSnapshotsAsync()
					})
				}
			}
		})
		components.Text(c, "记录模型通过 write_file / edit_file 修改的文件，可展开查看 diff 并回滚到修改前内容。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		if len(changes) == 0 {
			emptyState(c, lucide.FileDiff(), a.tr("暂无文件变更"), "模型写入或修改工作区文件后会出现在这里。", "", nil)
			return
		}
		a.lists.changeList.Key = func(i int) any { return changes[i].ID }
		components.List(c, &a.lists.changeList, len(changes), func(i int) {
			ch := changes[i]
			ui.Box(c).FillWidth().Padding(cardPadY, cardPadX).Radius(cardRadius).
				Background(t.Surface).Border(1, t.Border).Gap(space4).Children(func() {
				ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					components.Icon(c, lucide.FileDiff()).Size(14, 14).TextColor(t.TextMuted)
					op := "写入"
					if ch.Op == "edit" {
						op = "编辑"
					}
					components.Badge(c, op, components.BadgeOptions{Tone: components.BadgeNeutral})
					components.Text(c, ch.Path).FontSize(fontSmall).Bold().Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					expandLabel := a.tr("查看 diff")
					if a.changeExpanded[ch.ID] {
						expandLabel = a.tr("收起 diff")
					}
					if btn := components.Button(c, expandLabel, components.ButtonGhost); btn.Clicked() {
						a.changeExpanded[ch.ID] = !a.changeExpanded[ch.ID]
					}
					if btn := components.Button(c, a.tr("回滚"), components.ButtonGhost); btn.Clicked() {
						id := ch.ID
						path := ch.Path
						a.askConfirm("回滚文件变更", "将把 "+path+" 恢复到这次修改前的内容，此操作不可撤销。", "回滚", func() {
							var err error
							runAsync(a, "ui.rollbackChange", func() {
								err = a.backend.RollbackFileChange(id)
							}, func() {
								if err != nil {
									a.showNotice("回滚失败："+err.Error(), false)
									return
								}
								a.showNotice("已回滚："+path, true)
								a.pollSnapshotsAsync()
							})
						})
					}
				})
				ui.Row(c).FillWidth().Gap(controlGap).AlignItems(ui.Center).Children(func() {
					components.Text(c, fmtTime(time.UnixMilli(ch.Time))).FontSize(fontCaption).TextColor(t.TextMuted)
					components.Text(c, fmt.Sprintf("%d → %d 字节", ch.BeforeSize, ch.AfterSize)).
						FontSize(fontCaption).TextColor(t.TextMuted)
				})
				if a.changeExpanded[ch.ID] {
					diff := ch.Diff
					if diff == "" {
						diff = "（无 diff 预览）"
					}
					ui.Box(c).FillWidth().Padding(space8, space10).Radius(radiusSM).
						Background(t.Background.Mix(t.Text, .03)).Children(func() {
						ui.Text(c, diff).FontSize(fontCaption).Selectable()
					})
				}
			})
		}).Grow(1).Gap(space8)
	})
}
