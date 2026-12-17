package frontend

import (
	"reflect"
	"time"

	"desktop-agent/backend"
	"desktop-agent/backend/safego"
)

// pollSnapshotsAsync 分配新快照序号、后台拉取当前面板快照并回主线程应用：
// setNav 切页补拉、syncConfigNow 配置同步、statePoller 定时轮询与
// cron 事件即时刷新共用这一条快照通道。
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
	seq              uint64 // 发起序号：旧快照后到时不覆盖新快照
	workDir          string // 当前工作区目录（来自 Config().WorkDir）
	recentWorkspaces []string
	todos            []backend.Todo
	jobs             []backend.CronJob
	cronRuns         map[string][]backend.CronRunRecord // nil = 本次未拉取，沿用缓存
	cronRunning      map[string]bool
	tools            []backend.ToolInfo
	mcps             []backend.MCPServerStatus
	skills           []backend.SkillEntry
	memories         []backend.MemoryEntry
	ctxUsage         backend.ContextUsage
	sessions         []backend.SessionMeta
	sessionID        string
	models           []backend.ModelEntry       // 可切换模型列表（来自 Config()）
	activeModel      string                     // 当前选中模型名（来自 Config()）
	perm             backend.PermissionSettings // 工具审批配置
}

// fetchStateSnapshots 拉取后端状态（不触碰 UI 状态，可在任意 goroutine 调用）。
// 运行历史是唯一「每个任务读一次文件」的重操作，只在定时任务页或有任务
// 正在运行时拉取；切换面板由 setNav 立即补拉一次，用户无需等下一轮轮询。
func (a *chatApp) fetchStateSnapshots(nav string) stateSnapshots {
	jobs := a.backend.ListCronJobs()
	cronRunning := a.backend.CronRunning()
	cfg := a.backend.Config()
	sn := stateSnapshots{
		workDir:          cfg.WorkDir,
		recentWorkspaces: a.backend.RecentWorkspaces(),
		todos:            a.backend.ListTodos(),
		jobs:             jobs,
		cronRunning:      cronRunning,
		tools:            a.backend.ListTools(),
		mcps:             a.backend.ListMCPServers(),
		skills:           a.backend.ListSkills(),
		memories:         a.backend.ListMemories(),
		ctxUsage:         a.backend.ContextUsage(),
		sessions:         a.backend.ListSessions(),
		sessionID:        a.backend.SessionID(),
		models:           cfg.Models,
		activeModel:      cfg.ActiveModel,
		perm:             a.backend.Permissions(),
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

// applyStateSnapshots 把快照写入 UI 状态（含开关图重建），只能在 UI 主线程调用。
// 按序号丢弃旧快照；开关提交是即时的，此处覆盖不会丢用户操作。
// 开关图相关项（tools/mcps/skills/perm）未变化时跳过重建，保持 *bool 指针跨帧稳定。
// 纯数据项直接赋值，避免不必要的每 2 秒比对成本。
func (a *chatApp) applyStateSnapshots(sn stateSnapshots) {
	if sn.seq < a.appliedSeq {
		return
	}
	a.appliedSeq = sn.seq
	// 工作区目录在切换成功后已就地更新并推进 seq：发起于切换前的在途旧快照不得回滚。
	if sn.seq > a.workspace.seq {
		if sn.workDir != "" {
			a.workspace.current = sn.workDir
		}
		if sn.recentWorkspaces != nil {
			a.workspace.recent = append([]string(nil), sn.recentWorkspaces...)
		}
	}
	a.snapshots.todos = sn.todos
	// 启停/编辑后的乐观态不能被发起于点击之前的在途旧快照打回旧值。
	if sn.seq > a.cron.jobsSeq {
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
	a.snapshots.memories = sn.memories
	a.ctxUsage = sn.ctxUsage
	a.model.models = sn.models
	if sn.activeModel != "" {
		a.model.activeModel = sn.activeModel
	}
	if !reflect.DeepEqual(a.settings.perm, sn.perm) {
		a.settings.perm = sn.perm
		a.settings.permSel.replace(permSelectValues(sn.perm))
	}
	a.session.sessions = sn.sessions
	a.syncSessionID(sn.sessionID)
}

// enabledToggleMap 把带名称/启用状态字段的快照条目构建为开关图。
func enabledToggleMap[T any](items []T, name func(T) string, enabled func(T) bool) map[string]*bool {
	on := make(map[string]*bool, len(items))
	for _, it := range items {
		v := enabled(it)
		on[name(it)] = &v
	}
	return on
}

// rebuildToolToggles 重建内置工具开关图（tools 快照变化时）。
func (a *chatApp) rebuildToolToggles(list []backend.ToolInfo) {
	a.toggles.toolOn.replace(enabledToggleMap(list,
		func(t backend.ToolInfo) string { return t.Name },
		func(t backend.ToolInfo) bool { return t.Enabled }))
}

// rebuildMCPToggles 重建 MCP 服务器级与逐工具开关图（mcps 快照变化时）。
func (a *chatApp) rebuildMCPToggles(servers []backend.MCPServerStatus) {
	on, toolOn := buildMCPToggles(servers)
	a.toggles.mcpOn.replace(on)
	a.toggles.mcpToolOn.replace(toolOn)
}

// rebuildSkillToggles 重建技能开关图（skills 快照变化时）。
func (a *chatApp) rebuildSkillToggles(list []backend.SkillEntry) {
	a.toggles.skillOn.replace(enabledToggleMap(list,
		func(s backend.SkillEntry) string { return s.Name },
		func(s backend.SkillEntry) bool { return s.Enabled }))
}
