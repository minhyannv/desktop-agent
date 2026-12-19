package compact

import (
	"bytes"
	"context"
	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/textutil"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

// 压缩流水线常量。
const (
	// ContextLimit 是触发 L4 完整摘要的消息字节数阈值。
	ContextLimit = 50000
	// KeepRecent 是 L2 保留不压缩的最近工具结果数量。
	KeepRecent = 3
	// PersistThreshold 是 L3 工具结果落盘的字节数阈值。
	PersistThreshold = 30000
	// MaxMessages 是 L1 触发裁剪的消息数量阈值。
	MaxMessages = 50
	// BudgetMaxBytes 是 L3 工具结果总字节数预算。
	BudgetMaxBytes = 200000
	// MaxReactiveRetries 是应急压缩的最大重试次数。
	MaxReactiveRetries = 1
)

// reactiveTailKeep 是应急尾部裁剪保留的最后消息条数。
const reactiveTailKeep = 5

// EstimateSize 估算消息列表的 JSON 序列化大小（字节）。
func EstimateSize(messages []openai.ChatCompletionMessageParamUnion) int {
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

// Snip L1: 裁剪中间消息，保留 head 3 + tail，不切断 tool_use→tool_result 对。
func Snip(messages []openai.ChatCompletionMessageParamUnion, maxMsgs int) []openai.ChatCompletionMessageParamUnion {
	if len(messages) <= maxMsgs {
		return messages
	}
	keepHead := 3
	keepTail := maxMsgs - 3
	headEnd := keepHead
	tailStart := len(messages) - keepTail

	// 切点必须落在 tool 批次边界（assistant tool_calls + 全部 result 为不可分割单元），
	// 否则产生孤儿消息：保留区留下无 result 的 tool_use，或 tail 开头留下无 tool_calls 的 tool_result，
	// API 一律 400 拒绝。多 tool_calls 批次是常态，不能只按单格判定。
	// 头部 [0, headEnd)：切点在 assistant 上则向后吞入全部 result；
	// 切在跨批次的 result 上则整个批次移出保留区（headEnd 回退到 assistant）。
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

// Micro L2: 旧工具结果替换为占位符，保留最近 KeepRecent 个。
func Micro(messages []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	var indices []int
	for i, m := range messages {
		if m.OfTool != nil {
			indices = append(indices, i)
		}
	}
	if len(indices) <= KeepRecent {
		return messages
	}

	for _, idx := range indices[:len(indices)-KeepRecent] {
		if len(toolContent(messages[idx])) > 120 {
			messages[idx] = openai.ToolMessage(
				"[Earlier tool result compacted. Re-run if needed.]",
				messages[idx].OfTool.ToolCallID,
			)
		}
	}
	return messages
}

// PersistLargeOutput L3: 将大工具结果持久化到磁盘，返回占位符引用。
func PersistLargeOutput(dir, toolUseID, output string, loggers ...*slog.Logger) string {
	log := logkit.Or(loggers...)
	if len(output) <= PersistThreshold {
		return output
	}
	// toolUseID 来自 LLM 响应，同样按不可信输入规整成文件名片段，
	// 避免含分隔符的 ID 把工具输出写到目录外。
	path := filepath.Join(dir, textutil.SanitizeFilename(toolUseID)+".txt")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := fileutil.WriteFile(path, []byte(output)); err != nil {
			log.Warn("compact: persist large output failed", "error", err)
			return output // 落盘失败时保留原文，不返回指向不存在文件的占位符。
		}
	}
	preview := output
	if len(preview) > 2000 {
		preview = preview[:2000]
	}
	return fmt.Sprintf("<persisted-output>\nFull output: %s\nPreview:\n%s\n</persisted-output>", path, preview)
}

// ToolResultBudget L3: 针对「最新一批连续的工具结果」（消息尾部连续的 tool 消息）
// 按大小排序持久化，直到该批次总大小回到预算内。更早历史上工具结果由 Micro
// 层做占位符替换，不在此处预算范围内。
func ToolResultBudget(dir string, messages []openai.ChatCompletionMessageParamUnion, maxBytes int, loggers ...*slog.Logger) []openai.ChatCompletionMessageParamUnion {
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
		if len(content) <= PersistThreshold {
			continue
		}
		tid := messages[idx].OfTool.ToolCallID
		newContent := PersistLargeOutput(dir, tid, content, loggers...)
		total = total - len(content) + len(newContent)
		messages[idx] = openai.ToolMessage(newContent, tid)
	}
	return messages
}

// WriteTranscript 保存完整 transcript 到指定目录（0600 + 原子写）。
func WriteTranscript(dir string, messages []openai.ChatCompletionMessageParamUnion, loggers ...*slog.Logger) string {
	log := logkit.Or(loggers...)
	path := filepath.Join(dir, fmt.Sprintf("transcript_%d.jsonl", time.Now().Unix()))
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
		log.Warn("compact: transcript persist failed", "error", err)
		return ""
	}
	return path
}

