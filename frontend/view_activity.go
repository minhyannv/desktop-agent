// view_activity.go：共享空状态组件。
// 活动不再有独立的数据源或全局弹层：后端 AgentEvent 经 handleEvent 单一入口
// 分发，会话内活动就地渲染为对话流（工具卡 + 系统提示行），cron 运行态/结果
// 即时更新定时任务面板，后台任务的启动/完成也追加到对话流系统提示行；
// 侧栏底部只保留「运行中」运行指示（主回合 / 后台），不再维护
// activity 旁路镜像与活动详情弹层。
package frontend

import (
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
)

// emptyState 渲染空状态：居中图标 + 一句话 + 填充动作。
func emptyState(c *ui.Context, icon *ui.SVG, text, actionLabel string, onAction func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(10).
		Padding(24, 16).Children(func() {
		components.Icon(c, icon).Size(32, 32).TextColor(t.TextMuted)
		components.Text(c, text).FontSize(13).TextColor(t.TextMuted)
		if actionLabel != "" {
			if components.Button(c, actionLabel, components.ButtonSecondary).Clicked() {
				onAction()
			}
		}
	})
}
