// view_memory.go：记忆面板 —— 跨会话记忆的列表、搜索与新建/编辑/删除。
package frontend

import (
	"desktop-agent/backend"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// memoryView 渲染记忆面板：.memory/ 目录下全部跨会话记忆的元数据，
// 并支持查看 / 编辑 / 删除（经 memDialog）；顶部搜索框按名称/描述过滤。
func (a *chatApp) memoryView(c *ui.Context) {
	t := c.Theme()

	// 搜索过滤：记忆条目多时快速定位
	memories := filterByKey(a.snapshots.memories, a.lists.memSearch, func(m backend.MemoryFile) string {
		return m.Name + " " + m.Description
	})
	// Key 与 skillsView 同理：必须绑定过滤后的切片，
	// 旧实现绑定全量 a.memories，输入搜索词后行数与 Key 序列错位。
	a.lists.memList.Key = func(i int) any { return memories[i].Filename }

	ui.Column(c).Fill().Padding(24, 16).Gap(14).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Baseline).Children(func() {
			components.Text(c, "记忆").FontSize(20).Bold()
			components.Text(c, fmt.Sprintf("%d 条记忆", len(a.snapshots.memories))).
				FontSize(12).TextColor(t.TextMuted)
			ui.Box(c).Grow(1)
			if btn := components.Button(c, "新建记忆", components.ButtonPrimary); btn.Clicked() {
				a.openMemEdit(true, "")
			}
		})

		components.TextBox(c, &a.lists.memSearch, components.TextBoxOptions{}).
			Placeholder("搜索记忆（名称 / 描述）").Width(280)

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
			capabilityCard(c, m.Name, m.Description, false, func(c *ui.Context) {
				if btn := components.Button(c, "编辑", components.ButtonGhost); btn.Clicked() {
					a.openMemEdit(false, m.Filename)
				}
				if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
					a.askConfirm("删除记忆", "将永久删除「"+m.Name+"」这条记忆，此操作不可撤销。", "删除", func() {
						if err := a.backend.DeleteMemory(m.Filename); err != nil {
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
// Esc/取消收起不清草稿：重开同一目标且仍有草稿时直接恢复，避免误按丢内容。
func (a *chatApp) openMemEdit(isNew bool, filename string) {
	if keep := a.memEdit.name != "" || a.memEdit.desc != "" || a.memEdit.body != ""; keep &&
		a.memEdit.isNew == isNew && a.memEdit.file == filename {
		a.memEdit.open = true
		return
	}
	a.memEdit.isNew = isNew
	a.memEdit.file = filename
	a.memEdit.name = ""
	a.memEdit.desc = ""
	a.memEdit.body = ""
	a.memEdit.err = ""
	if !isNew {
		if a.win == nil {
			if m, ok := a.backend.GetMemory(filename); ok {
				a.memEdit.name = m.Name
				a.memEdit.desc = m.Description
				a.memEdit.body = m.Body
			}
		} else {
			go func() {
				m, ok := a.backend.GetMemory(filename)
				a.win.Update(func() {
					if a.memEdit.isNew || a.memEdit.file != filename {
						return
					}
					if ok {
						a.memEdit.name = m.Name
						a.memEdit.desc = m.Description
						a.memEdit.body = m.Body
					}
				})
			}()
		}
	}
	a.memEdit.open = true
}

// saveMemory 提交记忆编辑：校验名称，新建/覆盖均经后端写盘并重建索引。
func (a *chatApp) saveMemory() {
	if a.memEdit.saving {
		return
	}
	name := strings.TrimSpace(a.memEdit.name)
	if name == "" {
		a.memEdit.err = "名称不能为空"
		return
	}
	file, desc, body := a.memEdit.file, a.memEdit.desc, a.memEdit.body
	apply := func(err error) {
		a.memEdit.saving = false
		if err != nil {
			a.memEdit.err = "保存失败：" + err.Error()
			return
		}
		a.memEdit.open = false
		a.memEdit.err = ""
		// 任务完成：清空草稿，重开（含新建）时走正常加载而不是恢复旧内容
		a.memEdit.name, a.memEdit.desc, a.memEdit.body = "", "", ""
		a.pollSnapshotsAsync()
	}
	a.memEdit.saving = true
	if a.win == nil {
		_, err := a.backend.WriteMemory(file, name, desc, body)
		apply(err)
		return
	}
	go func() {
		_, err := a.backend.WriteMemory(file, name, desc, body)
		a.win.Update(func() { apply(err) })
	}()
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
			settingsField(c, "名称", &a.memEdit.name, "短 kebab-case 标识", false, "")
			settingsField(c, "描述", &a.memEdit.desc, "一行摘要，用于索引检索", false, "")
		},
		body:            &a.memEdit.body,
		bodyLabel:       "正文",
		bodyPlaceholder: "记忆正文（markdown）",
		errMsg:          a.memEdit.err,
		onSave:          a.saveMemory,
	})
}
