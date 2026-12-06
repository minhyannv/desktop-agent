package frontend

// snapshots.go：状态快照轮询（唯一的后台拉取通道）。
//
// chatApp 依赖的跨回合状态（todos/cron 任务/工具/技能/记忆/会话/模型）
// 不走事件推送，统一由本文件按 2 秒轮询 + 即时补拉获取：
//   - statePoller：2 秒定时轮询；
//   - pollSnapshotsAsync：setNav 切页 / syncConfigNow 配置变更 /
//     cron 事件的即时补拉，共用同一条通道；
//   - fetchStateSnapshots（后台 goroutine）→ applyStateSnapshots（主线程）。
//
// 快照带序号：旧快照后到被丢弃；应用前逐项对比，未变化跳过重赋值
// 与开关图重建（指针稳定性）。渲染侧只读 chatApp 字段，本文件不渲染。

import (
	"reflect"
	"time"

	"desktop-agent/backend"
	"desktop-agent/backend/safego"
)

// pollSnapshotsAsync 分配新快照序号、后台拉取当前面板快照并回主线程应用：
// setNav 切页补拉、syncConfigNow 配置同步、statePoller 定时轮询与
// cron 事件的即时刷新共用这一条快照通道（此前三处复制粘贴同一模式）。
// 在途旧快照因序号更小在 applyStateSnapshots 被丢弃。
// 只在 UI 主线程调用；窗口未就绪（测试路径）时静默跳过。
func (a *chatApp) pollSnapshotsAsync() {
	win := a.win
	if win == nil {
		return
	}
	// 单飞：快照包含多个文件读取（运行历史等），慢盘/大量任务时
	// 2 秒 tick 会不断叠加 goroutine 与重复 IO。上一轮未完成就跳过，
	// 下一 tick 会再次尝试；序号机制继续处理已发起请求的乱序回包。
	if !a.snapshotFetching.CompareAndSwap(false, true) {
		return
	}
	safego.Go("ui.snapshot", func() {
		defer a.snapshotFetching.Store(false)
		seq := a.snapshotSeq.Add(1)
		sn := a.fetchStateSnapshots(a.currentNav())
		sn.seq = seq
		win.Update(func() { a.applyStateSnapshots(sn) })
	})
}

// statePoller 每 2 秒刷新一次状态快照（后台只读拉取，写回 UI 状态
// 统一经 win.Update 回到主线程）。
func (a *chatApp) statePoller() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for range t.C {
		a.pollSnapshotsAsync()
	}
}

// stateSnapshots 一次轮询拉取的全量状态快照。
type stateSnapshots struct {
	seq         uint64 // 发起序号：旧快照后到时不覆盖新快照
	todos       []backend.Todo
	jobs        []backend.CronJob
	cronRuns    map[string][]backend.CronRunRecord // nil = 本次未拉取，沿用缓存
	cronRunning map[string]bool
	tools       []backend.ToolInfo
	mcps        []backend.MCPServerStatus
	skills      []backend.SkillEntry
	memories    []backend.MemoryFile
	ctxUsage    backend.ContextUsage
	sessions    []backend.SessionMeta
	sessionID   string
	models      []backend.ModelEntry       // 可切换模型列表（来自 Config()）
	activeModel string                     // 当前选中模型名（来自 Config()）
	perm        backend.PermissionSettings // 工具审批配置
}

// fetchStateSnapshots 拉取后端状态（不触碰 UI 状态，可在任意 goroutine 调用）。
// 运行历史是唯一「每个任务读一次文件」的重操作，只在定时任务页或有任务
// 正在运行时拉取；切换面板由 setNav 立即补拉一次，用户无需等下一轮轮询。
func (a *chatApp) fetchStateSnapshots(nav string) stateSnapshots {
	jobs := a.backend.ListCronJobs()
	cronRunning := a.backend.CronRunning()
	cfg := a.backend.Config()
	sn := stateSnapshots{
		todos:       a.backend.ListTodos(),
		jobs:        jobs,
		cronRunning: cronRunning,
		tools:       a.backend.ListTools(),
		mcps:        a.backend.ListMCPServers(),
		skills:      a.backend.ListSkills(),
		memories:    a.backend.ListMemories(),
		ctxUsage:    a.backend.ContextUsage(),
		sessions:    a.backend.ListSessions(),
		sessionID:   a.backend.SessionID(),
		models:      cfg.Models,
		activeModel: cfg.ActiveModel,
		perm:        a.backend.Permissions(),
	}
	if nav == "cron" || len(cronRunning) > 0 {
		cronRuns := make(map[string][]backend.CronRunRecord, len(jobs))
		for _, j := range jobs {
			cronRuns[j.ID] = a.backend.CronRuns(j.ID)
		}
		sn.cronRuns = cronRuns
	}
	return sn
}

