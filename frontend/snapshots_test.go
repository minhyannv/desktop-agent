package frontend

import (
	"testing"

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
	// MCP 纯内存状态每轮拉取供全局侧栏失败徽标使用；记忆列表较重只在记忆页拉取。
	if fake.mcpListCalls != 1 || fake.memoryCalls != 0 {
		t.Errorf("对话页应拉取 MCP 状态、不拉记忆，mcp=%d memory=%d", fake.mcpListCalls, fake.memoryCalls)
	}
	if fake.configCalls != 0 {
		t.Errorf("任何页面的轮询都不应调用 Config()，calls=%d", fake.configCalls)
	}

	_ = app.fetchStateSnapshots("tools")
	if fake.mcpListCalls != 2 || fake.todoCalls != 1 || fake.sessionCalls != 1 || fake.memoryCalls != 0 {
		t.Errorf("工具页不额外多拉记忆/会话：mcp=%d todo=%d session=%d memory=%d",
			fake.mcpListCalls, fake.todoCalls, fake.sessionCalls, fake.memoryCalls)
	}

	_ = app.fetchStateSnapshots("memory")
	if fake.memoryCalls != 1 || fake.mcpListCalls != 3 || fake.todoCalls != 1 {
		t.Errorf("记忆页只补记忆摘要：memory=%d mcp=%d todo=%d",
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

// 事件先于在途快照到达时，版本低于事件版本的快照不得回滚运行态；版本足够的快照按服务端对齐。
func TestCronSnapshotDoesNotUndoRunningEvents(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronFire, Tool: "j1", Text: "开始", Version: 10})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronEnd, Tool: "j1",
		Status: backend.CronStatusCompleted, Text: "完成", Version: 12})

	// 在途旧快照（服务端版本 11 < 结束事件版本 12）携带 stale 的 running=true：不得覆盖本地已清除状态。
	app.applyStateSnapshots(stateSnapshots{
		version:     11,
		cronRunning: map[string]bool{"j1": true},
	})
	if app.cron.running["j1"] {
		t.Error("版本早于结束事件的快照不应把已结束任务写回运行中")
	}

	// 另一任务在版本 13 触发：版本 12 的快照不能清掉它；版本 14 且后端仍报运行的快照正常对齐。
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronFire, Tool: "j2", Text: "开始2", Version: 13})
	app.applyStateSnapshots(stateSnapshots{
		version:     12,
		cronRunning: map[string]bool{},
	})
	if !app.cron.running["j2"] {
		t.Error("版本早于触发事件的快照不应清掉进行中的任务")
	}
	app.applyStateSnapshots(stateSnapshots{
		version:     14,
		cronRunning: map[string]bool{"j2": true},
	})
	if !app.cron.running["j2"] {
		t.Error("版本足够新的快照应保留后端仍在运行的任务")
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

// 快照合并分支：未携带的项（nil）沿用缓存。
func TestApplyStateSnapshotsMergeBranches(t *testing.T) {
	app, _ := newTestApp("cron")
	app.cron.runs = map[string][]backend.CronRunRecord{"j1": {{Status: "completed"}}}
	app.cron.running = map[string]bool{"j1": true}
	app.applyStateSnapshots(stateSnapshots{version: 1}) // cronRuns/cronRunning 全零值
	if len(app.cron.runs["j1"]) != 1 {
		t.Error("nil cronRuns 应沿用运行历史缓存")
	}
	if !app.cron.running["j1"] {
		t.Error("nil cronRunning 应沿用运行态缓存")
	}
}

// 快照内容未变化时开关指针稳定：Switch 跨帧绑定同一 *bool，
// 每 2 秒重建指针会让开关状态与已提交值错位。
func TestTogglePointerStable(t *testing.T) {
	app, fake := newTestApp("tools")
	fake.tools = []backend.ToolInfo{{Name: "read_file", Enabled: true}}
	app.applyStateSnapshots(stateSnapshots{version: 1, tools: fake.tools})
	p1 := app.toggles.toolOn.on["read_file"]
	app.applyStateSnapshots(stateSnapshots{version: 2, tools: fake.tools}) // 相同内容的新快照
	if p2 := app.toggles.toolOn.on["read_file"]; p2 != p1 {
		t.Error("未变化的快照不应重建开关指针")
	}
}

// 旧快照后到时不得覆盖新快照（切页补拉与定时轮询两个 goroutine 并发）。
func TestStaleSnapshotIgnored(t *testing.T) {
	app, _ := newTestApp("chat")
	app.applyStateSnapshots(stateSnapshots{version: 5, todos: []backend.Todo{{Content: "new"}}})
	app.applyStateSnapshots(stateSnapshots{version: 4, todos: []backend.Todo{{Content: "old"}}})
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
			snap: stateSnapshots{version: 1, skills: []backend.SkillEntry{{Name: "s1", Enabled: true}}},
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				p1 := app.toggles.skillOn.on["s1"]
				if p1 == nil || !*p1 {
					t.Fatalf("首次应用应建立技能开关，skillOn = %+v", app.toggles.skillOn)
				}
				// 相同内容的新快照：开关指针必须稳定（Switch 跨帧绑定同一 *bool）。
				app.applyStateSnapshots(stateSnapshots{version: 2, skills: []backend.SkillEntry{{Name: "s1", Enabled: true}}})
				if p2 := app.toggles.skillOn.on["s1"]; p2 != p1 {
					t.Error("未变化的技能快照不应重建开关指针")
				}
			},
		},
		{
			name: "MCP 快照未变化：跳过开关图重建",
			snap: stateSnapshots{version: 1, mcps: []backend.MCPServerStatus{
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
				app.applyStateSnapshots(stateSnapshots{version: 2, mcps: []backend.MCPServerStatus{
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
			snap: stateSnapshots{version: 1, tools: []backend.ToolInfo{{Name: "t1", Enabled: true}}},
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				p1 := app.toggles.toolOn.on["t1"]
				if p1 == nil || !*p1 {
					t.Fatalf("首次应用应建立工具开关，toolOn = %+v", app.toggles.toolOn)
				}
				// 变化快照：禁用 t1、新增 t2 —— 开关图内容必须跟上。
				app.applyStateSnapshots(stateSnapshots{version: 2, tools: []backend.ToolInfo{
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
			snap: stateSnapshots{version: 1}, // cronRunning 为 nil：本轮快照未带运行态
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
			snap: stateSnapshots{version: 1, cronRunning: map[string]bool{"j2": true}},
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				if app.cron.running["j1"] {
					t.Error("后端运行态应整体覆盖：已结束的 j1 应清除")
				}
				if !app.cron.running["j2"] {
					t.Error("后端运行中的 j2 应保留")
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

// 启停任务后的乐观态不能被版本低于提交后服务端版本的快照打回旧值。
func TestJobLocalUpdateBlocksStaleSnapshot(t *testing.T) {
	app, fake := newTestApp("cron")
	fake.stateVersion = 10
	app.applyStateSnapshots(stateSnapshots{version: 10,
		jobs: []backend.CronJob{{ID: "j1", State: backend.CronStatePaused}}})
	// 模拟后端启停调用把服务端版本推进到 11 后返回，前端乐观更新本地任务行。
	fake.stateVersion = 11
	app.updateJobLocal("j1", func(u *backend.CronJob) { u.State = backend.CronStateActive })
	if app.cron.jobs[0].State != backend.CronStateActive {
		t.Fatal("乐观更新未生效")
	}
	// 版本 10（早于提交后版本 11）的在途快照不得覆盖乐观启用状态。
	app.applyStateSnapshots(stateSnapshots{version: 10,
		jobs: []backend.CronJob{{ID: "j1", State: backend.CronStatePaused}}})
	if app.cron.jobs[0].State != backend.CronStateActive {
		t.Error("版本低于水印的在途快照把刚启用的任务打回旧值")
	}
	// 版本 >= 11 的快照正常采信并清除水印。
	app.applyStateSnapshots(stateSnapshots{version: 11,
		jobs: []backend.CronJob{{ID: "j1", State: backend.CronStateActive}}})
	if app.cron.jobs[0].State != backend.CronStateActive || app.domains.jobs.minVersion != 0 {
		t.Errorf("足够新版本快照应正常应用并清除水印: state=%v minVersion=%d", app.cron.jobs[0].State, app.domains.jobs.minVersion)
	}
}

// 删除运行中任务后旧版本快照不能把运行态复活。
func TestClearCronRunStateRemovesPending(t *testing.T) {
	app, fake := newTestApp("cron")
	fake.stateVersion = 5
	app.cron.running["j1"] = true
	app.clearCronRunState("j1")
	app.applyStateSnapshots(stateSnapshots{version: 4, cronRunning: map[string]bool{"j1": true}})
	if app.cron.running["j1"] {
		t.Error("删除后版本不足的 stale 快照不应复活运行态")
	}
	app.applyStateSnapshots(stateSnapshots{version: 5, cronRunning: map[string]bool{}})
	if app.cron.running["j1"] {
		t.Error("采信空运行态快照后应保持已删除状态")
	}
}

type scriptedVersionBackend struct {
	Backend
	versions []uint64
	idx      int
}

func (s *scriptedVersionBackend) StateVersion() uint64 {
	v := s.versions[min(s.idx, len(s.versions)-1)]
	s.idx++
	return v
}

// seqlock 采集：抓取前后服务端版本不一致时跳过本轮快照，采到一致版本后才应用。
func TestFetchStateSnapshotsSeqlockSkipsTornRead(t *testing.T) {
	app, _ := newTestApp("chat")
	// 前两次尝试（各读 2 次版本 = 4 个值）都变化，最后一次 v1==v2==20 采到一致快照。
	sv := &scriptedVersionBackend{Backend: app.backend, versions: []uint64{1, 2, 3, 4, 20, 20}}
	app.backend = sv
	sn := app.fetchStateSnapshots("chat")
	if sn.inconsistent || sn.version != 20 {
		t.Fatalf("重试后应采到版本 20 的一致快照: %+v", sn)
	}

	// 连续每次都变化：返回 inconsistent，apply 不写入任何本地缓存。
	sv2 := &scriptedVersionBackend{Backend: app.backend, versions: []uint64{30, 31, 32, 33, 34, 35}}
	app.backend = sv2
	app.appliedVersion = 0
	torn := app.fetchStateSnapshots("chat")
	if !torn.inconsistent {
		t.Fatal("连续版本不一致应返回 inconsistent 快照")
	}
	app.applyStateSnapshots(torn)
}

// 文件变更属于当前会话：切换会话立即清空旧缓存，旧会话在途快照不得回写，
// 新会话快照到达后再回填当前会话记录。
func TestChangesClearedAndGuardedAcrossSessionSwitch(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessionID = "s1"
	app.session.sessionID = "s1"
	fake.fileChanges = []backend.FileChange{{ID: "c1", SessionID: "s1", Path: "a.txt"}}
	app.applyStateSnapshots(app.fetchStateSnapshots("chat"))
	if len(app.snapshots.changes) != 1 {
		t.Fatalf("初始会话变更未应用: %+v", app.snapshots.changes)
	}

	fake.sessionID = "s2"
	fake.stateVersion = 2
	fake.fileChanges = []backend.FileChange{{ID: "c2", SessionID: "s2", Path: "b.txt"}}
	app.refreshSessions()
	if app.session.sessionID != "s2" {
		t.Fatalf("会话未同步到 s2: %q", app.session.sessionID)
	}
	if len(app.snapshots.changes) != 0 {
		t.Fatalf("切换会话后应立即清空旧会话变更: %+v", app.snapshots.changes)
	}

	// 在途旧会话快照（版本更低）即使晚到也不能把旧变更写回。
	app.applyStateSnapshots(stateSnapshots{
		version:   1,
		sessionID: "s1",
		changes:   []backend.FileChange{{ID: "c1", SessionID: "s1", Path: "a.txt"}},
	})
	if len(app.snapshots.changes) != 0 {
		t.Fatalf("旧会话快照不应覆盖当前会话变更: %+v", app.snapshots.changes)
	}

	app.applyStateSnapshots(app.fetchStateSnapshots("chat"))
	if len(app.snapshots.changes) != 1 || app.snapshots.changes[0].ID != "c2" {
		t.Fatalf("新会话快照应回填当前变更: %+v", app.snapshots.changes)
	}
}

// write_file / edit_file 完成事件立即刷新当前会话变更，无需等待 2 秒轮询。
func TestToolEndRefreshesFileChanges(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessionID = "s1"
	app.session.sessionID = "s1"
	fake.fileChanges = []backend.FileChange{{ID: "c1", SessionID: "s1", Path: "a.txt"}}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "write_file"})
	if len(app.snapshots.changes) != 1 {
		t.Fatalf("write_file 完成应即时刷新变更: %+v", app.snapshots.changes)
	}
	fake.fileChanges = append(fake.fileChanges, backend.FileChange{ID: "c2", SessionID: "s1", Path: "b.txt"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "edit_file"})
	if len(app.snapshots.changes) != 2 {
		t.Fatalf("edit_file 完成应即时刷新变更: %+v", app.snapshots.changes)
	}
	calls := fake.fileChangeCalls
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "read_file"})
	if fake.fileChangeCalls != calls {
		t.Fatal("其他工具完成不应触发变更刷新")
	}
}
