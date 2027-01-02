package hooks

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// 权限询问必须尊重回合 ctx：Stop/Shutdown 后要么不弹窗，
// 要么即使 UI 返回允许也降级为拒绝，绝不执行用户已停止的操作。
func TestAskPermissionHonorsCanceledContext(t *testing.T) {
	t.Run("取消后不调用 asker", func(t *testing.T) {
		h := NewHookSystem()
		called := false
		h.SetAsker(func(context.Context, PermissionRequest) PermissionDecision {
			called = true
			return PermissionAllowOnce
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if dec := h.Approvals().AskPermission(PermissionRequest{Ctx: ctx, Scope: "bash"}, nil); dec != PermissionDeny {
			t.Errorf("已取消应拒绝，dec=%v", dec)
		}
		if called {
			t.Error("已取消时不应再弹窗")
		}
	})

	t.Run("asker 阻塞直到 ctx 取消", func(t *testing.T) {
		h := NewHookSystem()
		h.SetAsker(func(ctx context.Context, req PermissionRequest) PermissionDecision {
			<-ctx.Done()
			return PermissionAllowOnce // 模拟 UI 慢一步返回了允许
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if dec := h.Approvals().AskPermission(PermissionRequest{Ctx: ctx, Scope: "bash"}, nil); dec != PermissionDeny {
			t.Errorf("取消优先于迟到允许，dec=%v", dec)
		}
	})

	t.Run("正常路径允许", func(t *testing.T) {
		h := NewHookSystem()
		h.SetAsker(func(context.Context, PermissionRequest) PermissionDecision {
			return PermissionAllowOnce
		})
		if dec := h.Approvals().AskPermission(PermissionRequest{
			Ctx: context.Background(), Scope: "bash",
		}, nil); dec != PermissionAllowOnce {
			t.Errorf("正常允许应透传，dec=%v", dec)
		}
	})

	t.Run("未接入通道时安全拒绝", func(t *testing.T) {
		h := NewHookSystem()
		dec := h.Approvals().AskPermission(PermissionRequest{Ctx: context.Background(), Scope: "bash"}, []string{"bash"})
		if dec != PermissionDeny {
			t.Errorf("无人值守（无 asker）应拒绝，dec=%v", dec)
		}
	})
}

// 「本会话允许」把会话级闸门记入当前会话；记忆按会话隔离，删会话即丢弃。
func TestSessionApprovalMemory(t *testing.T) {
	h := NewHookSystem()
	h.SetAsker(func(_ context.Context, req PermissionRequest) PermissionDecision {
		return PermissionAllowSession
	})

	h.SetSession("s1")
	h.Approvals().AskPermission(PermissionRequest{Ctx: context.Background(), Scope: "write_file"}, []string{"write_file"})
	if !h.Approvals().IsAllowed("write_file") {
		t.Fatal("本会话允许后应记住审批对象")
	}

	h.SetSession("s2") // 切到另一个会话：不继承
	if h.Approvals().IsAllowed("write_file") {
		t.Error("其他会话不应继承审批记忆")
	}
	h.SetSession("s1") // 切回：仍然有效
	if !h.Approvals().IsAllowed("write_file") {
		t.Error("切回原会话审批记忆应仍有效")
	}
	h.DropSession("s1") // 删除会话：记忆丢弃
	if h.Approvals().IsAllowed("write_file") {
		t.Error("会话删除后审批记忆应丢弃")
	}
}

// fakePolicy 是测试用的审批策略：toolModes 未列出的工具与越过工作区一律每次审批。
type fakePolicy struct {
	toolModes map[string]PermissionMode
	outside   PermissionMode
}

func (p fakePolicy) ToolMode(tool string) PermissionMode {
	if m, ok := p.toolModes[tool]; ok {
		return m
	}
	return ModeAsk
}

func (p fakePolicy) OutsideWorkspaceMode() PermissionMode { return p.outside }

// recordingHook 构造带确认通道的 HookSystem：decisions 为按序返回的决策
// （用尽后重复最后一个），asked 记录每次弹窗的请求。
func recordingHook(decisions ...PermissionDecision) (h *HookSystem, asked *[]PermissionRequest) {
	h = NewHookSystem()
	asked = new([]PermissionRequest)
	i := 0
	h.SetAsker(func(_ context.Context, req PermissionRequest) PermissionDecision {
		*asked = append(*asked, req)
		dec := decisions[min(i, len(decisions)-1)]
		i++
		return dec
	})
	return h, asked
}

// runHook 以 cwd 为工作区跑一次权限 hook，返回回填文本（"" = 放行）与
// 调用上下文（用于断言 OutsideApproved）。
func runHook(h *HookSystem, policy PermissionPolicy, cwd, name string, input map[string]any) (string, *ToolCallCtx) {
	tc := &ToolCallCtx{Name: name, Input: input, Cwd: cwd, Ctx: context.Background()}
	return NewPermissionHook(h.Approvals(), policy)(tc), tc
}

func TestPermissionHookModes(t *testing.T) {
	ask := map[string]any{"question": "hi"}

	t.Run("每次审批：选择允许一次后每次调用都弹窗", func(t *testing.T) {
		h, asked := recordingHook(PermissionAllowOnce)
		for i := 0; i < 2; i++ {
			if out, _ := runHook(h, fakePolicy{}, t.TempDir(), "spawn_subagent", ask); out != "" {
				t.Fatalf("允许一次应放行，got %q", out)
			}
		}
		if len(*asked) != 2 {
			t.Fatalf("每次审批应弹窗 2 次，got %d", len(*asked))
		}
		for _, req := range *asked {
			if req.Tool != "spawn_subagent" || req.Reason == "" {
				t.Errorf("请求应带工具名与原因，got %+v", req)
			}
		}
	})

	t.Run("每次审批：弹窗选择本会话允许后当前会话免确认", func(t *testing.T) {
		h, asked := recordingHook(PermissionAllowSession)
		dir := t.TempDir()
		if out, _ := runHook(h, fakePolicy{}, dir, "bash", map[string]any{"command": "ls"}); out != "" {
			t.Fatalf("本会话允许应放行，got %q", out)
		}
		if len(*asked) != 1 {
			t.Fatalf("首次调用应弹窗一次，got %d", len(*asked))
		}
		if out, _ := runHook(h, fakePolicy{}, dir, "bash", map[string]any{"command": "ls"}); out != "" {
			t.Fatalf("同会话再次调用应免确认，got %q", out)
		}
		if len(*asked) != 1 {
			t.Fatalf("选择本会话允许后不应再次弹窗，got %d 次", len(*asked))
		}
		// 切到其他会话不继承临场授予的会话记忆。
		h.SetSession("other")
		if out, _ := runHook(h, fakePolicy{}, dir, "bash", map[string]any{"command": "ls"}); out != "" || len(*asked) != 2 {
			t.Fatalf("新会话应重新确认，out=%q asked=%d", out, len(*asked))
		}
	})

	t.Run("本会话审批：确认一次后当前会话免确认", func(t *testing.T) {
		h, asked := recordingHook(PermissionAllowSession)
		policy := fakePolicy{toolModes: map[string]PermissionMode{"write_file": ModeSession}}
		dir := t.TempDir()
		if out, _ := runHook(h, policy, dir, "write_file", map[string]any{"path": "a.txt"}); out != "" {
			t.Fatalf("本会话允许应放行，got %q", out)
		}
		if len(*asked) != 1 {
			t.Fatalf("会话级闸门应弹窗一次，got %+v", *asked)
		}
		if out, _ := runHook(h, policy, dir, "write_file", map[string]any{"path": "b.txt"}); out != "" {
			t.Fatalf("同会话再次调用应免确认，got %q", out)
		}
		if len(*asked) != 1 {
			t.Fatalf("不应再次弹窗，got %d 次", len(*asked))
		}
	})

	t.Run("无需审批：直接放行不弹窗", func(t *testing.T) {
		h, asked := recordingHook(PermissionDeny) // 一旦弹窗就会被拒，证明走的是免审批
		policy := fakePolicy{toolModes: map[string]PermissionMode{"mcp__lark__send_message": ModeAllow}}
		if out, _ := runHook(h, policy, t.TempDir(), "mcp__lark__send_message", ask); out != "" {
			t.Fatalf("无需审批应放行，got %q", out)
		}
		if len(*asked) != 0 {
			t.Fatalf("无需审批不应弹窗，got %d 次", len(*asked))
		}
	})

	t.Run("拒绝时短路并回填原因", func(t *testing.T) {
		h, _ := recordingHook(PermissionDeny)
		if out, _ := runHook(h, fakePolicy{}, t.TempDir(), "create_schedule_task", ask); out != "Permission denied by user" {
			t.Fatalf("拒绝应短路，got %q", out)
		}
	})

	t.Run("策略拒绝：不弹窗直接短路且不受会话许可影响", func(t *testing.T) {
		h, asked := recordingHook(PermissionAllowOnce)
		h.Approvals().Allow("bash")
		out, _ := runHook(h, fakePolicy{toolModes: map[string]PermissionMode{"bash": ModeDeny}}, t.TempDir(), "bash", map[string]any{"command": "ls"})
		if !strings.Contains(out, "approval policy") {
			t.Fatalf("策略拒绝应回填策略原因，got %q", out)
		}
		if len(*asked) != 0 {
			t.Fatalf("策略拒绝不应弹窗，got %d 次", len(*asked))
		}
	})

	t.Run("策略拒绝在无人值守下同样直接拒绝", func(t *testing.T) {
		h, asked := recordingHook(PermissionAllowOnce)
		hook := NewPermissionHook(h.Approvals(), fakePolicy{toolModes: map[string]PermissionMode{"bash": ModeDeny}})
		tc := &ToolCallCtx{Name: "bash", Unattended: true, Ctx: context.Background(),
			Input: map[string]any{"command": "ls"}}
		if out := hook(tc); !strings.Contains(out, "approval policy") || len(*asked) != 0 {
			t.Fatalf("策略拒绝应直接拒绝且不弹窗，out=%q asked=%d", out, len(*asked))
		}
	})

	t.Run("策略未注入时按每次审批", func(t *testing.T) {
		h, asked := recordingHook(PermissionAllowOnce)
		out, _ := runHook(h, nil, t.TempDir(), "read_file", map[string]any{"path": "a.txt"})
		if out != "" || len(*asked) != 1 {
			t.Fatalf("策略未注入应弹窗一次后放行，out=%q asked=%d", out, len(*asked))
		}
	})

	t.Run("无人值守：需确认即拒绝并提示改为无需审批", func(t *testing.T) {
		out, _ := runHook(NewHookSystem(), fakePolicy{}, t.TempDir(), "bash", map[string]any{"command": "ls"})
		if !strings.Contains(out, "unattended") || !strings.Contains(out, "allow") {
			t.Fatalf("无人值守拒绝文案应指明解法，got %q", out)
		}
	})
}

// 越过工作区：调用触及工作区外路径时加一道独立闸门，按「越过工作区」模式审批；
// 批准后置位 OutsideApproved 供路径类工具放行。
func TestPermissionHookOutsideWorkspace(t *testing.T) {
	// outsidePath 取工作区目录的兄弟路径，必然落在工作区外
	outsidePath := func(dir string) string { return filepath.Join(filepath.Dir(dir), "outside.txt") }

	t.Run("grep 工作区内免审批、越界仍需确认并置位许可", func(t *testing.T) {
		h, asked := recordingHook(PermissionAllowOnce)
		policy := fakePolicy{toolModes: map[string]PermissionMode{"grep": ModeAllow}, outside: ModeAsk}
		dir := t.TempDir()
		out, tc := runHook(h, policy, dir, "grep", map[string]any{"pattern": "x"})
		if out != "" || len(*asked) != 0 || tc.OutsideApproved {
			t.Errorf("工作区内 grep 应免审批且不置位越界许可: out=%q asked=%d", out, len(*asked))
		}
		out, tc = runHook(h, policy, dir, "grep", map[string]any{"pattern": "x", "path": outsidePath(dir)})
		if out != "" || len(*asked) != 1 || !tc.OutsideApproved {
			t.Errorf("越界 grep 应确认一次并置位 OutsideApproved: out=%q asked=%d", out, len(*asked))
		}
	})

	t.Run("工具免审批但越界仍需确认", func(t *testing.T) {
		h, asked := recordingHook(PermissionAllowOnce)
		policy := fakePolicy{toolModes: map[string]PermissionMode{"read_file": ModeAllow}, outside: ModeAsk}
		dir := t.TempDir()
		out, tc := runHook(h, policy, dir, "read_file", map[string]any{"path": outsidePath(dir)})
		if out != "" {
			t.Fatalf("允许后应放行，got %q", out)
		}
		if len(*asked) != 1 {
			t.Fatalf("越界应弹窗一次，got %d", len(*asked))
		}
		if !strings.Contains((*asked)[0].Reason, "工作区外路径") {
			t.Errorf("原因应说明越界，got %q", (*asked)[0].Reason)
		}
		if !tc.OutsideApproved {
			t.Error("批准越界后应置位 OutsideApproved")
		}
	})

	t.Run("越界本会话审批：确认一次后同会话免确认", func(t *testing.T) {
		h, asked := recordingHook(PermissionAllowSession)
		policy := fakePolicy{toolModes: map[string]PermissionMode{"read_file": ModeAllow}, outside: ModeSession}
		dir := t.TempDir()
		in := map[string]any{"path": outsidePath(dir)}
		if out, _ := runHook(h, policy, dir, "read_file", in); out != "" {
			t.Fatalf("本会话允许应放行，got %q", out)
		}
		if len(*asked) != 1 {
			t.Fatalf("越界会话级闸门应弹窗一次，got %+v", *asked)
		}
		// 另一个工具越界：审批对象按工具隔离，需重新确认
		if out, _ := runHook(h, policy, dir, "edit_file", in); out != "" || len(*asked) != 2 {
			t.Fatalf("另一工具越界应重新确认，out=%q asked=%d", out, len(*asked))
		}
	})

	t.Run("越界无需审批：不弹窗直接放行", func(t *testing.T) {
		h, asked := recordingHook(PermissionDeny)
		policy := fakePolicy{toolModes: map[string]PermissionMode{"read_file": ModeAllow}, outside: ModeAllow}
		dir := t.TempDir()
		out, tc := runHook(h, policy, dir, "read_file", map[string]any{"path": outsidePath(dir)})
		if out != "" || len(*asked) != 0 {
			t.Fatalf("越界免审批应直接放行，out=%q asked=%d", out, len(*asked))
		}
		if !tc.OutsideApproved {
			t.Error("越界免审批应置位 OutsideApproved")
		}
	})

	t.Run("工作区内调用不置位越界许可", func(t *testing.T) {
		h, _ := recordingHook(PermissionAllowOnce)
		policy := fakePolicy{toolModes: map[string]PermissionMode{"read_file": ModeAllow}}
		out, tc := runHook(h, policy, t.TempDir(), "read_file", map[string]any{"path": "a.txt"})
		if out != "" || tc.OutsideApproved {
			t.Errorf("工作区内调用应放行且不置位越界许可，out=%q outside=%v", out, tc.OutsideApproved)
		}
	})

	t.Run("工具与越界合并为一次弹窗", func(t *testing.T) {
		h, asked := recordingHook(PermissionAllowOnce)
		// bash 默认每次审批 + 越界每次审批：两道闸门合并成一次确认
		dir := t.TempDir()
		cmd := map[string]any{"command": "cp a.txt " + outsidePath(dir)}
		if out, _ := runHook(h, fakePolicy{outside: ModeAsk}, dir, "bash", cmd); out != "" {
			t.Fatalf("允许后应放行，got %q", out)
		}
		if len(*asked) != 1 {
			t.Fatalf("两道闸门应合并为一次弹窗，got %d", len(*asked))
		}
		reason := (*asked)[0].Reason
		if !strings.Contains(reason, "执行命令") || !strings.Contains(reason, "工作区外路径") {
			t.Errorf("原因应同时包含两道闸门，got %q", reason)
		}
	})

	t.Run("越界被拒：回填拒绝", func(t *testing.T) {
		h, _ := recordingHook(PermissionDeny)
		policy := fakePolicy{toolModes: map[string]PermissionMode{"read_file": ModeAllow}, outside: ModeAsk}
		dir := t.TempDir()
		if out, _ := runHook(h, policy, dir, "read_file", map[string]any{"path": outsidePath(dir)}); out == "" {
			t.Fatal("越界被拒应短路")
		}
	})

	t.Run("越界策略拒绝：工具免审批也直接拒绝且不置位许可", func(t *testing.T) {
		h, asked := recordingHook(PermissionAllowOnce)
		policy := fakePolicy{toolModes: map[string]PermissionMode{"read_file": ModeAllow}, outside: ModeDeny}
		dir := t.TempDir()
		out, tc := runHook(h, policy, dir, "read_file", map[string]any{"path": outsidePath(dir)})
		if !strings.Contains(out, "approval policy") || !strings.Contains(out, "工作区外路径") {
			t.Fatalf("越界策略拒绝应回填越界原因，got %q", out)
		}
		if len(*asked) != 0 {
			t.Fatalf("越界策略拒绝不应弹窗，got %d 次", len(*asked))
		}
		if tc.OutsideApproved {
			t.Error("越界策略拒绝不应置位 OutsideApproved")
		}
	})
}

// 硬拒绝不受审批模式影响：即便配置为无需审批、确认通道一律放行，也必须拒绝。
func TestHardDenyIgnoresApprovalMode(t *testing.T) {
	h, _ := recordingHook(PermissionAllowOnce)
	policy := fakePolicy{toolModes: map[string]PermissionMode{"bash": ModeAllow}, outside: ModeAllow}
	for _, cmd := range []string{"sudo ls", "shutdown -h now", "rm -rf /", "rm -rf ~"} {
		if out, _ := runHook(h, policy, t.TempDir(), "bash", map[string]any{"command": cmd}); out == "" {
			t.Errorf("%q 应被硬拒绝", cmd)
		}
	}
}

// 只有工作区外的绝对路径才算越界：工作区内路径、相对路径、常用无害重定向目标
// 以及读取类命令都不触发越界闸门。
func TestBashOutsideTargets(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(filepath.Dir(dir), "x.txt")
	cases := []struct {
		cmd  string
		want int
	}{
		{"cp a.txt " + outside, 1},                                  // cp 到工作区外
		{"mv " + outside + " b.txt", 1},                             // 从工作区外移动
		{"echo hi > " + outside, 1},                                 // 重定向到工作区外
		{"echo hi 2> " + outside, 1},                                // 标准错误重定向到工作区外
		{"echo hi 1> " + outside, 1},                                // 带 fd 编号的重定向
		{"echo hi &> " + outside, 1},                                // &> 合并重定向
		{"echo hi >> " + outside, 1},                                // 追加重定向
		{"cp a.txt --target-directory=" + filepath.Dir(outside), 1}, // 长选项目标目录
		{"cp -t " + filepath.Dir(outside) + " a.txt", 1},            // -t 目标目录
		{"cp a.txt " + filepath.Join(dir, "b.txt"), 0},              // 工作区内
		{"cp a.txt b.txt", 0},                                       // 相对路径
		{"echo hi > /dev/null", 0},                                  // 无害目标
		{"cat " + outside, 0},                                       // 读取类命令：不在绊线范围
		{"cat a.txt | grep x", 0},                                   // 无越界参数
	}
	for _, c := range cases {
		if got := bashOutsideTargets(c.cmd, dir); len(got) != c.want {
			t.Errorf("bashOutsideTargets(%q) = %v, want %d 个越界目标", c.cmd, got, c.want)
		}
	}
}
