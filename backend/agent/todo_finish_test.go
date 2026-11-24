package agent

import (
	"strings"
	"testing"

	"desktop-agent/backend/tools"
)

func TestUnfinishedTodoReminder(t *testing.T) {
	newAgent := func(todos ...tools.Todo) *Agent {
		store := tools.NewTodoStore()
		store.Set(todos)
		return &Agent{todos: store}
	}

	t.Run("无 todo 放行", func(t *testing.T) {
		got := unfinishedTodoReminder(newAgent(), &turnState{})
		if got != "" {
			t.Errorf("空 todo 不该提醒: %q", got)
		}
	})

	t.Run("nil store 放行", func(t *testing.T) {
		if got := unfinishedTodoReminder(&Agent{}, &turnState{}); got != "" {
			t.Errorf("nil store 不该提醒: %q", got)
		}
	})

	t.Run("全部完成放行", func(t *testing.T) {
		ag := newAgent(
			tools.Todo{Content: "做完了", Status: "completed"},
			tools.Todo{Content: "也做完了", Status: "completed"},
		)
		if got := unfinishedTodoReminder(ag, &turnState{}); got != "" {
			t.Errorf("全 completed 不该提醒: %q", got)
		}
	})

	t.Run("未完成项提醒并列出内容", func(t *testing.T) {
		ag := newAgent(
			tools.Todo{Content: "写测试", Status: "completed"},
			tools.Todo{Content: "修 bug", Status: "in_progress"},
			tools.Todo{Content: "发版", Status: "pending"},
		)
		got := unfinishedTodoReminder(ag, &turnState{})
		if got == "" {
			t.Fatal("有未完成项应提醒")
		}
		for _, want := range []string{"修 bug", "in_progress", "发版", "pending", "todo_write"} {
			if !strings.Contains(got, want) {
				t.Errorf("提醒缺少 %q: %q", want, got)
			}
		}
		if strings.Contains(got, "写测试") {
			t.Errorf("已完成项不该出现在提醒里: %q", got)
		}
	})

	t.Run("达上限放行", func(t *testing.T) {
		ag := newAgent(tools.Todo{Content: "没做完", Status: "pending"})
		st := &turnState{todoFinishNags: maxTodoFinishNags}
		if got := unfinishedTodoReminder(ag, st); got != "" {
			t.Errorf("到达提醒上限应放行: %q", got)
		}
	})

	t.Run("上限前最后一次仍提醒", func(t *testing.T) {
		ag := newAgent(tools.Todo{Content: "没做完", Status: "pending"})
		st := &turnState{todoFinishNags: maxTodoFinishNags - 1}
		if got := unfinishedTodoReminder(ag, st); got == "" {
			t.Error("未达上限仍应提醒")
		}
	})
}
