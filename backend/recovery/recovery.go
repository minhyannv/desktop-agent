package recovery

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/openai/openai-go/v3"
)

// HTTPError 是带明确 HTTP 状态码的接口错误（供不走 openai SDK 的原生协议适配器返回）。
// 让 IsTransient 优先按状态码精确判定，避免 400 响应正文里偶然含 "timeout"/"500" 字样被误判重试。
type HTTPError struct {
	Code int
	Body string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("API error %d: %s", e.Code, e.Body)
}

// MaxRetries 是瞬时错误的最大重试次数。
const MaxRetries = 5

// MaxRecoveryRetries 是 max_tokens 恢复的最大重试次数。
const MaxRecoveryRetries = 3

// max_tokens 默认与升级后的取值。
const (
	DefaultMaxTokens   = 8192
	EscalatedMaxTokens = 65536
)

// ContinuationPrompt 是 max_tokens 撞顶后的续写提示。
const ContinuationPrompt = "Your previous response was cut off because you hit the max_tokens limit. Please continue from where you left off, without repeating what you already wrote."

// State 跟踪错误恢复相关状态。
// max_tokens 撞顶升级、continuation 续写、应急裁剪的回合内共享状态。
// 模型与客户端由调用方在回合开头绑定。
// 配置热切换（UI 线程）与回合 goroutine 跨协程读写，全部字段由互斥锁保护。
type State struct {
	mu                   sync.Mutex // 保护以下全部字段
	hasEscalated         bool       // 已从 DefaultMaxTokens 升级到 EscalatedMaxTokens
	recoveryCount        int        // max_tokens continuation 重试次数
	hasAttemptedTailTrim bool       // 是否已尝试过 ReactiveTailTrim（最后手段只做一次）
}

// HasEscalated 返回是否已升级 max_tokens。
func (r *State) HasEscalated() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hasEscalated
}

// SetEscalated 标记已完成 max_tokens 升级。
func (r *State) SetEscalated() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hasEscalated = true
}

// RecoveryCount 返回 continuation 重试计数。
func (r *State) RecoveryCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recoveryCount
}

// IncrRecoveryCount 重试计数 +1。
func (r *State) IncrRecoveryCount() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recoveryCount++
}

// HasAttemptedTailTrim 返回是否已尝试过 reactive tail trim。
func (r *State) HasAttemptedTailTrim() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hasAttemptedTailTrim
}

// MarkTailTrimAttempted 标记已尝试 reactive tail trim。
func (r *State) MarkTailTrimAttempted() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hasAttemptedTailTrim = true
}

// Reset 重置全部恢复状态（配置热切换且当前无回合时调用）。
// 与回合级复位同一语义（全部字段均为回合级状态），直接委托避免双份维护。
func (r *State) Reset() {
	r.ResetTurnScopes()
}

// ResetTurnScopes 回合起点复位回合级恢复标志：
// max_tokens 升级、continuation 续写计数、reactive 应急裁剪均为回合内恢复手段，
// 跨回合携带会导致升级态永久化（防护栏消失）、续写额度提前耗尽、应急裁剪终身失效。
func (r *State) ResetTurnScopes() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hasEscalated = false
	r.recoveryCount = 0
	r.hasAttemptedTailTrim = false
}

// WithRetry 包装带瞬时错误重试的 LLM 调用：429/5xx/529/超时指数退避，
// 非瞬态错误立即返回。模型由调用方在回合开头绑定，重试期间始终不变。
func WithRetry(ctx context.Context, fn func() (*openai.ChatCompletion, error)) (*openai.ChatCompletion, error) {
	// 优先透传业务侧取消。
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	delay := 500 * time.Millisecond
	var resp *openai.ChatCompletion
	var err error
	for try := 0; try < MaxRetries; try++ {
		resp, err = fn()
		if err == nil {
			return resp, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// 最后一次失败直接返回：不再多等一个退避间隔。
		if !IsTransient(err) || try == MaxRetries-1 {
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

// transientStatusRe 匹配错误文本中的瞬态 HTTP 状态码（独立数字，避免命中 5000 等）。
var transientStatusRe = regexp.MustCompile(`\b(?:408|429|5\d\d)\b`)

// IsTransient 判断错误是否是瞬态错误（429/5xx/超时）。
// API 错误优先按 HTTP 状态码判定，避免 400 响应正文里出现 "timeout"/"500" 等字样被误判重试；
// 非 API 错误（网络/上下文）再按超时语义与状态码词元兜底。
func IsTransient(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *openai.Error
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == 408 || apiErr.StatusCode == 429 ||
			(apiErr.StatusCode >= 500 && apiErr.StatusCode <= 599)
	}
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Code == 408 || httpErr.Code == 429 ||
			(httpErr.Code >= 500 && httpErr.Code <= 599)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	return transientStatusRe.MatchString(msg) || strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "deadline exceeded")
}

// IsPromptTooLongErr 判断错误是否是 prompt 超长错误。
func IsPromptTooLongErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "prompt_too_long") ||
		strings.Contains(msg, "prompt is too long") || // Anthropic 官方原文：prompt is too long: N > M maximum
		strings.Contains(msg, "context_length_exceeded") || // OpenAI / Azure / vLLM error.code
		strings.Contains(msg, "context length") ||
		strings.Contains(msg, "too many tokens") ||
		strings.Contains(msg, "maximum context length")
}
