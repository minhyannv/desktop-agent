package frontend

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// 运行历史只在定时任务页（或有运行中的任务）拉取，其余页面不产生 N 次文件读。
func TestCronRunsFetchedOnlyWhenNeeded(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.jobs = []backend.CronJob{{ID: "j1"}}
	if sn := app.fetchStateSnapshots("chat"); sn.cronRuns != nil {
		t.Error("对话页不应拉取运行历史")
	}
	if fake.cronRunsCalls != 0 {
		t.Errorf("对话页 CronRuns 调用 = %d, want 0", fake.cronRunsCalls)
	}
	_ = app.fetchStateSnapshots("cron")
	if fake.cronRunsCalls != 1 {
		t.Errorf("定时任务页 CronRuns 调用 = %d, want 1", fake.cronRunsCalls)
	}
}

// 按页面裁剪快照数据：非当前页的较重数据不拉取，避免每 2 秒读记忆库等；
// 对话页补会话/待办/上下文，工具页补 MCP，记忆页补记忆摘要。
func TestSnapshotsScopedByPage(t *testing.T) {
	app, fake := newTestApp("chat")
	_ = app.fetchStateSnapshots("chat")
	if fake.todoCalls != 1 || fake.sessionCalls != 1 {
		t.Errorf("对话页应拉取待办与会话，todo=%d session=%d", fake.todoCalls, fake.sessionCalls)
	}
	if fake.mcpListCalls != 0 || fake.memoryCalls != 0 {
		t.Errorf("对话页不应拉取 MCP/记忆，mcp=%d memory=%d", fake.mcpListCalls, fake.memoryCalls)
	}
	if fake.configCalls != 0 {
		t.Errorf("任何页面的轮询都不应调用 Config()，calls=%d", fake.configCalls)
	}

	_ = app.fetchStateSnapshots("tools")
	if fake.mcpListCalls != 1 || fake.todoCalls != 1 || fake.sessionCalls != 1 || fake.memoryCalls != 0 {
		t.Errorf("工具页应只补 MCP：mcp=%d todo=%d session=%d memory=%d",
			fake.mcpListCalls, fake.todoCalls, fake.sessionCalls, fake.memoryCalls)
	}

	_ = app.fetchStateSnapshots("memory")
	if fake.memoryCalls != 1 || fake.mcpListCalls != 1 || fake.todoCalls != 1 {
		t.Errorf("记忆页应只补记忆摘要：memory=%d mcp=%d todo=%d",
			fake.memoryCalls, fake.mcpListCalls, fake.todoCalls)
	}
}

// 窗口隐藏暂停轮询；最小化按固定 tick 间隔降频；恢复正常后立即轮询。
func TestPollAllowedVisibilityPolicy(t *testing.T) {
	skip := 0
	if pollAllowed(false, false, &skip) {
		t.Fatal("隐藏时不应轮询")
	}
	if !pollAllowed(true, false, &skip) {
		t.Fatal("可见且非最小化应立即轮询")
	}
	for i := 1; i < minimizedPollEvery; i++ {
		if pollAllowed(true, true, &skip) {
			t.Fatalf("最小化第 %d tick 不应轮询", i)
		}
	}
	if !pollAllowed(true, true, &skip) {
		t.Fatal("最小化到降频间隔应轮询一次")
	}
	if !pollAllowed(true, false, &skip) {
		t.Fatal("从最小化恢复可见应立即轮询")
	}
	if pollAllowed(false, false, &skip) {
		t.Fatal("隐藏应重置跳过后暂停")
	}
}

// cron 触发/结束事件即时更新运行态，使快任务可见。
// 运行历史与运行次数经统一快照通道后台刷新（窗口未就绪时静默跳过），
// 事件处理器只做纯内存更新 + 触发补拉，不在 UI 线程读磁盘。
func TestCronEventsUpdateStateImmediately(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronFire, Tool: "j1", Text: "检查"})
	if !app.cron.running["j1"] {
		t.Fatal("触发事件应即时置运行态")
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronEnd, Tool: "j1",
		Status: "failed", Text: "超时", Detail: "耗时 10s"})
	if app.cron.running["j1"] {
		t.Error("结束事件应即时清运行态")
	}
}

