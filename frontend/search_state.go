package frontend

// searchState 承载「查询词 → 异步结果」的通用搜索状态：query 是最近一次
// 请求的查询词，done 标记结果是否已到达，guard 拦截乱序回包。
type searchState[T any] struct {
	query string
	hits  []T
	done  bool
	guard requestSeq
}

// ready 报告查询词 q 的结果是否已到达。
func (s *searchState[T]) ready(q string) bool {
	return q != "" && s.done && s.query == q
}

// begin 开始一次新查询并返回代际令牌；第二个返回值表示是否需要异步搜索。
// 查询词未变化或为空时直接返回 false（空查询会清空结果并标记完成）。
func (s *searchState[T]) begin(q string) (uint64, bool) {
	if q == s.query {
		return 0, false
	}
	s.query = q
	s.done = false
	token := s.guard.next()
	if q == "" {
		s.hits = nil
		s.done = true
		return token, false
	}
	return token, true
}

// complete 写入异步搜索结果；过期或查询词已变的回包被丢弃并返回 false。
func (s *searchState[T]) complete(token uint64, q string, hits []T) bool {
	if !s.guard.current(token) || s.query != q {
		return false
	}
	s.hits = hits
	s.done = true
	return true
}

// reset 作废进行中的搜索结果，让下一次搜索按当前查询词重新查询。
func (s *searchState[T]) reset() {
	s.query = ""
	s.hits = nil
	s.done = false
	s.guard.invalidate()
}
