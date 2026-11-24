package agent

// 四层压缩流水线
// L1: snipCompact 裁剪中间消息
// L2: microCompact 旧工具结果替换为占位符
// L3: toolResultBudget 大结果持久化到磁盘
// L4: compactHistory LLM 完整摘要
// Emergency: reactiveCompact API 报 prompt_too_long 时的应急
// Agent.Run 中的实际执行顺序：L3 → L1 → L2，仍超限则 L4

import (
	"bytes"
	"desktop-agent/backend/fileutil"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/openai/openai-go/v3"
)

// 压缩流水线常量
const (
	contextLimit       = 50000  // 超过此字节数触发 L4 完整摘要
	keepRecent         = 3      // L2 保留最近 N 个工具结果不压缩
	persistThreshold   = 30000  // L3 超过此字节数的工具结果持久化到磁盘
	maxMessages        = 50     // L1 超过此消息数触发裁剪
	budgetMaxBytes     = 200000 // L3 工具结果总字节数预算
	maxReactiveRetries = 1      // 应急压缩最大重试次数
)

// estimateSize 估算消息列表的 JSON 序列化大小（字节）。
func estimateSize(messages []openai.ChatCompletionMessageParamUnion) int {
	data, _ := json.Marshal(messages)
	return len(data)
}

// messageHasToolCalls 判断消息是否包含工具调用。
func messageHasToolCalls(m openai.ChatCompletionMessageParamUnion) bool {
	return m.OfAssistant != nil && len(m.OfAssistant.ToolCalls) > 0
}

// isToolResultMessage 判断消息是否为工具结果消息。
func isToolResultMessage(m openai.ChatCompletionMessageParamUnion) bool {
	return m.OfTool != nil
}

// toolContent 从 tool 消息里提取字符串内容。
func toolContent(m openai.ChatCompletionMessageParamUnion) string {
	if m.OfTool == nil {
		return ""
	}
	if m.OfTool.Content.OfString.Valid() {
		return m.OfTool.Content.OfString.Value
	}
	return ""
}

// alignTailToBatchStart 把 tail 切点对齐到 tool 批次边界：切点落在批次
// 中间的 result 上时回退到批次起点（assistant），使整个批次
// （assistant + 全部 result）完整进入 tail；切点不在 result 上时保持不变。
// 不对齐会产生孤儿消息：tail 开头留下无 tool_calls 的 result，API 一律
// 400 拒绝（多 result 批次是常态，不能只按单格判定）。
func alignTailToBatchStart(messages []openai.ChatCompletionMessageParamUnion, idx int) int {
	if idx <= 0 || idx >= len(messages) || !isToolResultMessage(messages[idx]) {
		return idx
	}
	for idx > 0 && isToolResultMessage(messages[idx-1]) {
		idx--
	}
	if idx > 0 && messageHasToolCalls(messages[idx-1]) {
		idx-- // 纳入批次 assistant
	}
	return idx
}

// snipCompact L1: 裁剪中间消息，保留 head 3 + tail，不切断 tool_use→tool_result 对。
func snipCompact(messages []openai.ChatCompletionMessageParamUnion, maxMsgs int) []openai.ChatCompletionMessageParamUnion {
	if len(messages) <= maxMsgs {
		return messages
	}
	keepHead := 3
	keepTail := maxMsgs - 3
	headEnd := keepHead
	tailStart := len(messages) - keepTail

	// 切点必须落在 tool 批次边界（assistant tool_calls + 其全部 result 为一个
	// 不可分割单元），否则产生孤儿消息：保留区留下无 result 的 tool_use，或
	// tail 开头留下无 tool_calls 的 tool_result —— API 一律 400 拒绝。
	// 多 tool_calls 批次（一次并行调用 N 个工具）是常态，不能只按单格判定。
	//
	// 头部 [0, headEnd)：切点在批次 assistant 上 → 向后吞全部 result（批次进保留区）；
	// 切点在批次 result 上且批次跨过切点 → 整个批次移出保留区（headEnd 回退到 assistant）。
	if headEnd > 0 && isToolResultMessage(messages[headEnd-1]) {
		p := headEnd - 1
		for p > 0 && isToolResultMessage(messages[p-1]) {
			p-- // 向前找批次起点（第一条 result）
		}
		if p > 0 && messageHasToolCalls(messages[p-1]) {
			p-- // 批次 assistant
		}
		if headEnd < len(messages) && isToolResultMessage(messages[headEnd]) {
			headEnd = p // 批次被切点拦腰切断：整个批次移出保留区
		}
	} else if headEnd > 0 && messageHasToolCalls(messages[headEnd-1]) {
		for headEnd < len(messages) && isToolResultMessage(messages[headEnd]) {
			headEnd++
		}
	}
	// 尾部 [tailStart, len)：切点对齐批次边界，整个批次
	// （连续 result + assistant）纳入 tail。
	tailStart = alignTailToBatchStart(messages, tailStart)
	if headEnd >= tailStart {
		return messages
	}
	snipped := tailStart - headEnd

	out := make([]openai.ChatCompletionMessageParamUnion, 0, headEnd+1+len(messages)-tailStart)
	out = append(out, messages[:headEnd]...)
	out = append(out, openai.UserMessage(fmt.Sprintf("[snipped %d messages]", snipped)))
	out = append(out, messages[tailStart:]...)
	return out
}

