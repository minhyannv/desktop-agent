package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/plan"

	"github.com/openai/openai-go/v3"
)

// session.json 是权威整体快照：恢复必须使用同一份一致的消息与回合摘要，
// 目录里的无关残留文件不参与读取。
func TestSnapshotIsAuthoritative(t *testing.T) {
	s := NewStore(t.TempDir())
	id := NewSessionID()
	msgs := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("问题")}
	turns := []TurnSummary{{
		Prompt: "问题", Final: "答案", Result: "done", Thinking: "先分析再回答",
		Steps:  []TurnStep{{Action: "read_file", Status: "completed"}},
		Steers: []string{"补充"},
		Todos:  []plan.Todo{{Content: "待办", Status: "completed"}},
	}}
	if err := s.Save(id, msgs, turns); err != nil {
		t.Fatalf("持久化失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, id, "session.json")); err != nil {
		t.Fatalf("应写出整体快照: %v", err)
	}

	// 模拟残留垃圾文件：读取必须只认 session.json。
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
		Prompt:   "问题",
		Final:    "答案",
		Result:   "done",
		Thinking: "先分析再回答",
		Steps:    []TurnStep{{Action: "read_file", Detail: "main.go", Output: "ok", Status: "completed"}},
		Notices:  []string{"上下文已压缩"},
		Steers:   []string{"运行中补充"},
		Todos:    []plan.Todo{{Content: "整理代码", Status: "completed"}},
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
	if len(out.Steers) != 1 || out.Steers[0] != "运行中补充" {
		t.Errorf("引导消息 = %+v", out.Steers)
	}
	if out.Thinking != "先分析再回答" {
		t.Errorf("思考内容 = %q", out.Thinking)
	}
	if len(out.Todos) != 1 || out.Todos[0].Status != "completed" {
		t.Errorf("计划快照 = %+v", out.Todos)
	}
}

func TestLoadIndexReturnsCopy(t *testing.T) {
	s := NewStore(t.TempDir())
	s.UpdateIndex("s-1", "标题")

	got := s.LoadIndex()
	got[0].Title = "被调用方改掉"

	if again := s.LoadIndex(); again[0].Title != "标题" {
		t.Fatalf("调用方修改返回值污染了缓存: %+v", again)
	}
}

// TestDeleteIndexReportsFoundForLastSession 断言删除最后一个会话仍报告 found=true，found 表示 id 是否存在。
func TestDeleteIndexReportsFoundForLastSession(t *testing.T) {
	s := NewStore(t.TempDir())
	s.UpdateIndex("s-1", "唯一会话")

	if !s.DeleteIndex("s-1") {
		t.Fatal("删除已存在的会话应报告 found=true")
	}
	if got := s.LoadIndex(); len(got) != 0 {
		t.Fatalf("索引应清空，实际 %+v", got)
	}
}

// TestDeleteIndexReportsMissingID 断言删除不存在的 id 报告 found=false 且不改写索引。
func TestDeleteIndexReportsMissingID(t *testing.T) {
	s := NewStore(t.TempDir())
	s.UpdateIndex("s-2", "保留会话")

	if s.DeleteIndex("missing") {
		t.Fatal("删除不存在的会话不应报告 found=true")
	}
	if got := s.LoadIndex(); len(got) != 1 || got[0].ID != "s-2" {
		t.Fatalf("索引文件不应被改写，实际 %+v", got)
	}
}

// 空计划必须写成 []（不被 omitempty 丢掉），切到空会话时才能清掉上次的待办条。
func TestTurnSummaryEmptyTodosPersists(t *testing.T) {
	data, err := json.Marshal(TurnSummary{Todos: []plan.Todo{}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"todos":[]`) {
		t.Errorf("空计划应落盘为 []，实际 %s", data)
	}
}
