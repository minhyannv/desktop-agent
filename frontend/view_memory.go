// view_memory.go：记忆面板 —— 跨会话记忆的列表、搜索与新建/编辑/删除。
package frontend

import (
	"desktop-agent/backend"
	"desktop-agent/backend/safego"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// memoryView 渲染记忆面板：全部跨会话记忆的列表，
// 并支持查看 / 编辑 / 删除（经 memDialog）；顶部搜索框按标题/正文过滤。
func (a *chatApp) memoryView(c *ui.Context) {
	// 搜索过滤：记忆条目多时快速定位
	memories := filterByKey(a.snapshots.memories, a.lists.memSearch, func(m backend.MemoryEntry) string {
		return m.Title + " " + m.Body
	})
	// Key 与 skillsView 同理：必须绑定过滤后的切片，
	// 旧实现绑定全量 a.memories，输入搜索词后行数与 Key 序列错位。
	// 标题即标识，直接作列表 Key。
	a.lists.memList.Key = func(i int) any { return memories[i].Title }

	pageLayout(c, func() {
		pageHeader(c, "记忆", fmt.Sprintf("%d 条记忆", len(a.snapshots.memories)), func() {
			if btn := components.Button(c, "新建记忆", components.ButtonPrimary); btn.Clicked() {
				a.openMemEdit(true, "")
			}
		})

		components.TextBox(c, &a.lists.memSearch, components.TextBoxOptions{}).
			Placeholder("搜索记忆（标题 / 正文）").Width(280)

		if len(a.snapshots.memories) == 0 {
			emptyState(c, lucide.Brain(), "暂无记忆", "", nil)
			return
		}
		if len(memories) == 0 {
			emptyState(c, lucide.Brain(), "没有匹配的记忆", "", nil)
			return
		}

		components.List(c, &a.lists.memList, len(memories), func(i int) {
			m := memories[i]
			capabilityCard(c, m.Title, m.Body, false, func(c *ui.Context) {
				if btn := components.Button(c, "编辑", components.ButtonGhost); btn.Clicked() {
					a.openMemEdit(false, m.Title)
				}
				if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
					a.askConfirm("删除记忆", "将永久删除「"+m.Title+"」这条记忆，此操作不可撤销。", "删除", func() {
						if err := a.backend.DeleteMemory(m.Title); err != nil {
							a.showNotice("删除失败："+err.Error(), false)
							return
						}
						a.pollSnapshotsAsync()
					})
				}
			})
		}).Grow(1).Gap(8)
	})
}

// openMemEdit 打开记忆编辑器：新建时字段清空；编辑时从后端拉取既有内容。
// 标题即标识，target 就是被编辑记忆的标题。
// Esc/取消收起不清草稿：重开同一目标且仍有草稿时直接恢复，避免误按丢内容。
func (a *chatApp) openMemEdit(isNew bool, target string) {
	if keep := a.memEdit.title != "" || a.memEdit.body != ""; keep &&
		a.memEdit.isNew == isNew && a.memEdit.target == target {
		a.memEdit.open = true
		return
	}
	a.memEdit.isNew = isNew
	a.memEdit.target = target
	a.memEdit.title = ""
	a.memEdit.body = ""
	a.memEdit.err = ""
	if !isNew {
		if a.win == nil {
			if m, ok := a.backend.GetMemory(target); ok {
				a.memEdit.title = m.Title
				a.memEdit.body = m.Body
			}
		} else {
			safego.Go("ui.memoryLoad", func() {
				m, ok := a.backend.GetMemory(target)
				a.win.Update(func() {
					if a.memEdit.isNew || a.memEdit.target != target {
						return
					}
					if ok {
						a.memEdit.title = m.Title
						a.memEdit.body = m.Body
					}
				})
			})
		}
	}
	a.memEdit.open = true
}

// saveMemory 提交记忆编辑：校验标题，新建/覆盖均经后端写盘并重建索引。
func (a *chatApp) saveMemory() {
	if a.memEdit.saving {
		return
	}
	title, body := strings.TrimSpace(a.memEdit.title), a.memEdit.body
	if title == "" {
		a.memEdit.err = "标题不能为空"
		return
	}
	apply := func(err error) {
		a.memEdit.saving = false
		if err != nil {
			a.memEdit.err = "保存失败：" + err.Error()
			return
		}
		a.memEdit.open = false
		a.memEdit.err = ""
		// 任务完成：清空草稿，重开（含新建）时走正常加载而不是恢复旧内容
		a.memEdit.title, a.memEdit.body = "", ""
		a.pollSnapshotsAsync()
	}
	a.memEdit.saving = true
	if a.win == nil {
		apply(a.backend.WriteMemory(title, body))
		return
	}
	safego.Go("ui.memorySave", func() {
		err := a.backend.WriteMemory(title, body)
		a.win.Update(func() { apply(err) })
	})
}

// memDialog 渲染记忆新建/编辑表单浮层（共用 formDialog）。
func (a *chatApp) memDialog(c *ui.Context) {
	if !a.memEdit.open {
		return
	}
	title := "新建记忆"
	if !a.memEdit.isNew {
		title = "编辑记忆"
	}
	a.formDialog(c, formDialogOptions{
		open:  &a.memEdit.open,
		title: title,
		renderFields: func(c *ui.Context) {
			if a.memEdit.isNew {
				settingsField(c, "标题", &a.memEdit.title, "一行短标题，作为记忆标识", false, "")
			} else {
				// 标题即标识且创建后不可改：编辑模式标题只读展示，
				// 要换标题只能删旧建新。
				settingsRow(c, "标题", a.memEdit.title)
			}
		},
		body:            &a.memEdit.body,
		bodyLabel:       "正文",
		bodyPlaceholder: "记忆正文（markdown）",
		errMsg:          a.memEdit.err,
		onSave:          a.saveMemory,
	})
}
