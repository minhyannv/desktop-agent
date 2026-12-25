package compact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/textutil"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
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
	return SnipWithArchive(messages, maxMsgs, "", nil)
}

// SnipWithArchive 与 Snip 相同，但在实际裁剪前把原文写入 transcriptDir，
// 并在占位提示中带上归档路径，保证被裁掉的中间历史可追溯。
func SnipWithArchive(messages []openai.ChatCompletionMessageParamUnion, maxMsgs int, transcriptDir string, loggers ...*slog.Logger) []openai.ChatCompletionMessageParamUnion {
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
	note := fmt.Sprintf("[snipped %d messages]", snipped)
	if transcriptDir != "" {
		if path := WriteTranscript(transcriptDir, messages, loggers...); path != "" {
			note += fmt.Sprintf(" Full transcript: %s", path)
		}
	}

	out := make([]openai.ChatCompletionMessageParamUnion, 0, headEnd+1+len(messages)-tailStart)
	out = append(out, messages[:headEnd]...)
	out = append(out, openai.UserMessage(note))
	out = append(out, messages[tailStart:]...)
	return out
}

// Micro L2: 旧工具结果替换为占位符，保留最近 KeepRecent 个。
// 不修改调用方传入的切片：有变化时在副本上改写。
func Micro(messages []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	return MicroWithArchive(messages, "", nil)
}

// MicroWithArchive 与 Micro 相同，但在实际替换前把原文写入 transcriptDir，
// 让占位提示可指向完整历史。
func MicroWithArchive(messages []openai.ChatCompletionMessageParamUnion, transcriptDir string, loggers ...*slog.Logger) []openai.ChatCompletionMessageParamUnion {
	var indices []int
	for i, m := range messages {
		if m.OfTool != nil {
			indices = append(indices, i)
		}
	}
	if len(indices) <= KeepRecent {
		return messages
	}

	var targets []int
	for _, idx := range indices[:len(indices)-KeepRecent] {
		if len(toolContent(messages[idx])) > 120 {
			targets = append(targets, idx)
		}
	}
	if len(targets) == 0 {
		return messages
	}
	placeholder := "[Earlier tool result compacted. Re-run if needed.]"
	if transcriptDir != "" {
		if path := WriteTranscript(transcriptDir, messages, loggers...); path != "" {
			placeholder = "[Earlier tool result compacted. Full transcript: " + path + ". Re-run if needed.]"
		}
	}
	out := append([]openai.ChatCompletionMessageParamUnion(nil), messages...)
	for _, idx := range targets {
		out[idx] = openai.ToolMessage(placeholder, messages[idx].OfTool.ToolCallID)
	}
	return out
}

// PersistLargeOutput L3: 将大工具结果持久化到磁盘，返回占位符引用。
// 文件名由「规整后的 toolUseID + 内容哈希」组成：不同 ID 规整后同名不会互相覆盖，
// 同一 ID 重试且输出变化也会写到新文件，不会返回指向旧内容的占位符。
func PersistLargeOutput(dir, toolUseID, output string, loggers ...*slog.Logger) string {
	log := logkit.Or(loggers...)
	if len(output) <= PersistThreshold {
		return output
	}
	sum := sha256.Sum256([]byte(output))
	name := textutil.SanitizeFilename(toolUseID) + "_" + hex.EncodeToString(sum[:6]) + ".txt"
	path := filepath.Join(dir, name)
	if err := fileutil.WriteFile(path, []byte(output)); err != nil {
		log.Warn("compact: persist large output failed", "error", err)
		return output // 落盘失败时保留原文，不返回指向不存在文件的占位符。
	}
	preview := textutil.TruncateStr(output, 2000)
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

	// 有改动时才复制，避免原地改写调用方持有的切片。
	var out []openai.ChatCompletionMessageParamUnion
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
		if newContent == content {
			continue
		}
		if out == nil {
			out = append([]openai.ChatCompletionMessageParamUnion(nil), messages...)
		}
		total = total - len(content) + len(newContent)
		out[idx] = openai.ToolMessage(newContent, tid)
	}
	if out == nil {
		return messages
	}
	return out
}