// 事件先于在途快照到达时，旧快照不得把刚结束的任务写回「运行中」；
// 新快照则要与尚未结束的乐观态合并。
func TestCronSnapshotDoesNotUndoRunningEvents(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronFire, Tool: "j1", Text: "开始"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronEnd, Tool: "j1",
		Status: backend.CronStatusCompleted, Text: "完成"})
	seqAtEnd := app.snapshotSeq.Load()

	// 在途旧快照（序号不晚于结束事件）携带 stale 的 running=true。
	app.applyStateSnapshots(stateSnapshots{
		seq:         seqAtEnd,
		cronRunning: map[string]bool{"j1": true},
	})
	if app.cron.running["j1"] {
		t.Error("旧快照不应把已结束任务写回运行中")
	}

	// 新快照可覆盖，但必须保留尚未收到 end 的乐观态。
	app.cron.pending["j2"] = true
	app.applyStateSnapshots(stateSnapshots{
		seq:         seqAtEnd + 1,
		cronRunning: map[string]bool{"j1": false},
	})
	if !app.cron.running["j2"] {
		t.Error("新快照应合并未结算的乐观运行态")
	}
}

// cron 结束事件不进对话流：完成通知走邮件。
func TestCronEndNeverAddsSystemLine(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronEnd, Tool: "j1",
		Status: "completed", Text: "项目进度正常", Detail: "耗时 3s"})
	if len(app.entries) != 0 {
		t.Fatalf("cron_end 不应进对话流（通知走邮件），entries = %d", len(app.entries))
	}
}

