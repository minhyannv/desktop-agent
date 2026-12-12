// view_plan.go：待办条 —— agent 用 todo_write 工具维护的任务计划，
// 内嵌在对话页输入区上方（可折叠），不单独占导航菜单。
package frontend

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
)

// todoStatusText 将待办状态转为中文文案。
func todoStatusText(status string) string {
	switch status {
	case "in_progress":
		return "进行中"
	case "completed":
		return "已完成"
	default:
		return "待处理"
	}
}

// todoBadgeTone 返回待办状态徽标的色调。
func todoBadgeTone(status string) components.BadgeTone {
	switch status {
	case "in_progress":
		return components.BadgeAccent
	case "completed":
		return components.BadgeSuccess
	default:
		return components.BadgeNeutral
	}
}

// todoSection 渲染对话页输入框上方的可折叠待办条（左上方）：
// 收起时一行（条数 + 当前进行中项预览），展开时显示紧凑待办列表。
// 数据来自 agent 的 todo_write 工具写入（工具完成事件即时刷新 + 2 秒轮询兜底）；
// 计划按会话隔离并随回合摘要落盘，重启/切换会话后自动还原；
// 侧栏底部常驻「计划 已完成/总数」入口，离开对话页也能看到进度。
// 无待办时不占任何空间。
func (a *chatApp) todoSection(c *ui.Context) {
	t := c.Theme()
	if len(a.snapshots.todos) == 0 {
		return
	}
	inProgress := 0
	var current string
	for _, todo := range a.snapshots.todos {
		if todo.Status == "in_progress" {
			inProgress++
			if current == "" {
				current = todo.Content
			}
		}
	}

	// 标题行：折叠开关 + 待办计数 + 进行中预览（整体是输入区上方的极简条）
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			label := fmt.Sprintf("待办 · %d 项", len(a.snapshots.todos))
			if a.todoExpanded {
				label = "收起待办"
			}
			if btn := components.Button(c, label, components.ButtonGhost); btn.Clicked() {
				a.todoExpanded = !a.todoExpanded
			}
			if current != "" {
				components.Text(c, "进行中："+current).
					FontSize(fontCaption).TextColor(t.TextMuted).Grow(1)
			} else {
				components.Text(c, fmt.Sprintf("进行中 %d 项", inProgress)).
					FontSize(fontCaption).TextColor(t.TextMuted).Grow(1)
			}
		})
	})

	if !a.todoExpanded {
		return
	}

	// Key 用待办内容本身：条目删除后剩余项的 Key 不变，列表滚动与
	// 展开状态按内容跟随迁移；带下标的旧 Key 会在删除首条时整体错位。
	a.lists.planList.Key = func(i int) any { return a.snapshots.todos[i].Content }
	components.List(c, &a.lists.planList, len(a.snapshots.todos), func(i int) {
		todo := a.snapshots.todos[i]
		ui.Box(c).Padding(8, 12).Radius(10).Background(t.Surface).Border(1, t.Border).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				components.Text(c, todo.Content).FontSize(fontCaption).Grow(1).Selectable()
				components.Badge(c, todoStatusText(todo.Status), components.BadgeOptions{
					Tone: todoBadgeTone(todo.Status),
				})
			})
		})
	}).Height(150).Gap(4)
}
