package frontend

import (
	"reflect"
	"strings"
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
	// 2 秒 tick 会不断叠加 goroutine 与重复 IO。上一轮未完成时记下补拉请求，
	// 完成后在 UI 主线程立即再拉一轮，避免切页/保存刷新被丢掉。
	if !a.snapshotFetching.CompareAndSwap(false, true) {
		a.snapshotRerun.Store(true)
		return
	}
	pluginsEpoch := a.epochs.plugins
	subagentsEpoch := a.epochs.subagents
	sessionEpoch := a.epochs.session
	nav := a.currentNav()
	safego.Go("ui.snapshot", func() {
		completed := false
		defer func() {
			if !completed {
				a.snapshotFetching.Store(false)
			}
		}()
		seq := a.snapClock.next()
		sn := a.fetchStateSnapshots(nav)
		sn.seq = seq
		sn.pluginsEpoch = pluginsEpoch
		sn.subagentsEpoch = subagentsEpoch
		sn.sessionEpoch = sessionEpoch
		completed = true
		win.Update(func() {
			a.applyStateSnapshots(sn)
			a.finishSnapshotFetch()
		})
	})
}

// finishSnapshotFetch 结束后台拉取并处理积压的补拉请求（UI 主线程调用）。
func (a *chatApp) finishSnapshotFetch() {
	a.snapshotFetching.Store(false)
	if a.snapshotRerun.Swap(false) {
		a.pollSnapshotsAsync()
	}
}

// minimizedPollEvery 是窗口最小化时的降频间隔（tick 数，2 秒 tick 下约 16 秒）。
const minimizedPollEvery = 8

// pollAllowed 根据窗口可见/最小化状态决定本轮是否拉快照：
// 隐藏（托盘/后台）暂停轮询，恢复可见后的下一 tick 立即补拉；
// 最小化仍可见但降频到每 minimizedPollEvery 个 tick 一次。
func pollAllowed(visible, minimized bool, skip *int) bool {
	if !visible {
		*skip = 0
		return false
	}
	if !minimized {
		*skip = 0
		return true
	}
	*skip++
	if *skip < minimizedPollEvery {
		return false
	}
	*skip = 0
	return true
}

// statePoller 每 2 秒刷新一次状态快照（后台只读拉取，写回 UI 状态
// 统一经 win.Update 回到主线程）。窗口隐藏时暂停、最小化时降频，
// 避免后台持续读取快照与文件。
func (a *chatApp) statePoller() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	skip := 0
	for range t.C {
		win := a.win
		if win == nil || !pollAllowed(win.IsVisible(), win.IsMinimized(), &skip) {
			continue
		}
		// 轮询在后台 goroutine 触发；把快照发起切回 UI 主线程，
		// 避免后台读取主线程维护的配置/会话代际。
		win.Update(func() { a.pollSnapshotsAsync() })
	}
}

// stateSnapshots 一次轮询拉取的状态快照（按当前页面裁剪）。
// 切片/映射字段为 nil 表示本轮未拉取，applyStateSnapshots 沿用缓存；
// 空结果必须归一化为非 nil 空切片，才能清掉已删除的条目。
type stateSnapshots struct {
	seq              uint64 // 发起序号：旧快照后到时不覆盖新快照
	pluginsEpoch     uint64 // 发起时插件/市场本地变更代际
	subagentsEpoch   uint64 // 发起时子代理本地变更代际
	sessionEpoch     uint64 // 发起时会话本地变更代际
	todos            []backend.Todo
	jobs             []backend.CronJob
	cronRuns         map[string][]backend.CronRunRecord // nil = 本次未拉取，沿用缓存
	cronRunning      map[string]bool
	tools            []backend.ToolInfo
	mcps             []backend.MCPServerStatus
	skills           []backend.SkillEntry
	plugins          []backend.PluginInfo
	marketplaces     []backend.MarketplaceInfo
	slashCommands    []backend.SlashCommandInfo
	subagents        []backend.SubagentDef
	memories         []backend.MemorySummary
	memoryEnabled    bool
	memoryEnabledSet bool
	ctxUsage         backend.ContextUsage
	ctxUsageSet      bool
	sessions         []backend.SessionMeta
	sessionID        string
	perm             backend.PermissionSettings // 工具审批配置
	usage            backend.UsageSnapshot
	usageSet         bool
	changes          []backend.FileChange
	userCommands     []backend.UserCommandInfo
	modelHealth      []backend.ModelHealthInfo
}

