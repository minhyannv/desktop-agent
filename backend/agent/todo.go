package agent

import (
	"fmt"
	"log/slog"
	"strings"
)

// maxTodoFinishNags 是「回合末仍有未完成 todo」时最多强制模型继续的轮数。
// todo 设计为回合内完成：模型给出最终文本但 todo 未收尾时注入提醒要求继续，
// 超过上限则放行，防止模型反复无视提醒导致回合无法结束。
const maxTodoFinishNags = 3

// unfinishedTodoReminder 在回合给出最终文本时检查 todo 收尾情况。
// 返回空串表示放行；否则返回提醒文本：列出未完成项，要求调用 todo_write 收尾。
// 无 todo 或全部完成、以及到达提醒上限时放行，避免回合无法结束。
// st 只读其 todoFinishNags，自增由调用方完成，便于独立测试。
func unfinishedTodoReminder(a *Agent, st *turnState) string {
	if a.todos == nil {
		return ""
	}
	// 工具被用户禁用时不能提醒模型调用它
	if a.cfg != nil && !a.cfg.IsToolEnabled("todo_write") {
		return ""
	}
	todos := a.todos.Snapshot()
	if len(todos) == 0 {
		return ""
	}
	var unfinished []string
	for _, todo := range todos {
		if todo.Status == "completed" {
			continue
		}
		unfinished = append(unfinished, fmt.Sprintf("- %s (%s)", todo.Content, todo.Status))
	}
	if len(unfinished) == 0 {
		return ""
	}
	if st.todoFinishNags >= maxTodoFinishNags {
		slog.Warn("todo: unfinished at turn end, nag limit reached",
			"nags", st.todoFinishNags, "unfinished", len(unfinished))
		return ""
	}
	return "Your turn is about to end but the following todos are not completed. " +
		"Finish them (or remove items you decided not to do) by calling todo_write before replying to the user:\n" +
		strings.Join(unfinished, "\n")
}