// 输入框左下角选择器切换模型：写盘、即时同步、正向回执；未知模型给出失败提示。
func TestSelectModel(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1"}, {Name: "m2"}}
	app.syncConfigNow()
	app.selectModel("m2")
	if fake.cfg.ActiveModel != "m2" || app.model.activeModel != "m2" {
		t.Errorf("切换未生效：backend=%q ui=%q", fake.cfg.ActiveModel, app.model.activeModel)
	}
	if !app.notice.noticeOK || app.notice.notice == "" {
		t.Errorf("成功切换应有正向回执，notice=%q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
	app.selectModel("nope")
	if fake.cfg.ActiveModel != "m2" || app.model.activeModel != "m2" {
		t.Errorf("非法切换不应改动选中项：backend=%q ui=%q", fake.cfg.ActiveModel, app.model.activeModel)
	}
	if app.notice.noticeOK {
		t.Error("非法切换应给出警示回执")
	}
}

// 轮询快照不同步 Config（避免周期读指令文件）；配置变更经 syncConfigNow 即时同步模型，
// 而未携带模型字段的快照不得清空当前选择器。
func TestSnapshotsSyncModels(t *testing.T) {
	app, fake := newTestApp("chat")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.model.activeModel = "m1"
	fake.cfg.Models = []backend.ModelEntry{{Name: "x"}, {Name: "y"}}
	fake.cfg.ActiveModel = "y"

	app.applyStateSnapshots(app.fetchStateSnapshots("chat"))
	if fake.configCalls != 0 {
		t.Errorf("周期快照不应调用 Config()，calls=%d", fake.configCalls)
	}
	if len(app.model.models) != 1 || app.model.activeModel != "m1" {
		t.Errorf("未带模型字段的快照不应清空/覆盖模型状态，models=%+v active=%q", app.model.models, app.model.activeModel)
	}

	app.syncConfigNow()
	if fake.configCalls != 1 {
		t.Errorf("syncConfigNow 应读取一次 Config()，calls=%d", fake.configCalls)
	}
	if len(app.model.models) != 2 || app.model.activeModel != "y" {
		t.Errorf("配置同步未更新模型状态，models=%+v active=%q", app.model.models, app.model.activeModel)
	}
}

// 快照合并分支：未携带的项（nil）沿用缓存，activeModel 空串不覆盖当前选中。
func TestApplyStateSnapshotsMergeBranches(t *testing.T) {
	app, _ := newTestApp("cron")
	app.cron.runs = map[string][]backend.CronRunRecord{"j1": {{Status: "completed"}}}
	app.cron.running = map[string]bool{"j1": true}
	app.model.activeModel = "m1"
	app.applyStateSnapshots(stateSnapshots{seq: 1}) // cronRuns/cronRunning/activeModel 全零值
	if len(app.cron.runs["j1"]) != 1 {
		t.Error("nil cronRuns 应沿用运行历史缓存")
	}
	if !app.cron.running["j1"] {
		t.Error("nil cronRunning 应沿用运行态缓存")
	}
	if app.model.activeModel != "m1" {
		t.Errorf("空 activeModel 不应覆盖当前选中，got %q", app.model.activeModel)
	}
}

// 快照内容未变化时开关指针稳定：Switch 跨帧绑定同一 *bool，
// 每 2 秒重建指针会让开关状态与已提交值错位。
func TestTogglePointerStable(t *testing.T) {
	app, fake := newTestApp("tools")
	fake.tools = []backend.ToolInfo{{Name: "read_file", Enabled: true}}
	app.applyStateSnapshots(stateSnapshots{seq: 1, tools: fake.tools})
	p1 := app.toggles.toolOn.on["read_file"]
	app.applyStateSnapshots(stateSnapshots{seq: 2, tools: fake.tools}) // 相同内容的新快照
	if p2 := app.toggles.toolOn.on["read_file"]; p2 != p1 {
		t.Error("未变化的快照不应重建开关指针")
	}
}

// 旧快照后到时不得覆盖新快照（切页补拉与定时轮询两个 goroutine 并发）。
func TestStaleSnapshotIgnored(t *testing.T) {
	app, _ := newTestApp("chat")
	app.applyStateSnapshots(stateSnapshots{seq: 5, todos: []backend.Todo{{Content: "new"}}})
	app.applyStateSnapshots(stateSnapshots{seq: 4, todos: []backend.Todo{{Content: "old"}}})
	if len(app.snapshots.todos) != 1 || app.snapshots.todos[0].Content != "new" {
		t.Errorf("旧快照覆盖了新值，todos = %+v", app.snapshots.todos)
	}
}

// TestApplyStateSnapshotsKeyMergeBranches 表驱动覆盖 applyStateSnapshots 的三个合并分支：
//   - 缓存沿用：快照未变化时跳过开关图重建，保持 *bool 指针跨帧稳定；
//   - cronRunning 兜底：快照未带运行态时沿用前端乐观态，带了则整体覆盖；
//   - 空 activeModel：不覆盖当前选中，前后端均无选中时显示「选择模型」。
func TestApplyStateSnapshotsKeyMergeBranches(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(app *chatApp, fake *fakeBackend)
		snap   stateSnapshots
		verify func(t *testing.T, app *chatApp, fake *fakeBackend)
	}{
		{
			name: "技能快照未变化：跳过开关图重建",
			snap: stateSnapshots{seq: 1, skills: []backend.SkillEntry{{Name: "s1", Enabled: true}}},
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				p1 := app.toggles.skillOn.on["s1"]
				if p1 == nil || !*p1 {
					t.Fatalf("首次应用应建立技能开关，skillOn = %+v", app.toggles.skillOn)
				}
				// 相同内容的新快照：开关指针必须稳定（Switch 跨帧绑定同一 *bool）。
				app.applyStateSnapshots(stateSnapshots{seq: 2, skills: []backend.SkillEntry{{Name: "s1", Enabled: true}}})
				if p2 := app.toggles.skillOn.on["s1"]; p2 != p1 {
					t.Error("未变化的技能快照不应重建开关指针")
				}
			},
		},
		{
			name: "MCP 快照未变化：跳过开关图重建",
			snap: stateSnapshots{seq: 1, mcps: []backend.MCPServerStatus{
				{Name: "srv", Enabled: true, ToolNames: []string{"toolA"}},
			}},
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				s1 := app.toggles.mcpOn.on["srv"]
				t1 := app.toggles.mcpToolOn.on["srv|toolA"]
				if s1 == nil || !*s1 {
					t.Fatalf("首次应用应建立服务器级开关，mcpOn = %+v", app.toggles.mcpOn)
				}
				if t1 == nil || !*t1 {
					t.Fatalf("首次应用应建立逐工具开关，mcpToolOn = %+v", app.toggles.mcpToolOn)
				}
				app.applyStateSnapshots(stateSnapshots{seq: 2, mcps: []backend.MCPServerStatus{
					{Name: "srv", Enabled: true, ToolNames: []string{"toolA"}},
				}})
				if p := app.toggles.mcpOn.on["srv"]; p != s1 {
					t.Error("未变化的 MCP 快照不应重建服务器级开关指针")
				}
				if p := app.toggles.mcpToolOn.on["srv|toolA"]; p != t1 {
					t.Error("未变化的 MCP 快照不应重建逐工具开关指针")
				}
			},
		},
		{
			name: "内置工具快照变化：开关图按新快照重建",
			snap: stateSnapshots{seq: 1, tools: []backend.ToolInfo{{Name: "t1", Enabled: true}}},
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				p1 := app.toggles.toolOn.on["t1"]
				if p1 == nil || !*p1 {
					t.Fatalf("首次应用应建立工具开关，toolOn = %+v", app.toggles.toolOn)
				}
				// 变化快照：禁用 t1、新增 t2 —— 开关图内容必须跟上。
				app.applyStateSnapshots(stateSnapshots{seq: 2, tools: []backend.ToolInfo{
					{Name: "t1", Enabled: false}, {Name: "t2", Enabled: true},
				}})
				on := app.toggles.toolOn.on
				if p := on["t1"]; p == nil || *p {
					t.Errorf("快照变化后 t1 开关应关闭：toolOn = %+v", on)
				}
				if p := on["t2"]; p == nil || !*p {
					t.Errorf("新增工具 t2 应出现在开关图：toolOn = %+v", on)
				}
				if on["t1"] == p1 {
					t.Error("快照变化应重建开关指针（换新 *bool 才能绑到新值）")
				}
			},
		},
		{
			name: "后端快照未带 cron 运行态：沿用事件置位的乐观运行态",
			setup: func(app *chatApp, _ *fakeBackend) {
				// 触发即置运行态：快任务可能整个「运行中」阶段都落在两次轮询之间。
				app.handleEvent(backend.AgentEvent{Kind: backend.EventCronFire, Tool: "j1"})
			},
			snap: stateSnapshots{seq: 1}, // cronRunning 为 nil：本轮快照未带运行态
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				if !app.cron.running["j1"] {
					t.Error("nil 运行态快照不应清掉乐观置位的运行态")
				}
			},
		},
		{
			name: "后端快照带 cron 运行态：按后端整体覆盖",
			setup: func(app *chatApp, _ *fakeBackend) {
				app.cron.running = map[string]bool{"j1": true, "j2": true}
			},
			snap: stateSnapshots{seq: 1, cronRunning: map[string]bool{"j2": true}},
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				if app.cron.running["j1"] {
					t.Error("后端运行态应整体覆盖：已结束的 j1 应清除")
				}
				if !app.cron.running["j2"] {
					t.Error("后端运行中的 j2 应保留")
				}
			},
		},
		{
			name: "空 activeModel：不覆盖前端当前选中模型",
			setup: func(app *chatApp, _ *fakeBackend) {
				app.model.activeModel = "m1" // 后端快照已无活跃模型，前端保留上次选中
			},
			snap: stateSnapshots{seq: 1}, // activeModel 为空
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				if app.model.activeModel != "m1" {
					t.Errorf("空 activeModel 不应覆盖当前选中，got %q", app.model.activeModel)
				}
			},
		},
		{
			name: "前后端均无活跃模型：选择器显示「选择模型」",
			setup: func(app *chatApp, _ *fakeBackend) {
				app.model.activeModel = "" // 启动时后端就没有活跃模型
			},
			snap: stateSnapshots{seq: 1}, // activeModel 仍为空
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				tt := ui.NewTester(app.view, 900, 640)
				if !tt.HasText("选择模型") {
					t.Errorf("无活跃模型时选择器应显示「选择模型」，texts=%v", tt.Texts())
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, fake := newTestApp("chat")
			if tc.setup != nil {
				tc.setup(app, fake)
			}
			app.applyStateSnapshots(tc.snap)
			tc.verify(t, app, fake)
		})
	}
}

