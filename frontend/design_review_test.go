package frontend

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// TestBlockingDialogStaysAboveSettings 确保权限确认这类阻断式弹窗压在普通弹窗上层：
// 普通弹窗在阻断弹窗期间保持挂载（滚动位置与输入草稿不丢），但点击命中与按钮结算只属于最上层的阻断弹窗。
func TestBlockingDialogStaysAboveSettings(t *testing.T) {
	app, _ := newTestApp("settings")
	app.openSettings()
	app.perm.pending = &backend.PermissionRequest{Tool: "bash", Reason: "run command"}
	app.perm.result = make(chan backend.PermissionDecision, 1)
	app.perm.open = true

	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "权限确认", true)
	expectLabel(t, tt, "模型（1）", true) // 普通弹窗保持挂载在底层，不卸载重建
	if err := tt.Click("拒绝"); err != nil {
		t.Fatalf("阻断式弹窗必须可点击结算: %v", err)
	}
	if app.perm.pending != nil {
		t.Fatal("点击拒绝应结算权限请求")
	}
	if !app.settings.open {
		t.Fatal("阻断弹窗结算后普通弹窗应保持打开状态")
	}
}

// TestSettingsRejectsOpenWhileBlockingDialog 打开设置时若存在阻断弹窗，应拒绝叠加并给出提示。
func TestSettingsRejectsOpenWhileBlockingDialog(t *testing.T) {
	app, _ := newTestApp("chat")
	app.confirm.pending = &confirmRequest{title: "删除会话", action: "删除"}
	app.openSettings()
	if app.settings.open {
		t.Fatal("阻断弹窗存在时不应打开设置")
	}
	if app.notice.notice == "" {
		t.Fatal("拒绝打开设置应给出提示")
	}
}

// TestNoticeToastClickDismisses 提示本体可点击关闭；Selectable 文本会吞掉点击，需直接绑定。
func TestNoticeToastClickDismisses(t *testing.T) {
	app, _ := newTestApp("chat")
	app.showNotice("提示测试", true)
	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "提示测试", true)
	if err := tt.Click("提示测试"); err != nil {
		t.Fatal(err)
	}
	if app.notice.notice != "" {
		t.Fatal("点击提示应关闭提示")
	}
}

// TestNoticeToastAboveSettingsDialog 确保全局提示在弹窗之上渲染，弹窗内触发的反馈不会被遮罩压暗。
func TestNoticeToastAboveSettingsDialog(t *testing.T) {
	app, _ := newTestApp("settings")
	app.openSettings()
	app.showNotice("保存成功测试", true)

	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "保存成功测试", true)
	if err := tt.Click("保存成功测试"); err != nil {
		t.Fatalf("提示应浮在弹窗之上且可点击关闭: %v", err)
	}
	if app.notice.notice != "" {
		t.Fatal("点击提示应关闭提示")
	}
	if !app.settings.open {
		t.Fatal("关闭提示不应影响设置弹窗")
	}
}

