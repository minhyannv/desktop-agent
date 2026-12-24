package frontend

// toggleState：工具/技能/MCP 开关图（applyStateSnapshots 统一重建；
// 帧内变化经 toggleSet.commit 即时提交后端）。
type toggleState struct {
	toolOn    toggleSet // 内置工具开关
	skillOn   toggleSet // 技能开关
	mcpOn     toggleSet // MCP 服务器开关
	mcpToolOn toggleSet // MCP 服务器内逐工具开关（key: 服务器|工具名）
	pluginOn  toggleSet // 插件启用开关
}

// toggleSet 是一组「名字 → 开关指针」的即时绑定状态。
// on 是渲染用的稳定指针（跨帧复用，避免每帧新建指针破坏 Switch 绑定），
// sent 是已提交值，两者差异即一次用户操作。
type toggleSet struct {
	on   map[string]*bool
	sent map[string]bool
}

// newToggleSet 用初始开关图构造，sent 与 on 一致（首帧不算变化）。
func newToggleSet(on map[string]*bool) toggleSet {
	return toggleSet{on: on, sent: ptrBoolMap(on)}
}

// ptr 返回名字对应的稳定开关指针（缺失时按默认值创建）。
func (t *toggleSet) ptr(key string, def bool) *bool {
	if t.on == nil {
		t.on = make(map[string]*bool)
	}
	if t.sent == nil {
		t.sent = make(map[string]bool)
	}
	if p, ok := t.on[key]; ok && p != nil {
		return p
	}
	v := def
	t.on[key] = &v
	t.sent[key] = def
	return &v
}

// commit 检测开关相对已提交值的变化并提交：先调用 set，成功后才更新 sent；
// 同步失败时把指针回拨到已提交值（异步路径由调用方经 rollback 回滚）。
func (t *toggleSet) commit(key string, set func(bool) error) (changed bool, err error) {
	p, ok := t.on[key]
	if !ok || p == nil {
		return false, nil
	}
	if t.sent == nil {
		t.sent = make(map[string]bool)
	}
	prev, hadSent := t.sent[key]
	if !hadSent {
		prev = false
	}
	next := *p
	if next == prev {
		return false, nil
	}
	if err := set(next); err != nil {
		*p = prev
		t.sent[key] = prev
		return true, err
	}
	// set 可能在同步路径内已回滚（例如窗口未就绪时 runAsync 同步执行），
	// 仅在指针仍停留在本次提交值时记录已提交状态。
	if *p == next {
		t.sent[key] = next
	}
	return true, nil
}

// rollback 把指定开关及其已提交值回滚到给定状态（异步提交失败时调用）。
func (t *toggleSet) rollback(key string, value bool) {
	if t.on == nil {
		t.on = make(map[string]*bool)
	}
	if t.sent == nil {
		t.sent = make(map[string]bool)
	}
	t.sent[key] = value
	if p, ok := t.on[key]; ok && p != nil {
		*p = value
		return
	}
	v := value
	t.on[key] = &v
}

// replace 用新快照整体替换开关图（on 重建、sent 同步）。
func (t *toggleSet) replace(on map[string]*bool) {
	t.on = on
	t.sent = ptrBoolMap(on)
}

// selectSet 是一组「键 → 下拉选项值」的即时绑定状态（NativeSelect 绑定稳定指针，
// 跨帧复用），与 toggleSet 同构：on 为渲染用的指针，sent 为已提交值，两者差异即一次用户操作。
type selectSet struct {
	on   map[string]*string
	sent map[string]string
}

// ptr 返回 key 对应的稳定指针（缺失时按默认值创建）。
func (s *selectSet) ptr(key, def string) *string {
	if s.on == nil {
		s.on, s.sent = make(map[string]*string), make(map[string]string)
	}
	if p, ok := s.on[key]; ok && p != nil {
		return p
	}
	v := def
	s.on[key] = &v
	s.sent[key] = def
	return &v
}

// commit 检测选项相对已提交值的变化并提交，changed 报告本次是否有变化；
// 提交失败时把指针拨回已提交值，界面不停留在未生效的选项上。
func (s *selectSet) commit(key string, set func(string) error) (changed bool, err error) {
	p, ok := s.on[key]
	if !ok || p == nil || *p == s.sent[key] {
		return false, nil
	}
	if err := set(*p); err != nil {
		*p = s.sent[key]
		return true, err
	}
	s.sent[key] = *p
	return true, nil
}

// replace 用新快照整体替换选项图（on 重建、sent 同步）。
func (s *selectSet) replace(on map[string]string) {
	s.on = make(map[string]*string, len(on))
	s.sent = make(map[string]string, len(on))
	for k, v := range on {
		v := v
		s.on[k] = &v
		s.sent[k] = v
	}
}
