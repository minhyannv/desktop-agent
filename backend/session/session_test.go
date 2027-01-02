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

// session.jsonl 是权威日志：恢复必须使用同一份一致的消息与回合摘要，
// 目录里的无关残留文件不参与读取。
func TestSnapshotIsAuthoritative(t *testing.T) {
	s := NewStore(t.TempDir())
	id := NewSessionID()
	msgs := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("问题")}
	turns := []TurnSummary{{
		Items: []TurnItem{
			{Kind: TurnItemKindUser, Text: "问题"},
			{Kind: TurnItemKindThinking, Text: "先分析再回答"},
			{Kind: TurnItemKindTool, Step: &TurnStep{Action: "read_file", Status: "completed"}},
			{Kind: TurnItemKindUser, Text: "补充"},
		},
		Final: "答案", Result: "done",
		Todos: []plan.Todo{{Content: "待办", Status: "completed"}},
	}}
	if err := s.Save(id, msgs, turns); err != nil {
		t.Fatalf("持久化失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, id, sessionLogName)); err != nil {
		t.Fatalf("应写出增量日志: %v", err)
	}

	// 模拟残留垃圾文件：读取必须只认 session.jsonl。
	if err := os.WriteFile(filepath.Join(s.dir, id, "messages.jsonl"), []byte("{broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotMsgs, gotTurns := s.Load(id)
	if len(gotMsgs) != 1 || len(gotTurns) != 1 {
		t.Fatalf("应从 session.jsonl 恢复一致快照，msgs=%d turns=%d", len(gotMsgs), len(gotTurns))
	}
	if gotTurns[0].Final != "答案" || len(gotTurns[0].ToolSteps()) != 1 || len(gotTurns[0].Todos) != 1 {
		t.Errorf("回合摘要不一致: %+v", gotTurns[0])
	}
}

// 备份失败时仍应保持降级并拒绝覆盖原文件（备份错误不能放行写盘）。
func TestLoadCorruptSessionBackupFailureStillDegrades(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	id := NewSessionID()
	path := filepath.Join(dir, id, sessionLogName)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocker := path + ".corrupt"
	if err := os.MkdirAll(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocker, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Load(id)
	if err := s.Save(id, nil, nil); err == nil {
		t.Fatal("备份失败仍应保持降级并拒绝覆盖")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "{broken\n" {
		t.Errorf("原文件不应被覆盖: %q, %v", data, err)
	}
}

// 回合摘要必须完整往返工具步骤、系统行与计划快照，
// 否则重启后只剩 Prompt/Final，失败原因与待办条全丢。
func TestTurnSummaryRoundTrip(t *testing.T) {
	in := TurnSummary{
		Items: []TurnItem{
			{Kind: TurnItemKindUser, Text: "问题"},
			{Kind: TurnItemKindThinking, Text: "先分析再回答"},
			{Kind: TurnItemKindNotice, Text: "上下文已压缩"},
			{Kind: TurnItemKindTool, Step: &TurnStep{Action: "read_file", Detail: "main.go", Output: "ok", Status: "completed"}},
			{Kind: TurnItemKindUser, Text: "运行中补充"},
		},
		Final:  "答案",
		Result: "done",
		Todos:  []plan.Todo{{Content: "整理代码", Status: "completed"}},
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out TurnSummary
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	steps := out.ToolSteps()
	if len(steps) != 1 || steps[0].Action != "read_file" || steps[0].Status != "completed" {
		t.Errorf("工具步骤 = %+v", steps)
	}
	if notices := out.NoticeTexts(); len(notices) != 1 || notices[0] != "上下文已压缩" {
		t.Errorf("系统行 = %+v", notices)
	}
	if got := out.UserTexts(); len(got) != 2 || got[0] != "问题" || got[1] != "运行中补充" {
		t.Errorf("提示词 = %q", got)
	}
	if len(out.Items) != 5 || out.Items[1].Kind != TurnItemKindThinking || out.Items[2].Kind != TurnItemKindNotice || out.Items[3].Step == nil {
		t.Errorf("时间线顺序未完整往返: %+v", out.Items)
	}
	if out.Items[1].Text != "先分析再回答" {
		t.Errorf("思考内容 = %q", out.Items[1].Text)
	}
	if len(out.Todos) != 1 || out.Todos[0].Status != "completed" {
		t.Errorf("计划快照 = %+v", out.Todos)
	}
}

func TestLoadIndexReturnsCopy(t *testing.T) {
	s := NewStore(t.TempDir())
	s.UpdateIndex("s-1", "标题", 0)

	got := s.LoadIndex()
	got[0].Title = "被调用方改掉"

	if again := s.LoadIndex(); again[0].Title != "标题" {
		t.Fatalf("调用方修改返回值污染了缓存: %+v", again)
	}
}

// TestDeleteIndexReportsFoundForLastSession 断言删除最后一个会话仍报告 found=true，found 表示 id 是否存在。
func TestDeleteIndexReportsFoundForLastSession(t *testing.T) {
	s := NewStore(t.TempDir())
	s.UpdateIndex("s-1", "唯一会话", 0)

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
	s.UpdateIndex("s-2", "保留会话", 0)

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

// 用户重命名：去空白、拒绝空标题、截断超长、只改目标会话且落盘。
func TestSetTitleRenamesPersistedSession(t *testing.T) {
	s := NewStore(t.TempDir())
	id := NewSessionID()
	s.UpdateIndex(id, "首回合标题", 0)
	if !s.SetTitle(id, "  手动改名  ") {
		t.Fatal("已存在的会话应允许重命名")
	}
	metas := s.LoadIndex()
	if len(metas) != 1 || metas[0].Title != "手动改名" {
		t.Fatalf("重命名未落盘: %+v", metas)
	}
	if s.SetTitle(id, "   ") {
		t.Error("空白标题应被拒绝")
	}
	if s.SetTitle("missing", "x") {
		t.Error("不存在的会话应返回 false")
	}
	long := strings.Repeat("长", maxSessionTitleRunes+5)
	if !s.SetTitle(id, long) {
		t.Fatal("超长标题应截断而非拒绝")
	}
	if got := []rune(s.LoadIndex()[0].Title); len(got) != maxSessionTitleRunes {
		t.Errorf("超长标题应截断到 %d 字符，实际 %d", maxSessionTitleRunes, len(got))
	}
	// 重新打开 Store 模拟重启，确认改名已持久化。
	if again := NewStore(s.dir).LoadIndex(); len(again) != 1 || len([]rune(again[0].Title)) != maxSessionTitleRunes {
		t.Errorf("重命名应持久化: %+v", again)
	}
}

// 自动标题随 UpdateIndex 刷新；手动重命名过的标题不被覆盖，旧索引缺字段按自动标题处理。
func TestUpdateIndexRefreshesAutoTitleButKeepsManualTitle(t *testing.T) {
	s := NewStore(t.TempDir())
	id := NewSessionID()
	s.UpdateIndex(id, "原首回合标题", 0)
	s.UpdateIndex(id, "新首回合标题", 0)
	if got := s.LoadIndex()[0].Title; got != "新首回合标题" {
		t.Fatalf("自动标题应随更新变化，got %q", got)
	}
	if !s.SetTitle(id, "手动标题") {
		t.Fatal("重命名应成功")
	}
	s.UpdateIndex(id, "再次更新的标题", 0)
	if got := s.LoadIndex()[0].Title; got != "手动标题" {
		t.Errorf("手动标题不应被自动标题覆盖，got %q", got)
	}

	// 旧索引缺 titleManual 字段：按非手动处理，后续自动标题可覆盖。
	legacyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacyDir, "index.json"),
		[]byte(`[{"id":"old-1","title":"旧自动标题","updatedAt":1}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := NewStore(legacyDir)
	legacy.UpdateIndex("old-1", "新自动标题", 0)
	if got := legacy.LoadIndex()[0].Title; got != "新自动标题" {
		t.Errorf("缺 titleManual 的旧索引应按自动标题覆盖，got %q", got)
	}
}

// 会话 ID 必须是单一路径段：损坏索引里的 .. 等 ID 不能读写/删除数据目录之外的文件。
func TestSessionIDPathTraversalRejected(t *testing.T) {
	root := t.TempDir()
	s := NewStore(filepath.Join(root, ".sessions"))
	victim := filepath.Join(root, "victim")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(victim, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"..", ".", "../victim", "a/b", `a\\b`, "x\x00y"} {
		if err := s.Save(bad, nil, nil); err == nil {
			t.Errorf("Save(%q) 应拒绝非法会话 ID", bad)
		}
		s.Remove(bad)
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("Remove(%q) 破坏了越界目录: %v", bad, err)
		}
		if err := s.RecoverSession(bad); err == nil {
			t.Errorf("RecoverSession(%q) 应拒绝非法 ID", bad)
		}
	}
	// 损坏索引中的非法 ID 在加载时过滤。
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	idx := `[{"id":"../victim","title":"evil","updatedAt":2},{"id":"s-good","title":"ok","updatedAt":1}]`
	if err := os.WriteFile(filepath.Join(s.dir, "index.json"), []byte(idx), 0o600); err != nil {
		t.Fatal(err)
	}
	s2 := NewStore(filepath.Join(root, ".sessions"))
	metas := s2.LoadIndex()
	if len(metas) != 1 || metas[0].ID != "s-good" {
		t.Errorf("非法索引 ID 应被过滤: %+v", metas)
	}
}
