package frontend

import (
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// conversationScrollState 保存对话列表状态。
// 使用 MyGo List 的 FollowEnd 跟随末尾：新增内容、行高变化、滚轮上滑退出跟随与滚回底部恢复跟踪
// 由列表引擎在布局阶段统一处理，避免业务层每帧改写滚动偏移而吞掉滚轮缓动或打断流式输出时的上滑。
type conversationScrollState struct {
	list    ui.ListState
	started bool
}

// revealEnd 让对话滚到底部并恢复末尾跟随，用于发送消息、立即发送等用户主动把新回合加入时间线的场景。
func (s *conversationScrollState) revealEnd() {
	s.list.ScrollToEnd()
}

// conversation 渲染对话滚动区：整个时间线作为单行列表，固定末尾跟随并保留标准滚动条 gutter。
func (a *chatApp) conversation(c *ui.Context, content func(*ui.Context)) ui.Element {
	st := &a.chat.conv
	st.list.FollowEnd = true
	return ui.Column(c).FillWidth().Grow(1).MinHeight(0).MinWidth(0).Children(func() {
		scrollFollowList(c, &st.list, 1, func(int) {
			ui.Column(c).FillWidth().MinWidth(0).Shrink(0).AlignItems(ui.Center).Padding(22, 20).Children(func() {
				ui.Column(c).FillWidth().MaxWidth(pageWidth).MinWidth(0).Gap(48).Children(func() {
					if content != nil {
						content(c)
					}
				})
			})
		}).FillWidth().Grow(1).MinHeight(0)

		// AtEnd 读取上一帧布局结果；首帧抑制按钮，避免初始贴底前闪一下。
		atEnd := st.list.AtEnd()
		if !st.started {
			st.started = true
			atEnd = true
		}
		if !atEnd {
			jumpLabel := trText("回到底部")
			b := components.Button(c, "", components.ButtonSecondary).Label(jumpLabel).Absolute().
				Attach(ui.AnchorBottom, ui.AnchorBottom).Margin(c.Theme().Space(2)).Size(28, 28).Padding(0).Radius(14)
			b.Children(func() { components.Icon(c, lucide.ArrowDown).Size(14, 14) })
			components.Tooltip(c, b, jumpLabel)
			if b.Clicked() {
				st.list.ScrollToEnd()
				c.Invalidate()
			}
		}
	})
}
