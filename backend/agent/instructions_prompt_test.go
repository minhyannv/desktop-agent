package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"desktop-agent/backend/hooks"
	"desktop-agent/backend/tools"
	"desktop-agent/backend/workspace"
)

func TestAssembleSystemPromptInstructionOrderAndOmission(t *testing.T) {
	// 没有指令与时间工具时，不含优先级/时间块。
	base := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash"},
		"workspace":     "/w",
	})
	for _, absent := range []string{instructionPrioritySection, timeSection, "User instructions", "Project instructions"} {
		if strings.Contains(base, absent) {
			t.Errorf("空指令时不应出现 %q:\n%s", absent, base)
		}
	}

	prompt := assembleSystemPrompt(map[string]any{
		"enabled_tools":        []string{"bash", "get_current_time", "todo_write"},
		"workspace":            "/w",
		"user_instructions":    "全局偏好：中文",
		"project_instructions": "项目约定：先测试",
	})
	order := []string{
		identitySection,
		instructionPrioritySection,
		"User instructions (global):\n全局偏好：中文",
		"Project instructions (current workspace root AGENTS.md):\n项目约定：先测试",
		todoSection,
		timeSection,
		"Available tools: bash, get_current_time, todo_write",
		"Working directory: /w",
	}
	last := -1
	for _, part := range order {
		idx := strings.Index(prompt, part)
		if idx < 0 {
			t.Fatalf("系统提示缺少 %q:\n%s", part, prompt)
		}
		if idx < last {
			t.Errorf("系统提示片段顺序错误：%q 出现在前一片段之前", part)
		}
		last = idx
	}

	// 禁用 get_current_time 后不注入时间说明。
	noTime := assembleSystemPrompt(map[string]any{
		"enabled_tools": []string{"bash"},
		"workspace":     "/w",
	})
	if strings.Contains(noTime, timeSection) {
		t.Error("get_current_time 不可用时不应注入时间说明")
	}
}

func TestAgentInjectsInstructionsAndRefreshesAtTurnStart(t *testing.T) {
	dataDir := t.TempDir()
	work := filepath.Join(dataDir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	ws := workspace.NewRoot(work, workspace.Options{})

	var mu sync.Mutex
	var firstSystem string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		if firstSystem == "" && len(req.Messages) > 0 {
			firstSystem = req.Messages[0].Content
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("完成"))
	}))
	defer srv.Close()

	// 先写入全局与项目指令，再构造 Agent（NewAgent 初始加载）。
	if err := os.WriteFile(filepath.Join(dataDir, "instructions.md"), []byte("全局 v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	projectFile := filepath.Join(work, "AGENTS.md")
	if err := os.WriteFile(projectFile, []byte("项目 v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	ag := buildRunTestAgentIn(t, srv.URL, dataDir, ws)

	// 回合前外部修改全局与项目指令：回合起点应刷新并使用新内容。
	if err := os.WriteFile(filepath.Join(dataDir, "instructions.md"), []byte("全局 v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projectFile, []byte("项目 v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	ag.Run(context.Background(), "你好")

	mu.Lock()
	got := firstSystem
	mu.Unlock()
	for _, want := range []string{
		"User instructions (global):\n全局 v2",
		"Project instructions (current workspace root AGENTS.md):\n项目 v2",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("系统提示缺少回合起点刷新后的指令 %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "v1") {
		t.Errorf("系统提示不应残留旧指令:\n%s", got)
	}

	// 切换工作区后 RefreshContext 应刷新项目指令。
	work2 := filepath.Join(dataDir, "work2")
	if err := os.MkdirAll(work2, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work2, "AGENTS.md"), []byte("项目 B"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ws.Switch(work2); err != nil {
		t.Fatal(err)
	}
	ag.RefreshContext()
	prompt := ag.systemPrompt()
	if !strings.Contains(prompt, "项目 B") || strings.Contains(prompt, "项目 v2") {
		t.Errorf("切换工作区后项目指令未刷新:\n%s", prompt)
	}
}

func TestSpawnSubagentInjectsInstructions(t *testing.T) {
	var mu sync.Mutex
	var systemContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		if len(req.Messages) > 0 {
			systemContent = req.Messages[0].Content
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatCompletionJSON("done"))
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	work := filepath.Join(dataDir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "instructions.md"), []byte("全局偏好"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "AGENTS.md"), []byte("项目约定"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := openai.NewClient(
		option.WithBaseURL(srv.URL),
		option.WithAPIKey("test"),
		option.WithUnsafeAllowHTTP(),
	)
	ag := &Agent{
		client:    client,
		model:     "m",
		hooks:     hooks.NewHookSystem(),
		subTools:  tools.NewToolRegistry(),
		dataDir:   dataDir,
		workspace: workspace.NewRoot(work, workspace.Options{}),
	}
	if got := ag.spawnSubagent(context.Background(), "做点事"); got != "done" {
		t.Fatalf("子代理结果 = %q, want done", got)
	}
	mu.Lock()
	got := systemContent
	mu.Unlock()
	for _, want := range []string{"项目约定", "全局偏好", instructionPrioritySection} {
		if !strings.Contains(got, want) {
			t.Errorf("子代理系统提示缺少 %q:\n%s", want, got)
		}
	}
}
