package agent

import (
	"desktop-agent/backend/tools"
	"encoding/json"
	"strings"
	"testing"
)

// 回合摘要必须完整往返工具步骤、系统行与计划快照，
// 否则重启后只剩 Prompt/Final，失败原因与待办条全丢。
func TestTurnSummaryRoundTrip(t *testing.T) {
	in := TurnSummary{
		Prompt:  "问题",
		Final:   "答案",
		Result:  "done",
		Steps:   []TurnStep{{Action: "read_file", Detail: "main.go", Output: "ok", Status: "completed"}},
		Notices: []string{"上下文已压缩"},
		Todos:   []tools.Todo{{Content: "整理代码", Status: "completed"}},
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out TurnSummary
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Steps) != 1 || out.Steps[0].Action != "read_file" || out.Steps[0].Status != "completed" {
		t.Errorf("工具步骤 = %+v", out.Steps)
	}
	if len(out.Notices) != 1 || out.Notices[0] != "上下文已压缩" {
		t.Errorf("系统行 = %+v", out.Notices)
	}
	if len(out.Todos) != 1 || out.Todos[0].Status != "completed" {
		t.Errorf("计划快照 = %+v", out.Todos)
	}
}

// 空计划必须写成 []（而不是被 omitempty 丢掉）：切到空会话时才能清掉上次的待办条。
// 落盘数据缺该字段时反序列化为 nil（不覆盖内存计划）。
func TestTurnSummaryEmptyTodosVsMissing(t *testing.T) {
	data, err := json.Marshal(TurnSummary{Todos: []tools.Todo{}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"todos":[]`) {
		t.Errorf("空计划应落盘为 []，实际 %s", data)
	}
	var missing TurnSummary
	if err := json.Unmarshal([]byte(`{"prompt":"old","final":"x"}`), &missing); err != nil {
		t.Fatal(err)
	}
	if missing.Todos != nil {
		t.Errorf("缺字段的 Todos 应为 nil，实际 %+v", missing.Todos)
	}
}