// microCompact L2: 旧工具结果替换为占位符，保留最近 keepRecent 个。
func microCompact(messages []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	var indices []int
	for i, m := range messages {
		if m.OfTool != nil {
			indices = append(indices, i)
		}
	}
	if len(indices) <= keepRecent {
		return messages
	}

	for _, idx := range indices[:len(indices)-keepRecent] {
		if len(toolContent(messages[idx])) > 120 {
			messages[idx] = openai.ToolMessage(
				"[Earlier tool result compacted. Re-run if needed.]",
				messages[idx].OfTool.ToolCallID,
			)
		}
	}
	return messages
}

// persistLargeOutput L3: 将大工具结果持久化到磁盘，返回占位符引用。
func (a *Agent) persistLargeOutput(toolUseID, output string) string {
	if len(output) <= persistThreshold {
		return output
	}
	// toolUseID 来自 LLM 响应，同样按不可信输入规整成文件名片段，
	// 避免含分隔符的 ID 把工具输出写到目录外。
	path := filepath.Join(a.toolResultsDir, sanitizeJobID(toolUseID)+".txt")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := fileutil.WriteFile(path, []byte(output)); err != nil {
			slog.Warn("compact: persist large output failed", "error", err)
			return output // 落盘失败就保留原文，别返回指向不存在文件的占位符
		}
	}
	preview := output
	if len(preview) > 2000 {
		preview = preview[:2000]
	}
	return fmt.Sprintf("<persisted-output>\nFull output: %s\nPreview:\n%s\n</persisted-output>", path, preview)
}

// toolResultBudget L3: 按大小排序持久化工具结果，直到总大小在预算内。
func (a *Agent) toolResultBudget(messages []openai.ChatCompletionMessageParamUnion, maxBytes int) []openai.ChatCompletionMessageParamUnion {
	start := len(messages)
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].OfTool == nil {
			break
		}
		start = i
	}
	if start == len(messages) {
		return messages
	}

	indices := make([]int, 0, len(messages)-start)
	total := 0
	for i := start; i < len(messages); i++ {
		indices = append(indices, i)
		total += len(toolContent(messages[i]))
	}
	if total <= maxBytes {
		return messages
	}

	sort.Slice(indices, func(i, j int) bool {
		return len(toolContent(messages[indices[i]])) > len(toolContent(messages[indices[j]]))
	})

	for _, idx := range indices {
		if total <= maxBytes {
			break
		}
		content := toolContent(messages[idx])
		if len(content) <= persistThreshold {
			continue
		}
		tid := messages[idx].OfTool.ToolCallID
		newContent := a.persistLargeOutput(tid, content)
		total = total - len(content) + len(newContent)
		messages[idx] = openai.ToolMessage(newContent, tid)
	}
	return messages
}

