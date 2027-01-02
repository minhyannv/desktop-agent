package agent

import (
	"testing"

	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"

	"github.com/openai/openai-go/v3"
)

func TestSessionStateReplaceMessagesReplacesHistory(t *testing.T) {
	s := &SessionState{}
	u0 := openai.UserMessage("第一问")
	a0 := openai.AssistantMessage("第一答")
	u2 := openai.UserMessage("第二问")
	a2 := openai.AssistantMessage("第二答")
	msgs := []openai.ChatCompletionMessageParamUnion{u0, a0, u2, a2}
	s.Bind("s1", msgs, []session.TurnSummary{
		{Items: []session.TurnItem{{Kind: session.TurnItemKindUser, Text: "第一问"}}, Todos: []plan.Todo{}},
		{Items: []session.TurnItem{{Kind: session.TurnItemKindUser, Text: "第二问"}}, Todos: []plan.Todo{}},
	})

	// 模拟 L4 压缩：用一条摘要替换前缀，原样保留第二条回合的尾部消息。
	compacted := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("[Compacted]\n\n摘要"), u2, a2}
	s.ReplaceMessages(compacted)
	got := s.Messages()
	if len(got) != 3 || got[0].OfUser == nil || got[1].OfUser != u2.OfUser || got[2].OfAssistant == nil {
		t.Fatalf("替换后的历史与预期不一致: %+v", got)
	}
	if turns := s.Turns(); len(turns) != 2 || len(turns[0].UserTexts()) != 1 || turns[0].UserTexts()[0] != "第一问" || len(turns[1].UserTexts()) != 1 || turns[1].UserTexts()[0] != "第二问" {
		t.Errorf("替换消息不应改动回合摘要: %+v", turns)
	}
}

func TestTurnSummaryPersistsStructuredAttachmentsAndCleanPrompt(t *testing.T) {
	dir := t.TempDir()
	store := session.NewStore(dir)
	ag := &Agent{sessions: store, todos: plan.NewStore()}
	ag.bindSession("s-att", nil, nil)

	// 展示 prompt 保持用户原始输入，附件路径写入回合摘要。
	atts := []Attachment{{Name: "pic.png", ImageDataURL: "data:image/png;base64,AAAA", Path: "/tmp/pic.png"}}
	um, _, err := buildUserMessage("看看这张图", atts, true)
	if err != nil {
		t.Fatalf("buildUserMessage: %v", err)
	}
	st := &turnState{status: turnDone, attachments: attachmentPaths(atts)}
	ag.msgsAppend(um)
	ag.saveSession(st, "看看这张图")

	turns := ag.HistoryTurns()
	if len(turns) != 1 || len(turns[0].UserTexts()) != 1 || turns[0].UserTexts()[0] != "看看这张图" {
		t.Fatalf("TurnSummary.Items 应含纯用户输入: %+v", turns)
	}
	if len(turns[0].Attachments) != 1 || turns[0].Attachments[0] != "/tmp/pic.png" {
		t.Fatalf("附件路径未写入摘要: %+v", turns[0])
	}
	// 磁盘重载后结构与附件保持一致。
	ag2 := &Agent{sessions: session.NewStore(dir), todos: plan.NewStore()}
	msgs, loadedTurns := ag2.sessions.Load("s-att")
	ag2.bindSession("s-att", msgs, loadedTurns)
	if got := ag2.HistoryTurns(); len(got) != 1 || got[0].Attachments[0] != "/tmp/pic.png" {
		t.Fatalf("重启后摘要附件不一致: %+v", got)
	}
}

// 回合运行权与会话切换占位互斥：任一占位生效时另一方必须立即失败，释放后恢复可用。
func TestTurnAndSessionSwitchMutualExclusion(t *testing.T) {
	a := &Agent{}
	if !a.tryBeginSessionSwitch() {
		t.Fatal("初始应允许会话切换占位")
	}
	if a.tryBeginSessionSwitch() {
		t.Error("会话切换未结束时不得再次占位")
	}
	if a.tryBeginTurn() {
		t.Error("会话切换占位期间不得抢占回合执行权")
	}
	a.endSessionSwitch()

	if !a.tryBeginTurn() {
		t.Fatal("切换结束后应允许开始回合")
	}
	if a.tryBeginTurn() {
		t.Error("回合进行中不得重复开始第二个回合")
	}
	if a.tryBeginSessionSwitch() {
		t.Error("回合进行中不得开始会话切换")
	}
	a.endTurn()

	if !a.tryBeginSessionSwitch() {
		t.Error("回合结束后应恢复允许会话切换")
	}
	a.endSessionSwitch()
}