// nonNilSlice 把后端可能返回的 nil 空列表归一为非 nil 空切片：
// 快照里 nil 表示「本轮未拉取」，空切片表示「已拉取且为空」。
func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// fetchStateSnapshots 拉取后端状态（不触碰 UI 状态，可在任意 goroutine 调用）。
// 按当前页面只拉必要数据：
//   - 侧栏计数依赖的 jobs/tools/skills 与便宜的内存态（cronRunning/审批配置）每轮都取；
//   - 对话页补 todos/上下文占用/会话列表；工具页补 MCP；记忆页补记忆摘要；
//   - 运行历史是「每个任务读一次文件」的重操作，只在定时任务页或有任务正在运行时拉取；
//   - Config() 不进入周期轮询：模型/工作区变更由 UI 保存/切换路径即时同步。
func (a *chatApp) fetchStateSnapshots(nav string) stateSnapshots {
	jobs := a.backend.ListCronJobs()
	cronRunning := a.backend.CronRunning()
	sn := stateSnapshots{
		jobs:             nonNilSlice(jobs),
		cronRunning:      cronRunning,
		tools:            nonNilSlice(a.backend.ListTools()),
		skills:           nonNilSlice(a.backend.ListSkills()),
		perm:             a.backend.Permissions(),
		usage:            a.backend.UsageStats(),
		usageSet:         true,
		modelHealth:      nonNilSlice(a.backend.ModelHealth()),
		memoryEnabled:    a.backend.MemoryEnabled(),
		memoryEnabledSet: true,
		// 侧栏徽标始终展示全局数字：变更与自定义命令是内存快照，每轮都取。
		changes:      nonNilSlice(a.backend.ListFileChanges()),
		userCommands: nonNilSlice(a.backend.ListUserCommands()),
	}
	switch nav {
	case "chat":
		sn.todos = nonNilSlice(a.backend.ListTodos())
		sn.ctxUsage = a.backend.ContextUsage()
		sn.ctxUsageSet = true
		sn.sessions = nonNilSlice(a.backend.ListSessions())
		sn.sessionID = a.backend.SessionID()
		sn.slashCommands = nonNilSlice(a.backend.ListSlashCommands())
	case "tools":
		sn.mcps = nonNilSlice(a.backend.ListMCPServers())
	case "plugins":
		sn.plugins = nonNilSlice(a.backend.ListPlugins())
		sn.marketplaces = nonNilSlice(a.backend.ListMarketplaces())
		sn.slashCommands = nonNilSlice(a.backend.ListSlashCommands())
	case "subagents":
		sn.subagents = nonNilSlice(a.backend.ListSubagents())
		sn.mcps = nonNilSlice(a.backend.ListMCPServers())
	case "memory":
		sn.memories = nonNilSlice(a.backend.ListMemories())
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
// 各领域按代际与序号屏障分别采信，nil 列表/可选字段表示本轮未拉取，沿用缓存。
func (a *chatApp) applyStateSnapshots(sn stateSnapshots) {
	if !a.snapClock.accept(sn.seq) {
		return
	}
	a.applyCoreSnapshots(sn)
	a.applyCronSnapshot(sn)
	a.applySessionSnapshot(sn)
	a.applyToolSnapshots(sn)
	a.applyPluginSnapshots(sn)
	a.applySubagentSnapshot(sn)
	a.applyMemorySnapshot(sn)
	a.applySettingsSnapshot(sn)
}

// applyCoreSnapshots 应用与本地乐观态无关的轻量快照字段。
func (a *chatApp) applyCoreSnapshots(sn stateSnapshots) {
	if sn.changes != nil {
		a.snapshots.changes = sn.changes
	}
	if sn.userCommands != nil {
		a.snapshots.userCommands = sn.userCommands
	}
	if sn.usageSet {
		a.snapshots.usage = sn.usage
		a.snapshots.usageSet = true
	}
	if sn.modelHealth != nil {
		a.snapshots.modelHealth = sn.modelHealth
	}
	if sn.memoryEnabledSet {
		a.snapshots.memoryEnabled = sn.memoryEnabled
	}
}

// applyCronSnapshot 应用定时任务定义、运行历史与运行态；乐观更新后的旧快照不得回滚。
func (a *chatApp) applyCronSnapshot(sn stateSnapshots) {
	// 启停/编辑后的乐观态不能被发起于点击之前的在途旧快照打回旧值。
	if sn.jobs != nil && a.cron.jobsBarrier.accepts(sn.seq) {
		a.cron.jobs = sn.jobs
	}
	if sn.cronRuns != nil { // nil 表示本轮未拉取，沿用缓存
		a.cron.runs = sn.cronRuns
	}
	if sn.cronRunning != nil && a.cron.runningBarrier.accepts(sn.seq) {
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
}

// applySessionSnapshot 应用待办、上下文占用与会话快照；本地会话变更后的旧快照不得覆盖。
func (a *chatApp) applySessionSnapshot(sn stateSnapshots) {
	if !epochFresh(sn.sessionEpoch, a.epochs.session) {
		return
	}
	if sn.todos != nil {
		a.snapshots.todos = sn.todos
	}
	if sn.ctxUsageSet {
		a.ctxUsage = sn.ctxUsage
	}
	if sn.sessions != nil {
		a.session.sessions = sn.sessions
	}
	a.syncSessionID(sn.sessionID)
}

// applyToolSnapshots 应用内置工具、MCP 与技能快照；内容未变化时跳过重建以保持开关指针稳定。
func (a *chatApp) applyToolSnapshots(sn stateSnapshots) {
	if sn.tools != nil && !reflect.DeepEqual(a.snapshots.tools, sn.tools) {
		a.snapshots.tools = sn.tools
		a.rebuildToolToggles(sn.tools)
	}
	if sn.mcps != nil && !reflect.DeepEqual(a.snapshots.mcps, sn.mcps) {
		a.snapshots.mcps = sn.mcps
		a.rebuildMCPToggles(sn.mcps, sn.seq)
	}
	if sn.skills != nil && !reflect.DeepEqual(a.snapshots.skills, sn.skills) {
		a.snapshots.skills = sn.skills
		a.rebuildSkillToggles(sn.skills)
	}
}

// applyPluginSnapshots 应用插件、市场与斜杠命令快照；本地插件操作后的旧代际快照不得覆盖。
func (a *chatApp) applyPluginSnapshots(sn stateSnapshots) {
	if !epochFresh(sn.pluginsEpoch, a.epochs.plugins) {
		return
	}
	if sn.plugins != nil {
		if !reflect.DeepEqual(a.snapshots.plugins, sn.plugins) {
			a.snapshots.plugins = sn.plugins
			a.rebuildPluginToggles(sn.plugins)
		} else if !a.pluginBusy && !a.pluginTogglesMatch(sn.plugins) {
			// 快照内容未变但开关图因失败回滚/外部状态出现偏差时就地校正，保持指针稳定。
			a.reconcilePluginToggles(sn.plugins)
		}
	}
	if sn.marketplaces != nil {
		a.snapshots.marketplaces = sn.marketplaces
	}
	if sn.slashCommands != nil {
		a.snapshots.slashCommands = sn.slashCommands
	}
}

// applySubagentSnapshot 应用自定义子代理快照；本地保存/删除后的旧代际快照不得覆盖。
func (a *chatApp) applySubagentSnapshot(sn stateSnapshots) {
	if sn.subagents != nil && epochFresh(sn.subagentsEpoch, a.epochs.subagents) {
		a.snapshots.subagents = sn.subagents
	}
}

// applyMemorySnapshot 应用记忆摘要快照。
func (a *chatApp) applyMemorySnapshot(sn stateSnapshots) {
	if sn.memories != nil {
		a.snapshots.memories = sn.memories
	}
}

// applySettingsSnapshot 应用工具审批配置快照，变化时重建下拉绑定。
func (a *chatApp) applySettingsSnapshot(sn stateSnapshots) {
	if !reflect.DeepEqual(a.settings.perm, sn.perm) {
		a.settings.perm = sn.perm
		a.settings.permSel.replace(permSelectValues(sn.perm))
	}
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

// rebuildMCPToggles 按最新 MCP 快照校正服务器级与逐工具开关图。
// 复用已有 *bool 指针保持 Switch 绑定稳定；开关请求进行中或快照序号早于
// 最近一次开关完成时，保留本地乐观值，避免在途旧快照把用户操作闪回旧值。
func (a *chatApp) rebuildMCPToggles(servers []backend.MCPServerStatus, seq uint64) {
	on, toolOn := buildMCPToggles(servers)
	serverOf := func(key string) string {
		if i := strings.IndexByte(key, '|'); i >= 0 {
			return key[:i]
		}
		return key
	}
	reconcile := func(set *toggleSet, expected map[string]*bool) {
		if set.on == nil {
			set.on = make(map[string]*bool, len(expected))
		}
		if set.sent == nil {
			set.sent = make(map[string]bool, len(expected))
		}
		for key, want := range expected {
			server := serverOf(key)
			keepLocal := a.toolPanel.mcpSnapshotBlocked(server, seq)
			if p, ok := set.on[key]; ok && p != nil {
				if !keepLocal {
					*p = *want
					set.sent[key] = *want
				}
				continue
			}
			v := *want
			set.on[key] = &v
			set.sent[key] = v
		}
		for key := range set.on {
			if _, ok := expected[key]; !ok {
				delete(set.on, key)
				delete(set.sent, key)
			}
		}
	}
	reconcile(&a.toggles.mcpOn, on)
	reconcile(&a.toggles.mcpToolOn, toolOn)
}

// rebuildSkillToggles 重建技能开关图（skills 快照变化时）。
func (a *chatApp) rebuildSkillToggles(list []backend.SkillEntry) {
	a.toggles.skillOn.replace(enabledToggleMap(list,
		func(s backend.SkillEntry) string { return s.Name },
		func(s backend.SkillEntry) bool { return s.Enabled }))
}

// rebuildPluginToggles 重建插件启用开关图（plugins 快照变化时）。
func (a *chatApp) rebuildPluginToggles(list []backend.PluginInfo) {
	a.toggles.pluginOn.replace(enabledToggleMap(list,
		func(p backend.PluginInfo) string { return p.Name },
		func(p backend.PluginInfo) bool { return p.Enabled }))
}

// pluginTogglesMatch 判断插件开关图（指针与已提交值）是否与快照一致。
func (a *chatApp) pluginTogglesMatch(list []backend.PluginInfo) bool {
	set := a.toggles.pluginOn
	if len(set.on) != len(list) {
		return false
	}
	for _, p := range list {
		ptr, ok := set.on[p.Name]
		if !ok || ptr == nil || *ptr != p.Enabled {
			return false
		}
		if sent, ok := set.sent[p.Name]; !ok || sent != p.Enabled {
			return false
		}
	}
	return true
}

// reconcilePluginToggles 在 plugins 快照未变化时按快照校正已有开关指针与已提交值。
// 已有键复用原 *bool 指针，避免破坏 Switch 绑定；新增/移除的键同步增删。
func (a *chatApp) reconcilePluginToggles(list []backend.PluginInfo) {
	expected := enabledToggleMap(list,
		func(p backend.PluginInfo) string { return p.Name },
		func(p backend.PluginInfo) bool { return p.Enabled })
	set := &a.toggles.pluginOn
	if set.on == nil {
		set.on = make(map[string]*bool, len(expected))
	}
	if set.sent == nil {
		set.sent = make(map[string]bool, len(expected))
	}
	for name, want := range expected {
		if p, ok := set.on[name]; ok && p != nil {
			*p = *want
			set.sent[name] = *want
			continue
		}
		v := *want
		set.on[name] = &v
		set.sent[name] = v
	}
	for name := range set.on {
		if _, ok := expected[name]; !ok {
			delete(set.on, name)
			delete(set.sent, name)
		}
	}
}