// Summarize L4: 用 LLM 生成对话历史的完整摘要。
// 失败返回错误向上传播：调用方保证「压缩失败 = 保留原历史」的失败安全语义，
// 绝不能把 "(summary error: ...)" 这类占位文本当成摘要替换掉全部对话。
// extraOpts 供调用方注入请求选项（如禁用推理输出）。
func Summarize(ctx context.Context, client openai.Client, model string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) (string, error) {
	return SummarizeWithInstructions(ctx, client, model, "", messages, extraOpts...)
}

// SummarizeWithInstructions 与 Summarize 相同，并追加 PreCompact 等 hook 提供的
// 摘要指示。instructions 为空时行为与 Summarize 完全一致。
func SummarizeWithInstructions(ctx context.Context, client openai.Client, model, instructions string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) (string, error) {
	conversation := summarizeConversation(messages)
	prompt := "Summarize this coding-agent conversation so work can continue.\n" +
		"Preserve: 1. current goal, 2. key findings/decisions, 3. files read/changed, " +
		"4. remaining work, 5. user constraints.\nBe compact but concrete."
	if trimmed := strings.TrimSpace(instructions); trimmed != "" {
		prompt += "\nAdditional summary instructions:\n" + trimmed
	}
	prompt += "\n\n" + conversation

	resp, err := client.Chat.Completions.New(ctx, openai.ChatCompletionNewParams{
		Model: openai.ChatModel(model),
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.UserMessage(prompt),
		},
		MaxTokens: openai.Int(2000),
	}, extraOpts...)
	if err != nil {
		return "", err
	}
	// 空 choices 防御，异常端点返回 200 + 空 choices 时不得 panic。
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("empty choices in summary response")
	}
	text := resp.Choices[0].Message.Content
	if text == "" {
		return "", fmt.Errorf("empty summary text")
	}
	return strings.TrimSpace(text), nil
}

// summarizeConversation 序列化消息为摘要输入，超预算时按消息边界保留头部与尾部，
// 不切断单条消息，确保最新一轮对话进入摘要。
const (
	summarizeHeadBytes = 60000
	summarizeTailBytes = 20000
)

func summarizeConversation(messages []openai.ChatCompletionMessageParamUnion) string {
	parts := make([]string, 0, len(messages))
	total := 0
	for _, m := range messages {
		data, _ := json.Marshal(m)
		parts = append(parts, string(data))
		total += len(data)
	}
	if total <= summarizeHeadBytes+summarizeTailBytes {
		return strings.Join(parts, ",\n")
	}
	var head []string
	headBytes := 0
	for _, p := range parts {
		if headBytes+len(p) > summarizeHeadBytes {
			break
		}
		head = append(head, p)
		headBytes += len(p)
	}
	var tail []string
	tailBytes := 0
	for i := len(parts) - 1; i >= 0; i-- {
		p := parts[i]
		if tailBytes+len(p) > summarizeTailBytes {
			break
		}
		tail = append([]string{p}, tail...)
		tailBytes += len(p)
	}
	return strings.Join(head, ",\n") +
		"\n\n[...中间历史已省略...]\n\n[以下是最近的对话，摘要必须保留其细节]\n" +
		strings.Join(tail, ",\n")
}

// compactTailKeep 是 L4 摘要后原样保留的最近消息条数：
// 摘要再完整也有损，最近几轮保持原文才能保证「最新内容不丢」。
const compactTailKeep = 6

// CompactHistory L4: 保存 transcript 后用 LLM 生成摘要，替换较早的历史；
// 最近 compactTailKeep 条消息（按 tool 批次对齐）原样接在摘要之后。
// 摘要失败时返回原历史：调用方整体写回，
// 「压缩失败 = 保留原历史」是唯一失败语义。
func CompactHistory(ctx context.Context, log *slog.Logger, client openai.Client, model, transcriptDir string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) []openai.ChatCompletionMessageParamUnion {
	return CompactHistoryWithInstructions(ctx, log, client, model, transcriptDir, "", messages, extraOpts...)
}

