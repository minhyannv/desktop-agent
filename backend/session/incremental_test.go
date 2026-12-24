package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/plan"

	"github.com/openai/openai-go/v3"
)

func readLogLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		return nil
	}
	text := strings.TrimSuffix(string(data), "\n")
	return strings.Split(text, "\n")
}

// 追加消息/回合时只增量写新增记录，不重写整份会话文件。
func TestSaveAppendsOnlyDelta(t *testing.T) {
	s := NewStore(t.TempDir())
	id := NewSessionID()
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("第一回合"),
		openai.AssistantMessage("第一回答"),
	}
	turns := []TurnSummary{{Prompt: "第一回合", Final: "第一回答", Todos: []plan.Todo{}}}
	if err := s.Save(id, msgs, turns); err != nil {
		t.Fatalf("首次保存失败: %v", err)
	}
	path := filepath.Join(s.dir, id, sessionLogName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if lines := readLogLines(t, path); len(lines) != 3 {
		t.Fatalf("首次保存应写 2 条消息 + 1 条回合记录，实际 %d 行", len(lines))
	}

	// 相同内容重复保存不应改动文件。
	if err := s.Save(id, msgs, turns); err != nil {
		t.Fatalf("重复保存失败: %v", err)
	}
	sameInfo, _ := os.Stat(path)
	afterSame, _ := os.ReadFile(path)
	if !os.SameFile(beforeInfo, sameInfo) || string(afterSame) != string(before) {
		t.Fatal("无变化保存不应重写文件")
	}

	msgs = append(msgs, openai.UserMessage("第二回合"), openai.AssistantMessage("第二回答"))
	turns = append(turns, TurnSummary{Prompt: "第二回合", Final: "第二回答", Todos: []plan.Todo{}})
	if err := s.Save(id, msgs, turns); err != nil {
		t.Fatalf("追加保存失败: %v", err)
	}
	afterInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(beforeInfo, afterInfo) {
		t.Error("追加保存应就地追加，而不是整文件替换")
	}
	if !strings.HasPrefix(string(after), string(before)) {
		t.Error("追加保存不应改写已有日志前缀")
	}
	lines := readLogLines(t, path)
	if len(lines) != 6 { // 4 条消息 + 2 条回合
		t.Fatalf("追加后应有 6 行记录，实际 %d 行", len(lines))
	}
	if !strings.HasPrefix(lines[3], `{"type":"message","data":`) || !strings.HasPrefix(lines[5], `{"type":"turn","data":`) {
		t.Errorf("新增记录类型不符: %q / %q", lines[3], lines[5])
	}

	gotMsgs, gotTurns := NewStore(s.dir).Load(id)
	if len(gotMsgs) != 4 || len(gotTurns) != 2 || gotTurns[1].Prompt != "第二回合" {
		t.Errorf("重启后读取不一致: msgs=%d turns=%+v", len(gotMsgs), gotTurns)
	}
}

// 截断（编辑历史）或压缩改写前缀时必须整文件重写，不能继续追加残留旧内容。
func TestSaveRewritesAfterHistoryChange(t *testing.T) {
	s := NewStore(t.TempDir())
	id := NewSessionID()
	oldMsgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("保留"),
		openai.UserMessage("old-tail"),
		openai.AssistantMessage("old-answer"),
	}
	oldTurns := []TurnSummary{
		{Prompt: "保留", Final: "a", Todos: []plan.Todo{}},
		{Prompt: "old-tail", Final: "old-answer", Todos: []plan.Todo{}},
	}
	if err := s.Save(id, oldMsgs, oldTurns); err != nil {
		t.Fatal(err)
	}

	newMsgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("保留"),
		openai.UserMessage("compacted"),
	}
	newTurns := []TurnSummary{{Prompt: "保留", Final: "a", Todos: []plan.Todo{}}}
	if err := s.Save(id, newMsgs, newTurns); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.dir, id, sessionLogName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "old-tail") || strings.Contains(string(data), "old-answer") {
		t.Errorf("重写后不应残留旧消息: %s", data)
	}
	if !strings.Contains(string(data), "compacted") {
		t.Errorf("重写后应包含新消息: %s", data)
	}
	if lines := readLogLines(t, path); len(lines) != 3 {
		t.Fatalf("重写后应为 2 条消息 + 1 条回合，实际 %d 行", len(lines))
	}
	gotMsgs, gotTurns := s.Load(id)
	if len(gotMsgs) != 2 || len(gotTurns) != 1 {
		t.Fatalf("重写后读取不一致: msgs=%d turns=%d", len(gotMsgs), len(gotTurns))
	}
}

// 崩溃留下的未换行半条尾记录应被忽略；下次保存整写清理，避免后续追加粘在坏行后。
func TestSaveRecoversTruncatedTail(t *testing.T) {
	s := NewStore(t.TempDir())
	id := "s-tail"
	path := filepath.Join(s.dir, id, sessionLogName)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	good := `{"type":"message","data":{"role":"user","content":"完整"}}` + "\n"
	partial := `{"type":"message","data":{"role":"user","content":"半条`
	if err := os.WriteFile(path, []byte(good+partial), 0o600); err != nil {
		t.Fatal(err)
	}
	msgs, turns := s.Load(id)
	if len(msgs) != 1 || len(turns) != 0 {
		t.Fatalf("应恢复完整前缀并忽略半条尾行: msgs=%d turns=%d", len(msgs), len(turns))
	}

	msgs = append(msgs, openai.UserMessage("新消息"))
	if err := s.Save(id, msgs, nil); err != nil {
		t.Fatalf("修复保存失败: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "半条") {
		t.Errorf("整写后不应残留半条尾行: %q", data)
	}
	if !strings.HasSuffix(string(data), "\n") {
		t.Errorf("日志应以换行结尾: %q", data)
	}
	if lines := readLogLines(t, path); len(lines) != 2 {
		t.Fatalf("修复后应有 2 条完整消息，实际 %d 行", len(lines))
	}
}

// 残留的旧版 session.json 不参与读取、不触发迁移也不阻止新日志写入。
func TestLegacySessionFileIgnored(t *testing.T) {
	s := NewStore(t.TempDir())
	id := "s-legacy"
	dir := filepath.Join(s.dir, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := `{"messages":[{"role":"user","content":"旧问题"}],"turns":[{"prompt":"旧问题","final":"旧回答","todos":[]}]}`
	legacyPath := filepath.Join(dir, "session.json")
	if err := os.WriteFile(legacyPath, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	if msgs, turns := s.Load(id); len(msgs) != 0 || len(turns) != 0 {
		t.Fatalf("不应加载旧版 session.json: msgs=%d turns=%d", len(msgs), len(turns))
	}
	if err := s.Save(id, []openai.ChatCompletionMessageParamUnion{openai.UserMessage("新问题")}, []TurnSummary{{Prompt: "新问题", Todos: []plan.Todo{}}}); err != nil {
		t.Fatalf("存在残留旧文件时保存新日志应成功: %v", err)
	}
	if data, err := os.ReadFile(legacyPath); err != nil || string(data) != legacy {
		t.Fatalf("旧文件不应被删除或改写: data=%q err=%v", data, err)
	}
	msgs, turns := NewStore(s.dir).Load(id)
	if len(msgs) != 1 || len(turns) != 1 || turns[0].Prompt != "新问题" {
		t.Fatalf("重启后只应读到 session.jsonl: msgs=%d turns=%+v", len(msgs), turns)
	}
}
