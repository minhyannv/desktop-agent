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
		return trText("进行中")
	case "completed":
		return trText("已完成")
	default:
		return trText("待处理")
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

// todoSection 渲染对话页输入框上方的可折叠待办条：收起显示条数与当前项预览，展开显示紧凑列表。
// 数据来自 todo_write（工具完成事件即时刷新 + 2 秒轮询兜底），按会话隔离并随回合摘要落盘；
// 无待办时不占空间。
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

	// 标题行：折叠开关 + 待办计数 + 进行中预览（整体是输入区上方的极简条）。
	ui.Column(c).FillWidth().Gap(space8).Children(func() {
		ui.Row(c).FillWidth().Gap(space8).AlignItems(ui.Center).Children(func() {
			label := fmt.Sprintf(trText("待办 · %d 项"), len(a.snapshots.todos))
			if a.todoExpanded {
				label = trText("收起待办")
			}
			if btn := components.Button(c, label, components.ButtonGhost); btn.Clicked() {
				a.todoExpanded = !a.todoExpanded
			}
			if current != "" {
				components.Text(c, trText("进行中：")+current).
					FontSize(fontCaption).TextColor(t.TextMuted).Grow(1)
			} else {
				components.Text(c, fmt.Sprintf(trText("进行中 %d 项"), inProgress)).
					FontSize(fontCaption).TextColor(t.TextMuted).Grow(1)
			}
		})
	})

	if !a.todoExpanded {
		return
	}

	// 用待办内容作 Key：删除条目后剩余项身份与列表滚动、展开状态保持稳定。
	a.lists.planList.Key = func(i int) any { return a.snapshots.todos[i].Content }
	components.List(c, &a.lists.planList, len(a.snapshots.todos), func(i int) {
		todo := a.snapshots.todos[i]
		ui.Box(c).Padding(space8, space12).Radius(radiusMD).Background(t.Surface).Border(1, t.Border).Children(func() {
			ui.Row(c).Gap(space8).AlignItems(ui.Center).Children(func() {
				components.Text(c, todo.Content).FontSize(fontCaption).Grow(1).Selectable()
				components.Badge(c, todoStatusText(todo.Status), components.BadgeOptions{
					Tone: todoBadgeTone(todo.Status),
				})
			})
		})
	}).Height(150).Gap(space4)
}