// TestListSearchBoxesShareWidthAndPlacement 统一列表页搜索框：都位于页头下方、宽度相同。
func TestListSearchBoxesShareWidthAndPlacement(t *testing.T) {
	cases := []struct {
		name        string
		nav         string
		placeholder string
		prepare     func(app *chatApp, fake *fakeBackend)
	}{
		{"cron", "cron", "搜索内容 / 调度 / 状态", func(app *chatApp, _ *fakeBackend) {
			app.cron.jobs = []backend.CronJob{{ID: "j1", Kind: backend.CronKindRecurring, Cron: "0 9 * * *", Prompt: "p", State: backend.CronStateActive}}
		}},
		{"tools", "tools", "搜索名称 / 描述", func(app *chatApp, fake *fakeBackend) {
			fake.tools = []backend.ToolInfo{{Name: "bash", Description: "shell", Enabled: true}}
			app.applyStateSnapshots(stateSnapshots{version: 1, tools: fake.tools})
		}},
		{"skills", "skills", "搜索名称 / 描述", func(app *chatApp, _ *fakeBackend) {
			app.snapshots.skills = []backend.SkillEntry{{Name: "s1", Description: "d", Enabled: true}}
		}},
		{"memory", "memory", "搜索标题或正文", func(app *chatApp, _ *fakeBackend) {
			app.snapshots.memories = []backend.MemorySummary{{Title: "m1", Preview: "p"}}
		}},
		{"mcp", "tools", "搜索名称 / 地址 / 工具", func(app *chatApp, _ *fakeBackend) {
			app.toolPanel.tab = "mcp"
			app.snapshots.mcps = []backend.MCPServerStatus{{Name: "fs", Transport: "stdio", Enabled: true}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, fake := newTestApp(tc.nav)
			tc.prepare(app, fake)
			tt := ui.NewTester(app.view, 1000, 700)
			var found bool
			for _, info := range tt.AccessAll() {
				if info.Role != ui.RoleTextField || info.Placeholder != tc.placeholder {
					continue
				}
				found = true
				if info.Bounds.W != searchBoxWidth {
					t.Errorf("搜索框宽度 = %.0f, want %d", info.Bounds.W, searchBoxWidth)
				}
			}
			if !found {
				t.Fatalf("未找到占位符为 %q 的搜索框", tc.placeholder)
			}
		})
	}
}

// TestModelAdvancedFoldsWithSummary 模型高级参数默认折叠，摘要展示已填参数。
func TestModelAdvancedFoldsWithSummary(t *testing.T) {
	app, fake := newTestApp("settings")
	temp := 0.7
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1", Temperature: &temp, ReasoningEffort: "high"}}
	fake.cfg.ActiveModel = "m1"
	app.openSettings()

	tt := ui.NewTester(app.view, 900, 700)
	expectLabel(t, tt, "高级参数：温度 0.7 · 思考 高", true)
	expectLabel(t, tt, "温度", false)
	if err := tt.Click("高级参数"); err != nil {
		t.Fatalf("展开高级参数: %v", err)
	}
	expectLabel(t, tt, "温度", true)
	expectLabel(t, tt, "收起高级参数", true)
}

// TestPermissionToolCustomizationFolds 审批面板默认只展示全局审批，
// 按工具定制折叠并标出已单独配置数量。
func TestPermissionToolCustomizationFolds(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.perm = backend.PermissionSettings{
		Default:          backend.PermissionModeAsk,
		OutsideWorkspace: backend.PermissionModeAsk,
		ToolNames:        []string{"bash", "read_file"},
		Tools:            map[string]string{"bash": backend.PermissionModeAllow},
	}
	app.settings.tab = 3
	app.settings.perm = fake.perm
	app.openSettings()

	tt := ui.NewTester(app.view, 1000, 800)
	expectLabel(t, tt, "默认审批", true)
	expectLabel(t, tt, "按工具定制（已配置 1）", true)
	expectLabel(t, tt, "bash", false)
	if err := tt.Click("按工具定制（已配置 1）"); err != nil {
		t.Fatalf("展开按工具定制: %v", err)
	}
	expectLabel(t, tt, "bash", true)
	expectLabel(t, tt, "read_file", true)
	expectLabel(t, tt, "收起按工具定制", true)
}

// TestHookDeleteAsksConfirm 删除 Hook 与会话/技能/记忆等删除一致，必须二次确认后才写盘。
func TestHookDeleteAsksConfirm(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.hooks = []backend.ScriptHookConfig{{Event: "PreToolUse", Command: "echo"}}
	app.settings.tab = 1
	app.openSettings()

	tt := ui.NewTester(app.view, 1000, 700)
	if err := tt.Click("⋯"); err != nil {
		t.Fatalf("应能点击 Hook 操作菜单: %v", err)
	}
	if err := tt.ChooseMenuItem("删除"); err != nil {
		t.Fatalf("应能选择删除项: %v", err)
	}
	if app.confirm.pending == nil || !app.confirm.open {
		t.Fatal("删除 Hook 应先弹出二次确认")
	}
	if len(fake.hooks) != 1 || len(app.settings.hooksDraft) != 1 {
		t.Fatal("确认前不应删除 Hook")
	}
	app.resolveConfirm(true)
	if len(fake.hooks) != 0 {
		t.Fatal("确认后应删除 Hook")
	}
}
