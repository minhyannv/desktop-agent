package frontend

import "github.com/egoist/mygo/ui"

// ordinaryDialogID 标识普通弹窗；普通弹窗共用一套遮罩，同一时刻只允许一个。
type ordinaryDialogID string

const (
	dialogSettings     ordinaryDialogID = "settings"
	dialogSkill        ordinaryDialogID = "skill"
	dialogMemory       ordinaryDialogID = "memory"
	dialogCommand      ordinaryDialogID = "command"
	dialogSubagent     ordinaryDialogID = "subagent"
	dialogMarketAdd    ordinaryDialogID = "marketAdd"
	dialogPluginConfig ordinaryDialogID = "pluginConfig"
	dialogWorkspace    ordinaryDialogID = "workspace"
	dialogRename       ordinaryDialogID = "rename"
)

// ordinaryDialogEntry 把弹窗的开关指针与渲染函数绑定在一张表中：
// 判断是否已有弹窗打开、拦截新开弹窗与按固定顺序渲染都从这里取数。
type ordinaryDialogEntry struct {
	id     ordinaryDialogID
	open   *bool
	render func(*chatApp, *ui.Context)
}

// ordinaryDialogs 返回全部普通弹窗的入口（顺序即渲染顺序）。
func (a *chatApp) ordinaryDialogs() []ordinaryDialogEntry {
	return []ordinaryDialogEntry{
		{dialogRename, &a.session.renameOpen, (*chatApp).renameSessionDialog},
		{dialogSkill, &a.skillEdit.open, (*chatApp).skillDialog},
		{dialogCommand, &a.commandEdit.open, (*chatApp).commandDialog},
		{dialogMemory, &a.memEdit.open, (*chatApp).memDialog},
		{dialogSubagent, &a.subagentEdit.open, (*chatApp).subagentDialog},
		{dialogMarketAdd, &a.marketAdd.open, (*chatApp).marketAddDialog},
		{dialogPluginConfig, &a.pluginConfig.open, (*chatApp).pluginConfigDialog},
		{dialogWorkspace, &a.workspace.open, (*chatApp).workspaceDialog},
		{dialogSettings, &a.settings.open, (*chatApp).settingsDialog},
	}
}

// ordinaryDialogOpenExcept 报告除 keep 外是否还有普通弹窗打开。
func (a *chatApp) ordinaryDialogOpenExcept(keep ordinaryDialogID) bool {
	for _, d := range a.ordinaryDialogs() {
		if d.id != keep && *d.open {
			return true
		}
	}
	return false
}

// rejectOtherOrdinaryDialog 在已有其他普通弹窗打开时给出提示并返回 true。
func (a *chatApp) rejectOtherOrdinaryDialog(keep ordinaryDialogID) bool {
	if !a.ordinaryDialogOpenExcept(keep) {
		return false
	}
	a.showNotice("请先关闭当前弹窗", false)
	return true
}

// renderOrdinaryDialogs 按固定顺序渲染普通弹窗；有阻断式弹窗时暂停渲染，
// 但保留 open 状态，阻断弹窗关闭后原样恢复。
func (a *chatApp) renderOrdinaryDialogs(c *ui.Context) {
	if a.blockingModalOpen() {
		return
	}
	for _, d := range a.ordinaryDialogs() {
		if *d.open {
			d.render(a, c)
		}
	}
}
