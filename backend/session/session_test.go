package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/tools"

	"github.com/openai/openai-go/v3"
)

// session.json 是权威整体快照：恢复必须使用同一份一致的消息与回合摘要，
// 目录里的无关残留文件不参与读取。
func TestSnapshotIsAuthoritative(t *testing.T) {
	s := NewStore(t.TempDir())
	id := NewSessionID()
	msgs := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("问题")}
	turns := []TurnSummary{{
		Prompt: "问题", Final: "答案", Result: "done",
		Steps: []TurnStep{{Action: "read_file", Status: "completed"}},
		Todos: []tools.Todo{{Content: "待办", Status: "completed"}},
	}}
	if err := s.Save(id, msgs, turns); err != nil {
		t.Fatalf("持久化失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, id, "session.json")); err != nil {
		t.Fatalf("应写出整体快照: %v", err)
	}

	// 模拟残留垃圾文件：读取必须只认 session.json
	if err := os.WriteFile(filepath.Join(s.dir, id, "messages.jsonl"), []byte("{broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotMsgs, gotTurns := s.Load(id)
	if len(gotMsgs) != 1 || len(gotTurns) != 1 {
		t.Fatalf("应从 session.json 恢复一致快照，msgs=%d turns=%d", len(gotMsgs), len(gotTurns))
	}
	if gotTurns[0].Final != "答案" || len(gotTurns[0].Steps) != 1 || len(gotTurns[0].Todos) != 1 {
		t.Errorf("回合摘要不一致: %+v", gotTurns[0])
	}
}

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
