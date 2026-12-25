package agent

import (
	"fmt"

	"desktop-agent/backend/session"

	"github.com/openai/openai-go/v3"
)

// findUserMsgIndex 按 OfUser 指针身份在消息列表中定位用户消息下标；找不到返回 -1。
func findUserMsgIndex(msgs []openai.ChatCompletionMessageParamUnion, ptr *openai.ChatCompletionUserMessageParam) int {
	if ptr == nil {
		return -1
	}
	for i, m := range msgs {
		if m.OfUser == ptr {
			return i
		}
	}
	return -1
}

// findTurnStartIndex 按 TurnSummary.MsgIndex 显式定位指定回合的用户消息下标。
// 若该消息已被压缩移出历史（MsgIndex < 0）或位置不再指向 user 消息，返回中文错误提示。
func findTurnStartIndex(msgs []openai.ChatCompletionMessageParamUnion, turns []session.TurnSummary, turnIndex int) (int, error) {
	if turnIndex < 0 || turnIndex >= len(turns) {
		return 0, fmt.Errorf("回合序号无效")
	}
	idx := turns[turnIndex].MsgIndex
	if idx < 0 || idx >= len(msgs) || msgs[idx].OfUser == nil {
		return 0, fmt.Errorf("历史已压缩，无法定位该回合")
	}
	return idx, nil
}

// TruncateForEdit 把当前会话截断到指定回合之前（保留该回合之前的消息与摘要），
// 供前端编辑用户消息后重新提交。回合进行中返回错误。
func (a *Agent) TruncateForEdit(turnIndex int) error {
	if !a.tryBeginSessionSwitch() {
		return fmt.Errorf("回合进行中，无法编辑历史消息")
	}
	defer a.endSessionSwitch()
	msgs := a.msgsSnapshot()
	turns := a.turnsSnapshot()
	start, err := findTurnStartIndex(msgs, turns, turnIndex)
	if err != nil {
		return err
	}
	msgs = trimDanglingToolUse(msgs[:start])
	turns = turns[:turnIndex]
	id := a.currentSessionID()
	if err := a.sessions.Save(id, msgs, turns); err != nil {
		return fmt.Errorf("保存会话失败：%w", err)
	}
	if len(turns) > 0 {
		a.sessions.UpdateIndex(id, session.Title(turns[0].Prompt))
	} else {
		a.sessions.UpdateIndex(id, "新对话")
	}
	a.bindSession(id, msgs, turns)
	return nil
}

// BranchSession 从指定回合创建分支会话（包含该回合及其之前的所有内容），
// 切换为新会话并返回新会话 ID。回合进行中返回错误。
func (a *Agent) BranchSession(turnIndex int) (string, error) {
	if !a.tryBeginSessionSwitch() {
		return "", fmt.Errorf("回合进行中，无法创建分支")
	}
	defer a.endSessionSwitch()
	msgs := a.msgsSnapshot()
	turns := a.turnsSnapshot()
	if turnIndex < 0 || turnIndex >= len(turns) {
		return "", fmt.Errorf("回合序号无效")
	}
	// 分支截止到下一个回合的用户消息之前；最后一个回合则包含全部消息。
	end := len(msgs)
	if turnIndex+1 < len(turns) {
		next, err := findTurnStartIndex(msgs, turns, turnIndex+1)
		if err != nil {
			return "", err
		}
		end = next
	}
	branchMsgs := trimDanglingToolUse(append([]openai.ChatCompletionMessageParamUnion(nil), msgs[:end]...))
	branchTurns := append([]session.TurnSummary(nil), turns[:turnIndex+1]...)
	id := session.NewSessionID()
	if err := a.sessions.Save(id, branchMsgs, branchTurns); err != nil {
		return "", fmt.Errorf("保存分支会话失败：%w", err)
	}
	title := session.Title(branchTurns[0].Prompt)
	if title == "" {
		title = "分支会话"
	}
	a.sessions.UpdateIndex(id, title)
	a.triggerSessionEnd("other")
	a.bindSession(id, branchMsgs, branchTurns)
	a.triggerSessionStart("resume")
	return id, nil
}
