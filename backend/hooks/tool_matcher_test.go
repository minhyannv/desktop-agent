package hooks

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
)

func TestCanonicalToolName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Bash", "bash"},
		{"bash", "bash"},
		{"Read", "read_file"},
		{"read_file", "read_file"},
		{"Write", "write_file"},
		{"Edit", "edit_file"},
		{"WebFetch", "web_fetch"},
		{"AskUserQuestion", "ask_user"},
		{"SendEmail", "send_email"},
		{"LoadSkillResource", "load_skill_resource"},
		{"  Edit  ", "edit_file"},
		{"mcp__demo__fetch", "mcp__demo__fetch"},
		{"Task", "Task"}, // 未收录的工具名不强行改写
		{"", ""},
	}
	for _, tc := range cases {
		if got := CanonicalToolName(tc.in); got != tc.want {
			t.Errorf("CanonicalToolName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for k, v := range ToolAliases {
		if CanonicalToolName(k) != v {
			t.Errorf("ToolAliases[%q]=%q 与 CanonicalToolName 不一致", k, v)
		}
	}
}

func TestScriptMatcherAllowsAliasesListsAndRegex(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pre := func(tool string) scriptHookInput {
		return scriptHookInput{Event: ScriptEventPreToolUse, Tool: tool}
	}
	cases := []struct {
		name    string
		pattern string
		payload scriptHookInput
		want    bool
	}{
		{"空匹配全部", "", pre("bash"), true},
		{"星号匹配全部", "*", pre("read_file"), true},
		{"Claude 单名映射 Bash", "Bash", pre("bash"), true},
		{"Claude 单名不匹配其他工具", "Bash", pre("read_file"), false},
		{"Claude 单名精确不匹配前后缀", "Bash", pre("bash_extra"), false},
		{"原生名保留 bash", "bash", pre("bash"), true},
		{"原生名 bash 不误配 bash_extra", "bash", pre("bash_extra"), false},
		{"逗号列表 Claude 别名", "Edit, Write", pre("edit_file"), true},
		{"逗号列表第二项", "Edit, Write", pre("write_file"), true},
		{"逗号列表不命中", "Edit, Write", pre("bash"), false},
		{"竖线列表带空格", "Bash | Read", pre("bash"), true},
		{"竖线列表第二项", "Bash | Read", pre("read_file"), true},
		{"混合分隔符", "Bash, Read | Glob", pre("glob"), true},
		{"原生竖线列表", "bash|write_file", pre("write_file"), true},
		{"MCP 工具名列表精确匹配", "mcp__demo__fetch, Bash", pre("mcp__demo__fetch"), true},
		{"MCP 复杂正则", "mcp__.*", pre("mcp__demo__fetch"), true},
		{"MCP 复杂正则不命中", "mcp__.*", pre("bash"), false},
		{"显式锚定正则兼容", "^read_file$", pre("read_file"), true},
		{"显式锚定正则不命中", "^read_file$", pre("bash"), false},
		{"正则分组语法按正则处理", "^(bash|edit_file)$", pre("edit_file"), true},
		{"非法正则运行时按匹配处理", "[", pre("bash"), true},
		{"UserPromptSubmit 忽略 matcher", "Bash", scriptHookInput{Event: ScriptEventUserPromptSubmit}, true},
		{"Stop 忽略 matcher", "Bash", scriptHookInput{Event: ScriptEventStop}, true},
		{"SessionStart 简单列表匹配 source", "startup | resume", scriptHookInput{Event: ScriptEventSessionStart, Source: "resume"}, true},
		{"SessionStart 不匹配 source", "startup | resume", scriptHookInput{Event: ScriptEventSessionStart, Source: "compact"}, false},
		{"SessionStart 正则匹配 source", "^compact$", scriptHookInput{Event: ScriptEventSessionStart, Source: "compact"}, true},
		{"PreCompact 列表匹配 trigger", "manual|auto", scriptHookInput{Event: ScriptEventPreCompact, Trigger: "auto"}, true},
		{"SubagentStop 匹配 agent_type", "subagent", scriptHookInput{Event: ScriptEventSubagentStop, AgentType: "subagent"}, true},
		{"SessionEnd 匹配 reason", "clear|prompt_input_exit", scriptHookInput{Event: ScriptEventSessionEnd, Reason: "clear"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := scriptMatcherAllows(logger, tc.pattern, tc.payload); got != tc.want {
				t.Errorf("scriptMatcherAllows(%q, tool=%q) = %v, want %v", tc.pattern, tc.payload.Tool, got, tc.want)
			}
		})
	}
}

// 端到端验证 Claude 工具名与逗号列表能通过脚本执行链路命中原生工具。
func TestScriptHookMatcherClaudeAliasEndToEnd(t *testing.T) {
	for _, matcher := range []string{"Bash", "Bash, Edit", "Read | Bash"} {
		dir := t.TempDir()
		h := NewHookSystem()
		cfg := helperHook(ScriptEventPreToolUse, 5, "pre-check", dir)
		cfg.Matcher = matcher
		RegisterScriptHooks(h, func() []ScriptHookConfig { return []ScriptHookConfig{cfg} }, nil)
		call := &ToolCallCtx{ID: "call-1", Name: "bash", Input: map[string]any{"command": "echo bad"}, Cwd: dir, Ctx: context.Background()}
		if got := h.TriggerPreToolUse(call); got != "blocked by pre hook" {
			t.Fatalf("matcher %q 应命中 bash 并拦截，got %q", matcher, got)
		}
	}
}

func TestScriptMatcherRegexCacheBoundAndConcurrent(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				pattern := fmt.Sprintf("^tool_%d_%d$", g, i)
				if !scriptMatcherAllows(logger, pattern, scriptHookInput{Event: ScriptEventPreToolUse, Tool: fmt.Sprintf("tool_%d_%d", g, i)}) {
					t.Errorf("精确锚定正则 %q 应命中同名工具", pattern)
					return
				}
				// 穿插一个必然编译失败的正则，确认错误结果缓存也安全返回 match-all。
				bad := fmt.Sprintf("[%d", i)
				if !scriptMatcherAllows(logger, bad, scriptHookInput{Event: ScriptEventPreToolUse, Tool: "anything"}) {
					t.Errorf("非法正则 %q 应按匹配处理", bad)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	scriptMatcherCache.RLock()
	size := len(scriptMatcherCache.items)
	scriptMatcherCache.RUnlock()
	if size > scriptMatcherCacheLimit {
		t.Fatalf("正则缓存条目数 %d 超过上限 %d", size, scriptMatcherCacheLimit)
	}

	// 确保同一缓存实例反复命中结果一致（清空重建路径也覆盖到）。
	for i := 0; i < scriptMatcherCacheLimit+50; i++ {
		re1, err1 := compileScriptMatcher("^same$")
		re2, err2 := compileScriptMatcher("^same$")
		if err1 != nil || err2 != nil || re1.String() != "^same$" || !re2.MatchString("same") {
			t.Fatalf("缓存返回结果不一致: %v %v", err1, err2)
		}
	}
	// 清理测试写入的大量条目，避免影响同进程后续测试的缓存观测。
	scriptMatcherCache.Lock()
	scriptMatcherCache.items = make(map[string]compiledScriptMatcher)
	scriptMatcherCache.Unlock()
}
