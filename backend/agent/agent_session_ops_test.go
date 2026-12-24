package agent

import (
	"strings"
	"testing"

	"desktop-agent/backend/plan"
	"desktop-agent/backend/session"

	"github.com/openai/openai-go/v3"
)

func TestFindTurnStartIndexExplicitAndBoundsChecked(t *testing.T) {
	msgs := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("hi"),
		openai.AssistantMessage("a1"),
		openai.UserMessage("hi"),
		openai.AssistantMessage("a2"),
		openai.UserMessage("hi\n\nmore"),
	}
	turns := []session.TurnSummary{
		{Prompt: "hi", MsgIndex: 0},
		{Prompt: "hi", MsgIndex: 2},
		{Prompt: "hi", MsgIndex: 4},
	}
	if got, err := findTurnStartIndex(msgs, turns, 1); err != nil || got != 2 {
		t.Fatalf("第 2 个重复 prompt 回合应按显式 MsgIndex 定位到 2: got=%d err=%v", got, err)
	}
	// MsgIndex 无效（如被压缩置 -1）必须报错而不是乱猜文本位置。
	turns[1].MsgIndex = -1
	if _, err := findTurnStartIndex(msgs, turns, 1); err == nil || !strings.Contains(err.Error(), "无法定位") {
		t.Fatalf("MsgIndex=-1 应报无法定位: err=%v", err)
	}
}

func TestSessionStateReplaceMessagesRemapsIndicesByPointer(t *testing.T) {
	s := &SessionState{}
	u0 := openai.UserMessage("第一问")
	a0 := openai.AssistantMessage("第一答")
	u2 := openai.UserMessage("第二问")
	a2 := openai.AssistantMessage("第二答")
	msgs := []openai.ChatCompletionMessageParamUnion{u0, a0, u2, a2}
	s.Bind("s1", msgs, []session.TurnSummary{
		{Prompt: "第一问", MsgIndex: 0, Todos: []plan.Todo{}},
		{Prompt: "第二问", MsgIndex: 2, Todos: []plan.Todo{}},
	})

	// 模拟 L4 压缩：用一条摘要替换前缀，原样保留第二条回合的尾部消息（OfUser 指针不变）。
	compacted := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("[Compacted]\n\n摘要"), u2, a2}
	s.ReplaceMessages(compacted)
	turns := s.Turns()
	if turns[0].MsgIndex != -1 {
		t.Errorf("被压缩移出的第一回合应标为 -1: %+v", turns[0])
	}
	if turns[1].MsgIndex != 1 {
		t.Errorf("保留的第二回合应按指针重映射到下标 1: %+v", turns[1])
	}

	// 截断未被压缩的当前回合仍可正常定位其用户消息。
	if idx, err := findTurnStartIndex(s.Messages(), turns, 1); err != nil || idx != 1 {
		t.Errorf("压缩后存活回合应仍能按新下标定位: idx=%d err=%v", idx, err)
	}
}

func TestTurnSummaryPersistsStructuredAttachmentsAndCleanPrompt(t *testing.T) {
	dir := t.TempDir()
	store := session.NewStore(dir)
	ag := &Agent{sessions: store, todos: plan.NewStore()}
	ag.bindSession("s-att", nil, nil)

	// 非视觉模型图片降级后缀下，展示 prompt 仍为用户原始输入且 MsgIndex 精确指向入史消息。
	atts := []Attachment{{Name: "pic.png", ImageDataURL: "data:image/png;base64,AAAA", Path: "/tmp/pic.png"}}
	um, _ := buildUserMessage("看看这张图", atts, false)
	st := &turnState{status: turnDone, userMsg: um, attachments: attachmentPaths(atts)}
	ag.msgsAppend(um)
	ag.saveSession(st, "看看这张图")

	turns := ag.HistoryTurns()
	if len(turns) != 1 || turns[0].Prompt != "看看这张图" {
		t.Fatalf("TurnSummary.Prompt 应为纯用户输入: %+v", turns)
	}
	if len(turns[0].Attachments) != 1 || turns[0].Attachments[0] != "/tmp/pic.png" || turns[0].MsgIndex != 0 {
		t.Fatalf("附件路径与 MsgIndex 未写入摘要: %+v", turns[0])
	}
	// 磁盘重载后结构与下标保持一致，编辑可截断。
	ag2 := &Agent{sessions: session.NewStore(dir), todos: plan.NewStore()}
	msgs, loadedTurns := ag2.sessions.Load("s-att")
	ag2.bindSession("s-att", msgs, loadedTurns)
	if got := ag2.HistoryTurns(); len(got) != 1 || got[0].Attachments[0] != "/tmp/pic.png" || got[0].MsgIndex != 0 {
		t.Fatalf("重启后摘要附件/下标不一致: %+v", got)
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