// applyStateSnapshots 把快照写入 UI 状态（含开关图重建），
// 只能在 UI 主线程调用；开关提交是即时的，此处覆盖不会丢用户操作。
// 快照带序号：单飞通常保证回包有序，此处仍按序号丢弃旧快照——
// 直接调用本函数的路径（测试、未来并行拉取）不得回退状态。
// 与当前状态逐项对比（reflect.DeepEqual）：未变化的部分跳过重赋值与
// 开关图重建——开关图每 2 秒重建会制造全新 *bool 指针，破坏 Switch
// 跨帧绑定的指针稳定性，也让帧间变化检测多出伪差异。
func (a *chatApp) applyStateSnapshots(sn stateSnapshots) {
	if sn.seq < a.appliedSeq {
		return
	}
	a.appliedSeq = sn.seq
	if !reflect.DeepEqual(a.snapshots.todos, sn.todos) {
		a.snapshots.todos = sn.todos
	}
	if !reflect.DeepEqual(a.cron.jobs, sn.jobs) {
		a.cron.jobs = sn.jobs
	}
	if sn.cronRuns != nil { // nil 表示本轮未拉取，沿用缓存
		a.cron.runs = sn.cronRuns
	}
	if sn.cronRunning != nil && sn.seq > a.cron.runningSeq {
		// 只采信晚于最近一次运行态事件的快照；在途旧快照不得把
		// 刚结束的任务写回「运行中」。已发 fire 未发 end 的乐观态始终保留。
		merged := make(map[string]bool, len(sn.cronRunning)+len(a.cron.pending))
		for id := range sn.cronRunning {
			merged[id] = true
		}
		for id := range a.cron.pending {
			merged[id] = true
		}
		a.cron.running = merged
	}
	if !reflect.DeepEqual(a.snapshots.tools, sn.tools) {
		a.snapshots.tools = sn.tools
		a.rebuildToolToggles(sn.tools)
	}
	if !reflect.DeepEqual(a.snapshots.mcps, sn.mcps) {
		a.snapshots.mcps = sn.mcps
		a.rebuildMCPToggles(sn.mcps)
	}
	if !reflect.DeepEqual(a.snapshots.skills, sn.skills) {
		a.snapshots.skills = sn.skills
		a.rebuildSkillToggles(sn.skills)
	}
	if !reflect.DeepEqual(a.snapshots.memories, sn.memories) {
		a.snapshots.memories = sn.memories
	}
	a.ctxUsage = sn.ctxUsage
	if !reflect.DeepEqual(a.model.models, sn.models) {
		a.model.models = sn.models
	}
	if sn.activeModel != "" {
		a.model.activeModel = sn.activeModel
	}
	if !reflect.DeepEqual(a.settings.perm, sn.perm) {
		a.settings.perm = sn.perm
		a.settings.permSel.replace(permSelectValues(sn.perm))
	}
	a.applySessions(sn.sessions)
	a.syncSessionID(sn.sessionID)
}

// rebuildToolToggles 重建内置工具开关图（tools 快照变化时）。
func (a *chatApp) rebuildToolToggles(list []backend.ToolInfo) {
	on := make(map[string]*bool, len(list))
	for _, t := range list {
		v := t.Enabled
		on[t.Name] = &v
	}
	a.toggles.toolOn.replace(on)
}

// rebuildMCPToggles 重建 MCP 服务器级与逐工具开关图（mcps 快照变化时）。
func (a *chatApp) rebuildMCPToggles(servers []backend.MCPServerStatus) {
	on, toolOn := buildMCPToggles(servers)
	a.toggles.mcpOn.replace(on)
	a.toggles.mcpToolOn.replace(toolOn)
}

// rebuildSkillToggles 重建技能开关图（skills 快照变化时）。
func (a *chatApp) rebuildSkillToggles(list []backend.SkillEntry) {
	on := make(map[string]*bool, len(list))
	for _, s := range list {
		v := s.Enabled
		on[s.Name] = &v
	}
	a.toggles.skillOn.replace(on)
}
