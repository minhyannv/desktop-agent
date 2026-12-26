package frontend

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// changesSection 渲染对话页输入框上方的「本会话变更」条：只展示当前会话内
// write_file / edit_file 产生的变更，支持展开 unified diff 与单条回滚。
// 收起时只保留摘要行，不占用对话空间；无变更时不渲染。
func (a *chatApp) changesSection(c *ui.Context) {
	changes := a.snapshots.changes
	if len(changes) == 0 {
		return
	}
	t := c.Theme()
	label := fmt.Sprintf("本会话变更 · %d 项", len(changes))
	if a.changesExpanded {
		label = fmt.Sprintf("收起变更 · %d 项", len(changes))
	}
	ui.Column(c).FillWidth().Gap(space8).Children(func() {
		ui.Row(c).FillWidth().Gap(space8).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.FileDiff()).Size(14, 14).Shrink(0).TextColor(t.TextMuted)
			if btn := components.Button(c, a.tr(label), components.ButtonGhost); btn.Clicked() {
				a.changesExpanded = !a.changesExpanded
			}
			components.Text(c, "最近："+changes[0].Path).
				FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).MinWidth(0).
				SingleLine().Ellipsis("…")
		})
		if !a.changesExpanded {
			return
		}
		components.ScrollView(c, components.ScrollViewOptions{}).
			FillWidth().MaxHeight(260).Children(func() {
			ui.Column(c).FillWidth().Gap(space6).Children(func() {
				for i := range changes {
					a.changeRow(c, changes[i])
				}
			})
		})
	})
}

// changeRow 渲染单条文件变更：路径、操作类型、大小与时间，可展开 diff 或回滚。
func (a *chatApp) changeRow(c *ui.Context, ch backend.FileChange) {
	t := c.Theme()
	ui.Box(c).Key("change-row-"+ch.ID).FillWidth().Padding(space8, space10).
		Radius(radiusMD).Background(t.Surface).Border(1, t.Border).Gap(space4).Children(func() {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			op := "写入"
			if ch.Op == "edit" {
				op = "编辑"
			}
			components.Badge(c, a.tr(op), components.BadgeOptions{Tone: components.BadgeNeutral})
			components.Text(c, ch.Path).FontSize(fontSmall).Bold().Grow(1).MinWidth(0).
				SingleLine().Ellipsis("…")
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
						delete(a.changeExpanded, id)
						a.snapshots.changes = nonNilSlice(a.backend.ListFileChanges())
						a.domains.session.markCommitted(a.backend.StateVersion())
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
}
