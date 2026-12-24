package frontend

import "sync/atomic"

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

// snapshotClock 统一管理快照发起序号与已应用序号。
// 发起序号可由后台 goroutine 分配（原子递增），已应用序号只在主线程读写。
type snapshotClock struct {
	issued  atomic.Uint64
	applied uint64
}

func (c *snapshotClock) next() uint64 {
	return c.issued.Add(1)
}

func (c *snapshotClock) latest() uint64 {
	return c.issued.Load()
}

// accept 判断快照序号是否足够新；足够新时记录为已应用序号。
func (c *snapshotClock) accept(seq uint64) bool {
	if seq < c.applied {
		return false
	}
	c.applied = seq
	return true
}

// snapshotBarrier 记录本地乐观更新发生时的快照序号：
// 序号不晚于屏障的在途快照不得覆盖本地状态。
type snapshotBarrier struct {
	after uint64
}

func (b *snapshotBarrier) mark(latest uint64) {
	b.after = latest
}

func (b *snapshotBarrier) accepts(seq uint64) bool {
	return seq > b.after
}

// mutationEpochs 记录各领域本地状态变更代际：快照发起时拷贝代际，
// 应用时只有代际未变才采信，避免在途旧快照打回本地变更。
type mutationEpochs struct {
	plugins   uint64
	subagents uint64
	session   uint64
}

func epochFresh(snapshot, current uint64) bool {
	return snapshot == 0 || snapshot == current
}