// writeTranscript 保存完整 transcript 到 .transcripts/ 目录（0600 + 原子写）。
func (a *Agent) writeTranscript(messages []openai.ChatCompletionMessageParamUnion) string {
	path := filepath.Join(a.transcriptDir, fmt.Sprintf("transcript_%d.jsonl", time.Now().Unix()))
	var buf bytes.Buffer
	for _, m := range messages {
		data, err := json.Marshal(m)
		if err != nil {
			continue
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}
	if err := fileutil.WriteFile(path, buf.Bytes()); err != nil {
		slog.Warn("compact: transcript persist failed", "error", err)
		return ""
	}
	return path
}

// summarizeHistory L4: 用 LLM 生成对话历史的完整摘要。
// 失败返回错误向上传播：调用方保证「压缩失败 = 保留原历史」的失败安全语义，
// 绝不能把 "(summary error: ...)" 这类占位文本当成摘要替换掉全部对话。
func (a *Agent) summarizeHistory(messages []openai.ChatCompletionMessageParamUnion) (string, error) {
	data, _ := json.Marshal(messages)
	conversation := string(data)
	if len(conversation) > 80000 {
		conversation = conversation[:80000]
	}
	prompt := "Summarize this coding-agent conversation so work can continue.\n" +
		"Preserve: 1. current goal, 2. key findings/decisions, 3. files read/changed, " +
		"4. remaining work, 5. user constraints.\nBe compact but concrete.\n\n" + conversation

	// 压缩摘要调用取客户端/模型快照：热切换的模型下一回合/下一次压缩生效
	client, model := a.llmSnapshot()
	// 经回合 ctx 响应 Stop：用户停止回合时压缩摘要一并中止
	resp, err := client.Chat.Completions.New(a.auxCtx(), openai.ChatCompletionNewParams{
		Model: openai.ChatModel(model),
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.UserMessage(prompt),
		},
		MaxTokens: openai.Int(2000),
	},
		reasoningSuppressOpts()...,
	)
	if err != nil {
		return "", err
	}
	// 空 choices 防御：异常端点返回 200 + 空 choices 时不得 panic
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("empty choices in summary response")
	}
	text := resp.Choices[0].Message.Content
	if text == "" {
		return "", fmt.Errorf("empty summary text")
	}
	return strings.TrimSpace(text), nil
}

// compactHistory L4: 保存 transcript 后用 LLM 生成摘要，替换整个历史。
// 摘要失败时返回原历史：调用方（emitCompactEvents）整体写回，
// 「压缩失败 = 保留原历史」是唯一失败语义。
func (a *Agent) compactHistory(messages []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	transcriptPath := a.writeTranscript(messages)
	slog.Info("compact: transcript saved", "path", transcriptPath)
	summary, err := a.summarizeHistory(messages)
	if err != nil {
		slog.Warn("compact: summary failed, keeping original history", "error", err)
		return messages
	}
	return []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("[Compacted]\n\n" + summary),
	}
}

// compactPrefix 压缩在飞 assistant(tool_calls) 消息之前的前缀，并把在飞消息
// 接回摘要之后。历史末尾是在飞的 assistant 工具调用（其 tool result 尚未
// 回填），必须摘出压缩范围：否则摘要后 append 的 tool result 会成为无配对
// tool_calls 的孤儿消息，下一轮 LLM 请求被 API 拒绝且坏状态被持久化。
func (a *Agent) compactPrefix(messages []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	var inflight openai.ChatCompletionMessageParamUnion
	hasInflight := false
	if n := len(messages); n > 0 && messageHasToolCalls(messages[n-1]) {
		inflight = messages[n-1]
		hasInflight = true
		messages = messages[:n-1]
	}
	out := a.compactHistory(messages)
	if hasInflight {
		out = append(out, inflight)
	}
	return out
}

// reactiveCompact Emergency: API 报 prompt_too_long 时的应急压缩。
// 摘要失败时退化为尾部裁剪：保证回合能继续而不是卡死在超长 prompt。
func (a *Agent) reactiveCompact(messages []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	_ = a.writeTranscript(messages)

	tailStart := len(messages) - reactiveTailKeep
	if tailStart < 0 {
		tailStart = 0
	}
	// 起点不能落在 tool 批次中间：起点是 result 而其配对 assistant 在
	// 摘要区 → tail 开头是无 tool_calls 的孤儿 result，API 一律 400。
	tailStart = alignTailToBatchStart(messages, tailStart)

	summary, err := a.summarizeHistory(messages[:tailStart])
	if err != nil {
		slog.Warn("reactive compact: summary failed, falling back to tail trim", "error", err)
		return reactiveTailTrim(messages)
	}
	out := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("[Reactive compact]\n\n" + summary),
	}
	return append(out, messages[tailStart:]...)
}