// 启停任务后的乐观态不能被在途旧快照打回旧值。
func TestJobLocalUpdateBlocksStaleSnapshot(t *testing.T) {
	app, _ := newTestApp("cron")
	app.cron.jobs = []backend.CronJob{{ID: "j1", State: backend.CronStatePaused}}
	app.snapshotSeq.Store(2)
	app.appliedSeq = 1
	app.updateJobLocal("j1", func(u *backend.CronJob) { u.State = backend.CronStateActive })
	if app.cron.jobs[0].State != backend.CronStateActive {
		t.Fatal("乐观更新未生效")
	}
	// 发起于点击之前的在途旧快照（序号已在发起时分配 = jobsSeq）。
	app.applyStateSnapshots(stateSnapshots{seq: 2,
		jobs: []backend.CronJob{{ID: "j1", State: backend.CronStatePaused}}})
	if app.cron.jobs[0].State != backend.CronStateActive {
		t.Error("在途旧快照把刚启用的任务打回旧值")
	}
	// 点击后发起的补拉序号更大，应正常生效。
	app.applyStateSnapshots(stateSnapshots{seq: 3,
		jobs: []backend.CronJob{{ID: "j1", State: backend.CronStateActive}}})
	if app.cron.jobs[0].State != backend.CronStateActive {
		t.Error("新快照应正常应用")
	}
}

// 删除运行中任务后页头不能一直显示「运行中」。
func TestClearCronRunStateRemovesPending(t *testing.T) {
	app, _ := newTestApp("cron")
	app.cron.running["j1"] = true
	app.cron.pending["j1"] = true
	app.clearCronRunState("j1")
	app.applyStateSnapshots(stateSnapshots{seq: app.snapshotSeq.Add(1), cronRunning: map[string]bool{}})
	if app.cron.running["j1"] || app.cron.pending["j1"] {
		t.Error("删除后的运行态被快照合并复活")
	}
}
