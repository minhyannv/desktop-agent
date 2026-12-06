package recovery

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/openai/openai-go/v3"
)

// 本包原本零测试，而 Run 的错误恢复阶梯依赖它。
// 这些用例锁住状态机复位语义、错误分类与重试边界，
// 供后续拆分 Run 的错误处理分支时验证行为不变。

func TestStateResetTurnScopes(t *testing.T) {
	r := &State{}
	r.SetEscalated()
	r.IncrRecoveryCount()
	r.IncrRecoveryCount()
	r.MarkTailTrimAttempted()

	if !r.HasEscalated() || r.RecoveryCount() != 2 || !r.HasAttemptedTailTrim() {
		t.Fatalf("标志设置失败: escalated=%v count=%d trim=%v",
			r.HasEscalated(), r.RecoveryCount(), r.HasAttemptedTailTrim())
	}

	r.ResetTurnScopes()
	if r.HasEscalated() || r.RecoveryCount() != 0 || r.HasAttemptedTailTrim() {
		t.Errorf("回合级状态未复位: escalated=%v count=%d trim=%v",
			r.HasEscalated(), r.RecoveryCount(), r.HasAttemptedTailTrim())
	}
}

func TestResetDelegatesToTurnScopes(t *testing.T) {
	r := &State{}
	r.SetEscalated()
	r.IncrRecoveryCount()
	r.MarkTailTrimAttempted()

	r.Reset()
	if r.HasEscalated() || r.RecoveryCount() != 0 || r.HasAttemptedTailTrim() {
		t.Errorf("Reset 应与 ResetTurnScopes 同语义: escalated=%v count=%d trim=%v",
			r.HasEscalated(), r.RecoveryCount(), r.HasAttemptedTailTrim())
	}
}

func TestIsTransient(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"429", errors.New("HTTP 429 too many requests"), true},
		{"500", errors.New("500 internal server error"), true},
		{"502", errors.New("502 bad gateway"), true},
		{"503", errors.New("503 unavailable"), true},
		{"529", errors.New("529 overloaded"), true},
		{"timeout", errors.New("request timeout"), true},
		{"deadline", errors.New("context deadline exceeded"), true},
		{"401", errors.New("401 unauthorized"), false},
		{"400", errors.New("400 bad request"), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsTransient(c.err); got != c.want {
				t.Errorf("IsTransient(%v)=%v, want %v", c.err, got, c.want)
			}
		})
	}
}

func TestIsPromptTooLongErr(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{errors.New("prompt_too_long: 120000 tokens"), true},
		{errors.New("Too Many Tokens, please reduce"), true},
		{errors.New("maximum context length is 8192"), true},
		{errors.New("401 unauthorized"), false},
		{nil, false},
	}
	for _, c := range cases {
		if got := IsPromptTooLongErr(c.err); got != c.want {
			t.Errorf("IsPromptTooLongErr(%v)=%v, want %v", c.err, got, c.want)
		}
	}
}

func TestWithRetryReturnsFirstSuccess(t *testing.T) {
	want := &openai.ChatCompletion{}
	calls := 0
	got, err := WithRetry(context.Background(), func() (*openai.ChatCompletion, error) {
		calls++
		return want, nil
	})
	if err != nil || got != want || calls != 1 {
		t.Errorf("首次成功应直接返回: err=%v calls=%d", err, calls)
	}
}

func TestWithRetryCancelledBeforeCall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	_, err := WithRetry(ctx, func() (*openai.ChatCompletion, error) {
		calls++
		return &openai.ChatCompletion{}, nil
	})
	if !errors.Is(err, context.Canceled) || calls != 0 {
		t.Errorf("已取消的 ctx 不应调用函数: err=%v calls=%d", err, calls)
	}
}

func TestWithRetryNonTransientReturnsImmediately(t *testing.T) {
	wantErr := errors.New("401 unauthorized")
	calls := 0
	_, err := WithRetry(context.Background(), func() (*openai.ChatCompletion, error) {
		calls++
		return nil, wantErr
	})
	if !errors.Is(err, wantErr) || calls != 1 {
		t.Errorf("非瞬态错误应立即返回且只调用一次: err=%v calls=%d", err, calls)
	}
}

func TestWithRetryCancelledInsideCallSkipsBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	start := time.Now()
	_, err := WithRetry(ctx, func() (*openai.ChatCompletion, error) {
		calls++
		cancel()
		return nil, errors.New("429 too many requests")
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Errorf("调用内取消应立即透传: err=%v calls=%d", err, calls)
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Error("取消后不应进入 500ms 退避等待")
	}
}

func TestWithRetryCancellationWinsDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	_, err := WithRetry(ctx, func() (*openai.ChatCompletion, error) {
		return nil, errors.New("503 unavailable")
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("退避期间的取消应优先于重试: err=%v", err)
	}
}

func TestWithRetryRetriesTransientError(t *testing.T) {
	want := &openai.ChatCompletion{}
	calls := 0
	got, err := WithRetry(context.Background(), func() (*openai.ChatCompletion, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("429 too many requests")
		}
		return want, nil
	})
	if err != nil || got != want || calls != 2 {
		t.Errorf("瞬态错误应重试一次后成功: err=%v calls=%d", err, calls)
	}
}
