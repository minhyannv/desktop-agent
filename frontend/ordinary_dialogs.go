package frontend

import "github.com/egoist/mygo/ui"

// ordinaryDialogID 标识普通弹窗；普通弹窗共用一套遮罩，同一时刻只允许一个。
type ordinaryDialogID string

const (
	dialogSettings     ordinaryDialogID = "settings"
	dialogSkill        ordinaryDialogID = "skill"
	dialogCommand      ordinaryDialogID = "command"
	dialogSubagent     ordinaryDialogID = "subagent"
	dialogMCPAdd       ordinaryDialogID = "mcpAdd"
	dialogMCPEdit      ordinaryDialogID = "mcpEdit"
	dialogToolConfig   ordinaryDialogID = "toolConfig"
	dialogMarketAdd    ordinaryDialogID = "marketAdd"
	dialogWorkspace    ordinaryDialogID = "workspace"
	dialogNewTask      ordinaryDialogID = "newTask"
	dialogWorktreeDiff ordinaryDialogID = "worktreeDiff"
	dialogCronRun      ordinaryDialogID = "cronRun"
	dialogCronCreate   ordinaryDialogID = "cronCreate"
	dialogCronEdit     ordinaryDialogID = "cronEdit"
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
		{dialogCronRun, &a.cron.runView.open, (*chatApp).cronRunDialog},
		{dialogCronCreate, &a.cron.createOpen, (*chatApp).cronCreateDialog},
		{dialogCronEdit, &a.cron.editOpen, (*chatApp).cronEditDialog},
		{dialogSkill, &a.skillEdit.open, (*chatApp).skillDialog},
		{dialogCommand, &a.commandEdit.open, (*chatApp).commandDialog},
		{dialogSubagent, &a.subagentEdit.open, (*chatApp).subagentDialog},
		{dialogMCPAdd, &a.toolPanel.addOpen, (*chatApp).mcpAddDialog},
		{dialogMCPEdit, &a.toolPanel.editOpen, (*chatApp).mcpEditDialog},
		{dialogToolConfig, &a.toolPanel.configOpen, (*chatApp).toolConfigDialog},
		{dialogMarketAdd, &a.marketAdd.open, (*chatApp).marketAddDialog},
		{dialogNewTask, &a.workspace.taskOpen, (*chatApp).newTaskDialog},
		{dialogWorktreeDiff, &a.workspace.diffOpen, (*chatApp).worktreeDiffDialog},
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
	a.showNotice(trText("请先关闭当前弹窗"), false)
	return true
}

// renderOrdinaryDialogs 按固定顺序渲染普通弹窗：阻断式弹窗打开期间也保持挂载，
// 只作为更上层的 overlay 盖在上面（view 中阻断弹窗构建顺序在后，DialogBase 的 modal
// 栈也只把 Esc/遮罩交给最上层）。这样普通弹窗的滚动位置、输入框焦点不被销毁重建丢失。
func (a *chatApp) renderOrdinaryDialogs(c *ui.Context) {
	for _, d := range a.ordinaryDialogs() {
		if *d.open {
			d.render(a, c)
		}
	}
}
