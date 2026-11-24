package agent

// Recovery State：错误恢复状态
// max_tokens 撞顶升级、continuation 续写、应急裁剪的回合内共享状态。
// 模型与客户端由 Agent 在回合开头绑定（见 Agent.Run）。
// ApplyConfig（UI 线程）与回合 goroutine 跨协程读写，全部字段由互斥锁保护。

import (
	"context"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/openai/openai-go/v3"
)

// RecoveryState 跟踪错误恢复相关状态。
type RecoveryState struct {
	mu                   sync.Mutex // 保护以下全部字段
	hasEscalated         bool       // 已从 defaultMaxTokens 升级到 escalatedMaxTokens
	recoveryCount        int        // max_tokens continuation 重试次数
	hasAttemptedTailTrim bool       // 是否已尝试过 reactiveTailTrim（最后手段只做一次）
}

// HasEscalated 返回是否已升级 max_tokens。
func (r *RecoveryState) HasEscalated() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hasEscalated
}

// SetEscalated 标记已完成 max_tokens 升级。
func (r *RecoveryState) SetEscalated() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hasEscalated = true
}

// RecoveryCount 返回 continuation 重试计数。
func (r *RecoveryState) RecoveryCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recoveryCount
}

// IncrRecoveryCount 重试计数 +1。
func (r *RecoveryState) IncrRecoveryCount() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recoveryCount++
}

// HasAttemptedTailTrim 返回是否已尝试过 reactive tail trim。
func (r *RecoveryState) HasAttemptedTailTrim() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hasAttemptedTailTrim
}

// MarkTailTrimAttempted 标记已尝试 reactive tail trim。
func (r *RecoveryState) MarkTailTrimAttempted() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hasAttemptedTailTrim = true
}

// Reset 重置全部恢复状态（配置热切换且当前无回合时调用）。
// 与回合级复位同一语义（全部字段均为回合级状态），直接委托避免双份维护。
func (r *RecoveryState) Reset() {
	r.ResetTurnScopes()
}

// ResetTurnScopes 回合起点复位回合级恢复标志：
// max_tokens 升级、continuation 续写计数、reactive 应急裁剪均为回合内恢复手段，
// 跨回合携带会导致升级态永久化（防护栏消失）、续写额度提前耗尽、应急裁剪终身失效。
func (r *RecoveryState) ResetTurnScopes() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hasEscalated = false
	r.recoveryCount = 0
	r.hasAttemptedTailTrim = false
}

// withRetry 包装带瞬时错误重试的 LLM 调用：429/5xx/529/超时指数退避，
// 非瞬态错误立即返回。模型由调用方在回合开头绑定，重试期间始终不变。
func withRetry(ctx context.Context, fn func() (*openai.ChatCompletion, error)) (*openai.ChatCompletion, error) {
	// 优先透传业务侧取消
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	delay := 500 * time.Millisecond
	var resp *openai.ChatCompletion
	var err error
	for try := 0; try < maxRetries; try++ {
		resp, err = fn()
		if err == nil {
			return resp, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !isTransient(err) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
			delay = time.Duration(math.Min(float64(delay)*2, float64(8*time.Second)))
		}
	}
	return nil, err
}

// isTransient 判断错误是否是瞬态错误（429/5xx/529/超时）。
func isTransient(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	contains := func(kw string) bool { return strings.Contains(msg, kw) }
	return contains("429") || contains("529") ||
		contains("500") || contains("502") || contains("503") ||
		contains("timeout") || contains("deadline exceeded")
}

// isPromptTooLongErr 判断错误是否是 prompt 超长错误。
func isPromptTooLongErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "prompt_too_long") ||
		strings.Contains(msg, "too many tokens") ||
		strings.Contains(msg, "maximum context length")
}

// continuationPrompt 是 max_tokens 撞顶后的续写提示。
const continuationPrompt = "Your previous response was cut off because you hit the max_tokens limit. Please continue from where you left off, without repeating what you already wrote."

// 瞬时错误最大重试次数
const maxRetries = 5

// max_tokens 恢复最大重试次数
const maxRecoveryRetries = 3

// 默认与升级后的 max_tokens
const (
	defaultMaxTokens   = 8192
	escalatedMaxTokens = 65536
)

// reactiveTailKeep 是应急尾部裁剪保留的最后消息条数。
const reactiveTailKeep = 5

// reactiveTailTrim 应急尾部裁剪 —— 保留最后 reactiveTailKeep 条消息，
// 前置一条说明。reactiveCompact 仍不够时的最后手段，每回合至多执行
// 一次（由回合级 RecoveryState.hasAttemptedTailTrim 门控）。
func reactiveTailTrim(messages []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	slog.Warn("reactive compact: trimming to last 5 messages")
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
