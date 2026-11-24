package agent

import (
	"os"
	"path/filepath"
	"testing"

	"desktop-agent/backend/tools"

	"github.com/openai/openai-go/v3"
)

// session.json 是权威整体快照：恢复必须使用同一份一致的消息与回合摘要，
// 目录里的无关残留文件不参与读取。
func TestSessionSnapshotIsAuthoritative(t *testing.T) {
	dir := t.TempDir()
	a := &Agent{}
	msgs := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("问题")}
	turns := []TurnSummary{{
		Prompt: "问题", Final: "答案", Result: "done",
		Steps: []TurnStep{{Action: "read_file", Status: "completed"}},
		Todos: []tools.Todo{{Content: "待办", Status: "completed"}},
	}}
	if err := a.persistSession(msgs, turns, dir); err != nil {
		t.Fatalf("持久化失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "session.json")); err != nil {
		t.Fatalf("应写出整体快照: %v", err)
	}

	// 模拟残留垃圾文件：读取必须只认 session.json
	if err := os.WriteFile(filepath.Join(dir, "messages.jsonl"), []byte("{broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotMsgs, gotTurns := a.loadSessionDir(dir)
	if len(gotMsgs) != 1 || len(gotTurns) != 1 {
		t.Fatalf("应从 session.json 恢复一致快照，msgs=%d turns=%d", len(gotMsgs), len(gotTurns))
	}
	if gotTurns[0].Final != "答案" || len(gotTurns[0].Steps) != 1 || len(gotTurns[0].Todos) != 1 {
		t.Errorf("回合摘要不一致: %+v", gotTurns[0])
	}
}
