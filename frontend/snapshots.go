package frontend

import (
	"reflect"
	"strings"
	"time"

	"desktop-agent/backend"
	"desktop-agent/backend/safego"
)

// pollSnapshotsAsync 后台按当前面板拉取一份服务端版本一致的状态快照并回主线程应用：
// setNav 切页补拉、syncConfigNow 配置同步、statePoller 定时轮询与
// cron 事件即时刷新共用这一条快照通道。
// 快照新旧与本地乐观态先后关系一律由服务端状态版本号判定（见 applyStateSnapshots）。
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
	nav := a.currentNav()
	safego.Go("ui.snapshot", func() {
		completed := false
		defer func() {
			if !completed {
				a.snapshotFetching.Store(false)
			}
		}()
		sn := a.fetchStateSnapshots(nav)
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
	version          uint64 // 采到一致快照时的服务端状态版本
	inconsistent     bool   // 连续多次撞上并发写入未采到一致快照：本轮跳过应用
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
	defaultSubagent  *backend.SubagentDef
	memory           string
	memorySet        bool
	memoryEnabled    bool
	memoryEnabledSet bool
	soul             string
	soulSet          bool
	ctxUsage         backend.ContextUsage
	ctxUsageSet      bool
	sessions         []backend.SessionMeta
	sessionID        string
	perm             backend.PermissionSettings // 工具审批配置
	usage            backend.UsageSnapshot
	usageSet         bool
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

// maxSnapshotCollectTries 是单次拉取遇到并发版本变化时的最大重采次数。
const maxSnapshotCollectTries = 3

// fetchStateSnapshots 用服务端状态版本做 seqlock 式一致性核对（不触碰 UI 状态）：
// 抓取前后各读一次 StateVersion，仅当两次相等才说明读取过程中后端无状态提交，
// 返回带 version 的一致快照；连续撞上并发写入则返回 inconsistent 由调用方跳过本轮。
func (a *chatApp) fetchStateSnapshots(nav string) stateSnapshots {
	for attempt := 0; attempt < maxSnapshotCollectTries; attempt++ {
		v1 := a.backend.StateVersion()
		sn := a.collectStateSnapshots(nav)
		if v2 := a.backend.StateVersion(); v2 == v1 {
			sn.version = v2
			return sn
		}
	}
	return stateSnapshots{inconsistent: true}
}

// collectStateSnapshots 按当前页面拉取一次字段集合（一致性核对由 fetchStateSnapshots 包裹）。
// 按当前页面只拉必要数据：
//   - 侧栏徽标与列表依赖的 jobs/tools/mcps/perm 等纯内存态每轮都取（mcps 供全局 MCP 失败徽标）；
//   - 对话页补 todos/上下文占用/会话列表；记忆页补记忆摘要；
//   - 运行历史是「每个任务读一次文件」的重操作，只在定时任务页或有任务正在运行时拉取；
//   - Config() 不进入周期轮询：模型/工作区变更由 UI 保存/切换路径即时同步。
func (a *chatApp) collectStateSnapshots(nav string) stateSnapshots {
	jobs := a.backend.ListCronJobs()
	cronRunning := a.backend.CronRunning()
	sn := stateSnapshots{
		jobs:             nonNilSlice(jobs),
		cronRunning:      cronRunning,
		tools:            nonNilSlice(a.backend.ListTools()),
		mcps:             nonNilSlice(a.backend.ListMCPServers()),
		skills:           nonNilSlice(a.backend.ListSkills()),
		perm:             a.backend.Permissions(),
		usage:            a.backend.UsageStats(),
		usageSet:         true,
		modelHealth:      nonNilSlice(a.backend.ModelHealth()),
		memoryEnabled:    a.backend.MemoryEnabled(),
		memoryEnabledSet: true,
		// 自定义指令是全局内存快照，每轮同步一次保持本地缓存新鲜。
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
	case "plugins":
		sn.plugins = nonNilSlice(a.backend.ListPlugins())
		sn.marketplaces = nonNilSlice(a.backend.ListMarketplaces())
		sn.slashCommands = nonNilSlice(a.backend.ListSlashCommands())
	case "subagents":
		sn.subagents = nonNilSlice(a.backend.ListSubagents())
		def := a.backend.DefaultSubagent()
		sn.defaultSubagent = &def
	case "memory":
		sn.memory = a.backend.GetMemory()
		sn.memorySet = true
	case "soul":
		sn.soul = a.backend.GetSoul()
		sn.soulSet = true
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
// 服务端版本小于已应用快照版本的旧快照直接丢弃；各领域再按自己的乐观版本水印
// 决定本地即时更新是否已包含在该快照版本内。nil 列表/可选字段表示本轮未拉取，沿用缓存。
func (a *chatApp) applyStateSnapshots(sn stateSnapshots) {
	if sn.inconsistent || sn.version < a.appliedVersion {
		return
	}
	if sn.version > a.appliedVersion {
		a.appliedVersion = sn.version
	}
	a.applyCoreSnapshots(sn)
	a.applyCronSnapshot(sn)
	a.applySessionSnapshot(sn)
	a.applyToolSnapshots(sn)
	a.applyPluginSnapshots(sn)
	a.applySubagentSnapshot(sn)
	a.applyMemorySnapshot(sn)
	a.applySoulSnapshot(sn)
	a.applySettingsSnapshot(sn)
}

// applyCoreSnapshots 应用与本地乐观态无关的轻量快照字段。
func (a *chatApp) applyCoreSnapshots(sn stateSnapshots) {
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

// applyCronSnapshot 应用定时任务定义、运行历史与运行态；版本低于本地变更水印的快照不得回滚乐观值。
func (a *chatApp) applyCronSnapshot(sn stateSnapshots) {
	if sn.jobs != nil && a.domains.jobs.allows(sn.version) {
		a.cron.jobs = sn.jobs
		a.domains.jobs.clear()
	}
	if sn.cronRuns != nil { // nil 表示本轮未拉取，沿用缓存
		a.cron.runs = sn.cronRuns
	}
	if sn.cronRunning != nil && a.domains.running.allows(sn.version) {
		// 快照服务端版本 >= 事件/点击版本时（后端已在发 EventCronEnd 前释放运行态），
		// 后端运行态列表必然已包含那次状态转移，直接按快照对齐并清除水印。
		running := make(map[string]bool, len(sn.cronRunning))
		for id, on := range sn.cronRunning {
			if on {
				running[id] = true
			}
		}
		a.cron.running = running
		a.domains.running.clear()
	}
}

// applySessionSnapshot 应用待办、上下文占用与会话快照；
// 这些数据都归属当前会话，本地会话变更后的旧版本快照不得覆盖。
func (a *chatApp) applySessionSnapshot(sn stateSnapshots) {
	if !a.domains.session.allows(sn.version) {
		return
	}
	a.domains.session.clear()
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
	if sn.tools != nil && a.domains.tools.allows(sn.version) {
		if !reflect.DeepEqual(a.snapshots.tools, sn.tools) {
			a.snapshots.tools = sn.tools
			a.rebuildToolToggles(sn.tools)
		}
		a.domains.tools.clear()
	}
	if sn.mcps != nil && a.domains.mcp.allows(sn.version) {
		if !reflect.DeepEqual(a.snapshots.mcps, sn.mcps) {
			a.snapshots.mcps = sn.mcps
			a.rebuildMCPToggles(sn.mcps, sn.version)
		}
		a.domains.mcp.clear()
	}
	if sn.skills != nil && a.domains.skills.allows(sn.version) {
		if !reflect.DeepEqual(a.snapshots.skills, sn.skills) {
			a.snapshots.skills = sn.skills
			a.rebuildSkillToggles(sn.skills)
		}
		a.domains.skills.clear()
	}
}

// applyPluginSnapshots 应用插件、市场与斜杠命令快照；本地插件操作后版本不足的快照不得覆盖。
func (a *chatApp) applyPluginSnapshots(sn stateSnapshots) {
	if a.domains.plugins.allows(sn.version) {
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
		if sn.plugins != nil || sn.marketplaces != nil {
			a.domains.plugins.clear()
		}
	}
	if sn.slashCommands != nil {
		a.snapshots.slashCommands = sn.slashCommands
	}
}

// applySubagentSnapshot 应用自定义子代理快照；本地保存/删除后版本不足的快照不得覆盖。
func (a *chatApp) applySubagentSnapshot(sn stateSnapshots) {
	if sn.defaultSubagent != nil && a.domains.subagents.allows(sn.version) {
		a.snapshots.defaultSubagent = cloneSubagentView(*sn.defaultSubagent)
	}
	if sn.subagents != nil && a.domains.subagents.allows(sn.version) {
		a.snapshots.subagents = sn.subagents
		a.domains.subagents.clear()
	}
}

// applyMemorySnapshot 应用整份记忆快照：首次载入或本地草稿与已保存内容一致时同步，
// 草稿有未保存修改时保留草稿，避免轮询冲掉用户输入（与人格页同口径）。
func (a *chatApp) applyMemorySnapshot(sn stateSnapshots) {
	if !sn.memorySet {
		return
	}
	if !a.memory.loaded || (!a.memory.saving && a.memory.draft == a.memory.content) {
		a.memory.content = sn.memory
		a.memory.draft = sn.memory
	}
	a.memory.loaded = true
}

// applySoulSnapshot 应用人格设定快照：首次载入或本地草稿与已保存内容一致时同步，
// 草稿有未保存修改时保留草稿，避免轮询冲掉用户输入。
func (a *chatApp) applySoulSnapshot(sn stateSnapshots) {
	if !sn.soulSet {
		return
	}
	if !a.soul.loaded || (!a.soul.saving && a.soul.draft == a.soul.content) {
		a.soul.content = sn.soul
		a.soul.draft = sn.soul
	}
	a.soul.loaded = true
}

// applySettingsSnapshot 应用工具审批配置快照，变化时重建下拉绑定。
func (a *chatApp) applySettingsSnapshot(sn stateSnapshots) {
	if !a.domains.perm.allows(sn.version) {
		return
	}
	a.domains.perm.clear()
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
// 复用已有 *bool 指针保持 Switch 绑定稳定；开关请求进行中或快照服务端版本低于
// 本地开关完成版本时，保留本地乐观值，避免在途旧快照把用户操作闪回旧值。
func (a *chatApp) rebuildMCPToggles(servers []backend.MCPServerStatus, version uint64) {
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
			keepLocal := !a.toolPanel.mcpSnapshotAllows(server, version)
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
	// 采信到足够新快照的服务器清除其版本水印，后续快照恢复常规校正。
	for _, rt := range a.toolPanel.mcp {
		if rt.watermark.allows(version) {
			rt.watermark.clear()
		}
	}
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