// CompactHistoryWithInstructions 与 CompactHistory 相同，并把 instructions
// 传递给摘要模型（PreCompact hook 的附加指示）。
func CompactHistoryWithInstructions(ctx context.Context, log *slog.Logger, client openai.Client, model, transcriptDir, instructions string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) []openai.ChatCompletionMessageParamUnion {
	log = logkit.Or(log)
	transcriptPath := WriteTranscript(transcriptDir, messages, log)
	log.Info("compact: transcript saved", "path", transcriptPath)
	tailStart := len(messages) - compactTailKeep
	if tailStart < 0 {
		tailStart = 0
	}
	// 切点落在 tool 批次中间会产生孤儿 tool result，API 一律 400。
	tailStart = alignTailToBatchStart(messages, tailStart)
	summary, err := SummarizeWithInstructions(ctx, client, model, instructions, messages[:tailStart], extraOpts...)
	if err != nil {
		log.Warn("compact: summary failed, keeping original history", "error", err)
		return messages
	}
	out := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("[Compacted]\n\n" + summary),
	}
	return append(out, messages[tailStart:]...)
}

// CompactPrefix 压缩在飞 assistant(tool_calls) 消息之前的前缀，并把在飞消息
// 接回摘要之后。历史末尾是在飞的 assistant 工具调用（其 tool result 尚未
// 回填），必须摘出压缩范围：否则摘要后 append 的 tool result 会成为无配对
// tool_calls 的孤儿消息，下一轮 LLM 请求被 API 拒绝且坏状态被持久化。
func CompactPrefix(ctx context.Context, log *slog.Logger, client openai.Client, model, transcriptDir string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) []openai.ChatCompletionMessageParamUnion {
	return CompactPrefixWithInstructions(ctx, log, client, model, transcriptDir, "", messages, extraOpts...)
}

// CompactPrefixWithInstructions 与 CompactPrefix 相同，并传递摘要附加指示。
func CompactPrefixWithInstructions(ctx context.Context, log *slog.Logger, client openai.Client, model, transcriptDir, instructions string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) []openai.ChatCompletionMessageParamUnion {
	var inflight openai.ChatCompletionMessageParamUnion
	hasInflight := false
	if n := len(messages); n > 0 && messageHasToolCalls(messages[n-1]) {
		inflight = messages[n-1]
		hasInflight = true
		messages = messages[:n-1]
	}
	out := CompactHistoryWithInstructions(ctx, log, client, model, transcriptDir, instructions, messages, extraOpts...)
	if hasInflight {
		out = append(out, inflight)
	}
	return out
}

// ReactiveCompact Emergency: API 报 prompt_too_long 时的应急压缩。
// 摘要失败时退化为尾部裁剪：保证回合能继续而不是卡死在超长 prompt。
func ReactiveCompact(ctx context.Context, log *slog.Logger, client openai.Client, model, transcriptDir string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) []openai.ChatCompletionMessageParamUnion {
	return ReactiveCompactWithInstructions(ctx, log, client, model, transcriptDir, "", messages, extraOpts...)
}

// ReactiveCompactWithInstructions 与 ReactiveCompact 相同，并传递摘要附加指示。
func ReactiveCompactWithInstructions(ctx context.Context, log *slog.Logger, client openai.Client, model, transcriptDir, instructions string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) []openai.ChatCompletionMessageParamUnion {
	log = logkit.Or(log)
	_ = WriteTranscript(transcriptDir, messages, log)

	tailStart := len(messages) - reactiveTailKeep
	if tailStart < 0 {
		tailStart = 0
	}
	// 起点不能落在 tool 批次中间：起点是 result 而其配对 assistant 在
	// 摘要区 → tail 开头是无 tool_calls 的孤儿 result，API 一律 400。
	tailStart = alignTailToBatchStart(messages, tailStart)

	summary, err := SummarizeWithInstructions(ctx, client, model, instructions, messages[:tailStart], extraOpts...)
	if err != nil {
		log.Warn("reactive compact: summary failed, falling back to tail trim", "error", err)
		return ReactiveTailTrim(messages, log)
	}
	out := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("[Reactive compact]\n\n" + summary),
	}
	return append(out, messages[tailStart:]...)
}

// ReactiveTailTrim 应急尾部裁剪 —— 保留最后 reactiveTailKeep 条消息，
// 前置一条说明。ReactiveCompact 仍不够时的最后手段，每回合至多执行
// 一次（由调用方的回合级恢复状态门控）。
func ReactiveTailTrim(messages []openai.ChatCompletionMessageParamUnion, loggers ...*slog.Logger) []openai.ChatCompletionMessageParamUnion {
	logkit.Or(loggers...).Warn("reactive compact: trimming to last 5 messages")
	start := len(messages) - reactiveTailKeep
	if start < 0 {
		start = 0
	}
	// 起点不能落在 tool 批次中间：起点是 tool result 而其配对 assistant 在
	// 裁剪区 → tail 开头是无 tool_calls 的孤儿 result，API 直接 400。
	// 回退到批次 assistant，让整个批次完整进 tail。
	start = alignTailToBatchStart(messages, start)
	tail := messages[start:]
	out := []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("[Reactive compact] Earlier conversation trimmed. Continue from where you left off."),
	}
	return append(out, tail...)
}