// WriteTranscript 保存完整 transcript 到指定目录（0600 + 原子写）。
func WriteTranscript(dir string, messages []openai.ChatCompletionMessageParamUnion, loggers ...*slog.Logger) string {
	log := logkit.Or(loggers...)
	path := filepath.Join(dir, fmt.Sprintf("transcript_%d.jsonl", time.Now().UnixNano()))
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

// ChatCompletionFunc 发起一次摘要补全调用。默认实现走 OpenAI 兼容
// Chat.Completions；Agent 可注入原生协议（Anthropic Messages / Responses）适配器。
type ChatCompletionFunc func(ctx context.Context, model string,
	messages []openai.ChatCompletionMessageParamUnion, maxTokens int64,
	extraOpts ...option.RequestOption) (*openai.ChatCompletion, error)

// ClientChatCompletion 把 OpenAI 客户端包装为 ChatCompletionFunc。
func ClientChatCompletion(client openai.Client) ChatCompletionFunc {
	return func(ctx context.Context, model string,
		messages []openai.ChatCompletionMessageParamUnion, maxTokens int64,
		extraOpts ...option.RequestOption) (*openai.ChatCompletion, error) {
		return client.Chat.Completions.New(ctx, openai.ChatCompletionNewParams{
			Model:     openai.ChatModel(model),
			Messages:  messages,
			MaxTokens: openai.Int(maxTokens),
		}, extraOpts...)
	}
}

// Summarize L4: 用 LLM 生成对话历史的完整摘要。
// instructions 是 PreCompact 等 hook 提供的附加摘要指示（空则与无指示行为一致）。
// 失败返回错误向上传播：调用方保证「压缩失败 = 保留原历史」的失败安全语义，
// 绝不能把 "(summary error: ...)" 这类占位文本当成摘要替换掉全部对话。
// extraOpts 供调用方注入请求选项（如禁用推理输出）。
// call 支持 OpenAI Chat Completions 或原生协议（Anthropic Messages / Responses）适配器。
func Summarize(ctx context.Context, call ChatCompletionFunc, model, instructions string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) (string, error) {
	if call == nil {
		return "", fmt.Errorf("nil chat completion function")
	}
	conversation := summarizeConversation(messages)
	prompt := "Summarize this coding-agent conversation so work can continue.\n" +
		"Preserve: 1. current goal, 2. key findings/decisions, 3. files read/changed, " +
		"4. remaining work, 5. user constraints.\nBe compact but concrete."
	if trimmed := strings.TrimSpace(instructions); trimmed != "" {
		prompt += "\nAdditional summary instructions:\n" + trimmed
	}
	prompt += "\n\n" + conversation

	resp, err := call(ctx, model, []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage(prompt),
	}, 2000, extraOpts...)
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
		// 最新一条消息无论多大都纳入 tail：否则摘要提示声称包含最近对话却实际为空。
		if tailBytes+len(p) > summarizeTailBytes && len(tail) > 0 {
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
// instructions 传递给摘要模型（PreCompact hook 的附加指示，空则忽略）。
// 摘要失败或没有可压缩前缀时返回原历史：「压缩失败 = 保留原历史」是唯一失败语义。
func CompactHistory(ctx context.Context, log *slog.Logger, call ChatCompletionFunc, model, transcriptDir, instructions string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) []openai.ChatCompletionMessageParamUnion {
	log = logkit.Or(log)
	transcriptPath := WriteTranscript(transcriptDir, messages, log)
	log.Info("compact: transcript saved", "path", transcriptPath)
	// 切点落在 tool 批次中间会产生孤儿 tool result，API 一律 400。
	tailStart := alignTailToBatchStart(messages, max(0, len(messages)-compactTailKeep))
	if tailStart == 0 {
		// 全部消息都在保留区：没有可压缩前缀，不调用摘要模型，避免「摘要空历史 +
		// 前置 [Compacted]」反而让历史变长。
		return messages
	}
	summary, err := Summarize(ctx, call, model, instructions, messages[:tailStart], extraOpts...)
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
func CompactPrefix(ctx context.Context, log *slog.Logger, call ChatCompletionFunc, model, transcriptDir, instructions string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) []openai.ChatCompletionMessageParamUnion {
	var inflight openai.ChatCompletionMessageParamUnion
	hasInflight := false
	if n := len(messages); n > 0 && messageHasToolCalls(messages[n-1]) {
		inflight = messages[n-1]
		hasInflight = true
		messages = messages[:n-1]
	}
	out := CompactHistory(ctx, log, call, model, transcriptDir, instructions, messages, extraOpts...)
	if hasInflight {
		out = append(out, inflight)
	}
	return out
}

// ReactiveCompact Emergency: API 报 prompt_too_long 时的应急压缩。
// trimmed=true 表示摘要失败、已退化为尾部裁剪（调用方据此同步恢复态，避免重复裁剪）。
// 没有可摘要前缀时原样返回且 trimmed=false；保证回合能继续而不是卡死在超长 prompt。
func ReactiveCompact(ctx context.Context, log *slog.Logger, call ChatCompletionFunc, model, transcriptDir, instructions string,
	messages []openai.ChatCompletionMessageParamUnion, extraOpts ...option.RequestOption) (out []openai.ChatCompletionMessageParamUnion, trimmed bool) {
	log = logkit.Or(log)
	transcriptPath := WriteTranscript(transcriptDir, messages, log)

	// 起点不能落在 tool 批次中间：起点是 result 而其配对 assistant 在
	// 摘要区 → tail 开头是无 tool_calls 的孤儿 result，API 一律 400。
	tailStart := alignTailToBatchStart(messages, max(0, len(messages)-reactiveTailKeep))
	if tailStart == 0 {
		return messages, false // 整段都在保留区：没有可摘要的前缀，不做无意义摘要
	}
	summary, err := Summarize(ctx, call, model, instructions, messages[:tailStart], extraOpts...)
	if err != nil {
		log.Warn("reactive compact: summary failed, falling back to tail trim", "error", err)
		return reactiveTailTrimWithPath(messages, transcriptPath, log), true
	}
	out = []openai.ChatCompletionMessageParamUnion{
		openai.UserMessage("[Reactive compact]\n\n" + summary),
	}
	return append(out, messages[tailStart:]...), false
}

// ReactiveTailTrim 应急尾部裁剪 —— 保留最后 reactiveTailKeep 条消息，
// 前置一条说明。ReactiveCompact 仍不够时的最后手段，每回合至多执行
// 一次（由调用方的回合级恢复状态门控）。
func ReactiveTailTrim(messages []openai.ChatCompletionMessageParamUnion, loggers ...*slog.Logger) []openai.ChatCompletionMessageParamUnion {
	return ReactiveTailTrimWithArchive(messages, "", loggers...)
}

// ReactiveTailTrimWithArchive 与 ReactiveTailTrim 相同，但在实际裁剪前把
// 原文写入 transcriptDir，占位提示带归档路径。
func ReactiveTailTrimWithArchive(messages []openai.ChatCompletionMessageParamUnion, transcriptDir string, loggers ...*slog.Logger) []openai.ChatCompletionMessageParamUnion {
	start := alignTailToBatchStart(messages, max(0, len(messages)-reactiveTailKeep))
	if start == 0 {
		// 已无可裁内容：保持原样，避免只为前置说明反而让历史变长。
		return messages
	}
	path := ""
	if transcriptDir != "" {
		path = WriteTranscript(transcriptDir, messages, loggers...)
	}
	return reactiveTailTrimWithPath(messages, path, loggers...)
}

// reactiveTailTrimWithPath 执行尾部裁剪；path 是裁剪前已归档的 transcript 路径
// （空表示归档失败或无需归档），会被写入说明消息便于追溯。
func reactiveTailTrimWithPath(messages []openai.ChatCompletionMessageParamUnion, path string, loggers ...*slog.Logger) []openai.ChatCompletionMessageParamUnion {
	// 起点不能落在 tool 批次中间：起点是 tool result 而其配对 assistant 在
	// 裁剪区 → tail 开头是无 tool_calls 的孤儿 result，API 直接 400。
	// 回退到批次 assistant，让整个批次完整进 tail。
	start := alignTailToBatchStart(messages, max(0, len(messages)-reactiveTailKeep))
	if start == 0 {
		return messages
	}
	logkit.Or(loggers...).Warn("reactive compact: trimming to last 5 messages")
	note := "[Reactive compact] Earlier conversation trimmed. Continue from where you left off."
	if path != "" {
		note = "[Reactive compact] Earlier conversation trimmed. Full transcript: " + path + ". Continue from where you left off."
	}
	out := []openai.ChatCompletionMessageParamUnion{openai.UserMessage(note)}
	return append(out, messages[start:]...)
}
