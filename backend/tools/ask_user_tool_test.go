package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/openai/openai-go/v3"
)

// ask_user 的契约：options 可缺省（纯自由文本），非空时最多 4 个且去重；
// 无通道/取消都降级为可继续的 tool result，且必须走带 ctx 的分支，
// 否则 Stop 时回合 goroutine 会挂死在弹窗上。

func TestAskUserValidatesOptions(t *testing.T) {
	cases := []struct {
		name    string
		options []string
	}{
		{"too many", []string{"A", "B", "C", "D", "E"}},
		{"empty option", []string{"A", "  "}},
		{"duplicate after trim", []string{" A ", "A"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args, _ := json.Marshal(map[string]any{
				"question": "选哪个？",
				"options":  tc.options,
			})
			out, status := NewAskUserTool(nil).ExecuteWithContext(context.Background(), string(args))
			if status != ToolStatusError {
				t.Fatalf("非法选项应返回 error 状态，got %q: %s", status, out)
			}
			if !strings.Contains(out, "ask_user:") {
				t.Errorf("错误 text 应给出参数原因，got %q", out)
			}
		})
	}
}

// 不传 options（或传空数组）是合法的纯自由文本模式，通道应收到空选项。
func TestAskUserAllowsEmptyOptions(t *testing.T) {
	for _, tc := range []struct {
		name string
		args string
	}{
		{"omitted", `{"question":"说说你的想法？"}`},
		{"empty array", `{"question":"说说你的想法？","options":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotOptions []string
			ask := func(_ context.Context, _ string, options []string) (string, bool, bool) {
				gotOptions = options
				return "用户答复：随便", false, true
			}
			out, status := NewAskUserTool(ask).ExecuteWithContext(context.Background(), tc.args)
			if status != ToolStatusSuccess {
				t.Fatalf("空选项应合法，status=%q out=%q", status, out)
			}
			if len(gotOptions) != 0 {
				t.Errorf("通道收到的选项 = %q, want 空", gotOptions)
			}
			if out != "用户答复：随便" {
				t.Errorf("答复 text 应透传适配层文案，got %q", out)
			}
		})
	}
}

func TestAskUserTrimsQuestionAndOptions(t *testing.T) {
	var gotQuestion string
	var gotOptions []string
	ask := func(_ context.Context, question string, options []string) (string, bool, bool) {
		gotQuestion, gotOptions = question, options
		return "用户选择：" + options[0], false, true
	}
	args, _ := json.Marshal(map[string]any{
		"question": "  选哪个？  ",
		"options":  []string{" 甲 ", "乙"},
	})
	out, status := NewAskUserTool(ask).ExecuteWithContext(context.Background(), string(args))
	if status != ToolStatusSuccess {
		t.Fatalf("合法参数应成功，status=%q out=%q", status, out)
	}
	if gotQuestion != "选哪个？" || gotOptions[0] != "甲" || gotOptions[1] != "乙" {
		t.Errorf("参数未规范化：question=%q options=%q", gotQuestion, gotOptions)
	}
	if out != "用户选择：甲" {
		t.Errorf("答复 text 应透传适配层文案，got %q", out)
	}
}

func TestAskUserWithoutChannelDoesNotBlock(t *testing.T) {
	args, _ := json.Marshal(map[string]any{
		"question": "选哪个？",
		"options":  []string{"甲", "乙"},
	})
	done := make(chan struct{})
	var out string
	var status ToolStatus
	go func() {
		out, status = NewAskUserTool(nil).ExecuteWithContext(context.Background(), string(args))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("无询问通道时 ask_user 阻塞了")
	}
	if status != ToolStatusSuccess || !strings.Contains(out, "基于已有信息继续") {
		t.Errorf("无通道应给出可继续的 tool result，status=%q out=%q", status, out)
	}
}

func TestAskUserCancelIsNotAChoice(t *testing.T) {
	ask := func(_ context.Context, _ string, _ []string) (string, bool, bool) {
		return "甲", true, true
	}
	args, _ := json.Marshal(map[string]any{
		"question": "选哪个？",
		"options":  []string{"甲", "乙"},
	})
	out, status := NewAskUserTool(ask).ExecuteWithContext(context.Background(), string(args))
	if status != ToolStatusSuccess {
		t.Fatalf("取消不是工具失败，status=%q", status)
	}
	if strings.Contains(out, "用户选择") || !strings.Contains(out, "用户未作答") {
		t.Errorf("取消不应被当成选择：%q", out)
	}
}

func TestAskUserHonorsCtxEvenIfAskerIgnoresIt(t *testing.T) {
	ask := func(_ context.Context, _ string, _ []string) (string, bool, bool) {
		return "甲", false, true
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	args, _ := json.Marshal(map[string]any{
		"question": "选哪个？",
		"options":  []string{"甲", "乙"},
	})
	out, _ := NewAskUserTool(ask).ExecuteWithContext(ctx, string(args))
	if !strings.Contains(out, "用户未作答") {
		t.Errorf("ctx 已取消时必须按未作答处理，got %q", out)
	}
}

// ExecuteTool 必须优先走 ContextTool：ask_user 的取消语义依赖这条分支。
type contextRecordingTool struct {
	used bool
}

func (t *contextRecordingTool) Name() string        { return "ctx_probe" }
func (t *contextRecordingTool) Description() string { return "probe" }
func (t *contextRecordingTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionToolUnionParam{}
}
func (t *contextRecordingTool) Execute(string) (string, ToolStatus) {
	return "execute", ToolStatusSuccess
}
func (t *contextRecordingTool) ExecuteWithContext(context.Context, string) (string, ToolStatus) {
	t.used = true
	return "ctx", ToolStatusSuccess
}

func TestExecuteToolPrefersContextBranch(t *testing.T) {
	probe := &contextRecordingTool{}
	out, _ := ExecuteTool(context.Background(), probe, "", false)
	if !probe.used || out != "ctx" {
		t.Errorf("ExecuteTool 未走 ContextTool 分支：used=%v out=%q", probe.used, out)
	}
}
