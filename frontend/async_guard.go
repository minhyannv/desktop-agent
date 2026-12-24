package frontend

// requestSeq 是单通道异步请求的代际护栏：发起请求时 next 返回令牌，
// 回包时用 current 判断令牌是否仍为最新；invalidate 作废所有在途请求。
type requestSeq struct {
	seq uint64
}

func (r *requestSeq) next() uint64 {
	r.seq++
	return r.seq
}

func (r *requestSeq) invalidate() {
	r.seq++
}

func (r *requestSeq) current(token uint64) bool {
	return r.seq == token
}

func (r *requestSeq) value() uint64 {
	return r.seq
}

// requestGuard 按 key 维护异步请求代际（如每行模型、每个 MCP 服务器）。
type requestGuard[K comparable] struct {
	seq map[K]uint64
}

func (g *requestGuard[K]) next(key K) uint64 {
	if g.seq == nil {
		g.seq = make(map[K]uint64)
	}
	g.seq[key]++
	return g.seq[key]
}

func (g *requestGuard[K]) invalidate(key K) {
	if g.seq == nil {
		g.seq = make(map[K]uint64)
	}
	g.seq[key]++
}

func (g *requestGuard[K]) current(key K, token uint64) bool {
	return g.seq[key] == token
}

func (g *requestGuard[K]) forget(key K) {
	delete(g.seq, key)
}

func (g *requestGuard[K]) reset() {
	g.seq = nil
}

// versionWatermark 是一个领域的服务端版本水印：本地乐观更新后，
// 只有服务端版本 >= minVersion 的一致快照才允许覆盖该领域。
// 零值（minVersion=0, pending=false）表示无乐观覆盖，任意快照可采信。
type versionWatermark struct {
	minVersion uint64 // 允许覆盖的最小服务端版本；0 = 未设屏障
	pending    bool   // 后台变更 work 尚未返回：期间一律不覆盖本领域本地状态
}

// beginPending 标记后台变更进行中：返回前阻止任何快照覆盖本领域乐观态。
func (w *versionWatermark) beginPending() {
	w.pending = true
}

// settle 标记后台变更已返回：记录变更提交后的服务端版本作为覆盖下界。
// 由于后端写方法在返回前已推进版本，后续采到的 version >= minVersion 的一致快照
// 必然包含本次已提交的变更（拉取前后版本号一致的 seqlock 保证）。
func (w *versionWatermark) settle(postVersion uint64) {
	w.pending = false
	w.minVersion = postVersion
	if postVersion == 0 {
		w.clear()
	}
}

// markCommitted 记录一次已同步完成的后端变更或事件对应的服务端版本。
func (w *versionWatermark) markCommitted(v uint64) {
	w.settle(v)
}

// clear 清除乐观水印（采信到足够新快照后恢复常规覆盖）。
func (w *versionWatermark) clear() {
	w.minVersion = 0
	w.pending = false
}

// allows 报告服务端版本为 v 的快照是否允许覆盖本领域。
func (w *versionWatermark) allows(v uint64) bool {
	return !w.pending && (w.minVersion == 0 || v >= w.minVersion)
}

// domainVersions 汇总前端各领域的服务端版本水印（全部只在 UI 主线程读写）。
type domainVersions struct {
	jobs      versionWatermark // 定时任务定义/状态
	running   versionWatermark // 定时任务运行态（事件与立即运行即时更新）
	tools     versionWatermark // 内置工具列表与开关
	skills    versionWatermark // 技能列表与开关
	mcp       versionWatermark // MCP 列表与开关（服务器开关另有 per-server 水印）
	perm      versionWatermark // 审批模式下拉（后端写盘期间防在途快照回写）
	plugins   versionWatermark // 插件/市场列表与插件开关
	subagents versionWatermark // 自定义子代理列表
	session   versionWatermark // 会话 ID、会话列表、待办与上下文占用
}
