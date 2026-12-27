package frontend

import "github.com/egoist/mygo/ui"

// toggleState：工具/技能/MCP/插件开关图（指针跨帧复用保持 Switch 绑定稳定；
// 持久化副作用只由 appSwitch 的用户 Changed 事件驱动，不在渲染期做值 diff 写盘）。
type toggleState struct {
	toolOn    toggleSet // 内置工具开关
	skillOn   toggleSet // 技能开关
	mcpOn     toggleSet // MCP 服务器开关
	mcpToolOn toggleSet // MCP 服务器内逐工具开关（key: 服务器|工具名）
	pluginOn  toggleSet // 插件启用开关
}

// toggleSet 是一组「名字 → 开关指针」的绑定状态。
// on 是渲染用的稳定指针（跨帧复用，避免每帧新建指针破坏 Switch 绑定）；
// sent 是最近一次后端确认（或已提交成功）的值；pending 标记保存中开关（禁用重复点击）。
type toggleSet struct {
	on      map[string]*bool
	sent    map[string]bool
	pending map[string]bool
}

// newToggleSet 用初始开关图构造。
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
	if t.pending == nil {
		t.pending = make(map[string]bool)
	}
	if p, ok := t.on[key]; ok && p != nil {
		return p
	}
	v := def
	t.on[key] = &v
	t.sent[key] = def
	return &v
}

// rollback 把指定开关指针与已提交值回滚到给定状态（异步保存失败或确认取消时调用）。
func (t *toggleSet) rollback(key string, value bool) {
	p := t.ptr(key, value)
	*p = value
	t.sent[key] = value
}

// markSent 记录一次已成功落盘的值（不改动当前渲染指针）。
func (t *toggleSet) markSent(key string, value bool) {
	if t.sent == nil {
		t.sent = make(map[string]bool)
	}
	t.sent[key] = value
}

// setPending / isPending 维护保存中状态（供 Switch.Disabled 使用）。
func (t *toggleSet) setPending(key string, on bool) {
	if t.pending == nil {
		t.pending = make(map[string]bool)
	}
	t.pending[key] = on
}

func (t *toggleSet) isPending(key string) bool {
	return t != nil && t.pending[key]
}

// replace 用新快照整体替换开关图（on 重建、sent 同步；保留进行中 pending 标记）。
func (t *toggleSet) replace(on map[string]*bool) {
	t.on = on
	t.sent = ptrBoolMap(on)
}

// selectSet 是一组「键 → 下拉选项值」的即时绑定状态（NativeSelect 绑定稳定指针，跨帧复用）。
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

// rollback 把下拉指针与已提交值回滚到给定值。
func (s *selectSet) rollback(key, value string) {
	*s.ptr(key, value) = value
	s.sent[key] = value
}

// markSent 记录一次已成功保存的值。
func (s *selectSet) markSent(key, value string) {
	if s.sent == nil {
		s.sent = make(map[string]string)
	}
	s.sent[key] = value
}

// sentVal 返回 key 最近一次已提交的值。
func (s *selectSet) sentVal(key string) string {
	return s.sent[key]
}

// replace 用新快照整体替换选项图。
func (s *selectSet) replace(on map[string]string) {
	s.on = make(map[string]*string, len(on))
	s.sent = make(map[string]string, len(on))
	for k, v := range on {
		v := v
		s.on[k] = &v
		s.sent[k] = v
	}
}

// appSwitch 构建带主题外观的开关并只在用户真正拨动时回调 onChange：
// 用原生 Switch.Changed() 动作通知替代渲染期比较 *p 的副作用触发（遵守 MyGo 渲染无外部副作用规则）。
func appSwitch(c *ui.Context, ptr *bool, label string, disabled bool, onChange func(bool)) {
	sw := ui.Switch(c, ptr).Label(label).Disabled(disabled)
	if sw.Changed() && onChange != nil {
		onChange(*ptr)
	}
}

// saveBoolToggle 处理一次即时开关事件（控件指针已拨到 next）：
// 后台写后端期间以 pending 禁点并用水印阻止旧快照覆盖；成功同步 sent，失败回滚指针到 !next。
func (a *chatApp) saveBoolToggle(set *toggleSet, key string, next bool, domain *versionWatermark, apply func() error, failMsg string) {
	if set.isPending(key) {
		set.rollback(key, !next)
		return
	}
	set.setPending(key, true)
	domain.beginPending()
	var err error
	runAsync(a, "ui.boolToggle", func() { err = apply() }, func() {
		set.setPending(key, false)
		domain.settle(a.backend.StateVersion())
		if err != nil {
			set.rollback(key, !next)
			a.showNotice(failMsg+trText("：")+err.Error(), false)
		} else {
			set.markSent(key, next)
		}
		a.pollSnapshotsAsync()
	})
}

// saveInstantPref 执行一次「即时生效」偏好落盘（主题/时区/敏感词/记忆开关）：
// 后台写盘、进行中防重入，状态回执在主线程完成回调中写入；成功后调用 onOK 同步基线。
func (a *chatApp) saveInstantPref(key string, apply func() error, rollback func(), status *string, okFlag *bool, okMsg string, onOK func()) {
	if a.settings.instantSaving == nil {
		a.settings.instantSaving = map[string]bool{}
	}
	if a.settings.instantSaving[key] {
		rollback()
		return
	}
	a.settings.instantSaving[key] = true
	var err error
	runAsync(a, "ui.instantPref", func() { err = apply() }, func() {
		a.settings.instantSaving[key] = false
		if err != nil {
			rollback()
			setStatus(status, okFlag, trText("保存失败：")+err.Error(), false)
			return
		}
		if onOK != nil {
			onOK()
		}
		setStatus(status, okFlag, okMsg, true)
		a.pollSnapshotsAsync()
	})
}
