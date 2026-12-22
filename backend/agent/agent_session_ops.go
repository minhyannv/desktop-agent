package agent

import (
	"fmt"
	"strings"

	"desktop-agent/backend/session"

	"github.com/openai/openai-go/v3"
)

// userMessageText 提取 user 消息中的纯文本（字符串或 content parts 中的文本部分）。
func userMessageText(m openai.ChatCompletionMessageParamUnion) string {
	if m.OfUser == nil {
		return ""
	}
	if s := m.OfUser.Content.OfString; s.Valid() {
		return s.Value
	}
	var parts []string
	for _, p := range m.OfUser.Content.OfArrayOfContentParts {
		if p.OfText != nil && p.OfText.Text != "" {
			parts = append(parts, p.OfText.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// promptMatchesUserMessage 判断回合摘要里的展示 prompt 是否对应用户消息文本：
// 附件回合的展示 prompt 是消息文本的前缀（后接内嵌文本附件块）。
func promptMatchesUserMessage(prompt, msgText string) bool {
	return msgText == prompt || strings.HasPrefix(msgText, prompt+"\n") || strings.HasPrefix(msgText, prompt+"\n\n")
}

// findTurnStartIndex 从后往前定位指定回合的用户消息下标。
// 通过「后续回合的 prompt 依次向前匹配」处理重复 prompt 的情况；
// 若历史已被压缩导致定位失败，返回中文错误提示。
func findTurnStartIndex(msgs []openai.ChatCompletionMessageParamUnion, turns []session.TurnSummary, turnIndex int) (int, error) {
	if turnIndex < 0 || turnIndex >= len(turns) {
		return 0, fmt.Errorf("回合序号无效")
	}
	limit := len(msgs)
	searchBefore := func(prompt string) (int, bool) {
		for i := limit - 1; i >= 0; i-- {
			if msgs[i].OfUser != nil && promptMatchesUserMessage(prompt, userMessageText(msgs[i])) {
				return i, true
			}
		}
		return -1, false
	}
	for ti := len(turns) - 1; ti > turnIndex; ti-- {
		idx, ok := searchBefore(turns[ti].Prompt)
		if !ok {
			return 0, fmt.Errorf("历史已压缩，无法定位该回合")
		}
		limit = idx
	}
	idx, ok := searchBefore(turns[turnIndex].Prompt)
	if !ok {
		return 0, fmt.Errorf("历史已压缩，无法定位该回合")
	}
	return idx, nil
}

// TruncateForEdit 把当前会话截断到指定回合之前（保留该回合之前的消息与摘要），
// 供前端编辑用户消息后重新提交。回合进行中返回错误。
func (a *Agent) TruncateForEdit(turnIndex int) error {
	if a.turnActive.Load() {
		return fmt.Errorf("回合进行中，无法编辑历史消息")
	}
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
	}
	a.bindSession(id, msgs, turns)
	return nil
}

// BranchSession 从指定回合创建分支会话（包含该回合及其之前的所有内容），
// 切换为新会话并返回新会话 ID。回合进行中返回错误。
func (a *Agent) BranchSession(turnIndex int) (string, error) {
	if a.turnActive.Load() {
		return "", fmt.Errorf("回合进行中，无法创建分支")
	}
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
