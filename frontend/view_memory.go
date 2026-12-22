package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// memoryView 渲染记忆面板：全部跨会话记忆的列表，
// 并支持查看 / 编辑 / 删除（经 memDialog）；顶部搜索框按标题过滤。
func (a *chatApp) memoryView(c *ui.Context) {
	// 搜索过滤：记忆条目多时快速定位。
	memories := filterByKey(a.snapshots.memories, a.lists.memSearch, func(m backend.MemorySummary) string {
		return m.Title
	})
	// Key 绑定过滤后的切片，与 skillsView 同理；标题即标识，直接作列表 Key。
	a.lists.memList.Key = func(i int) any { return memories[i].Title }

	pageLayout(c, func() {
		pageHeader(c, "记忆", fmt.Sprintf("%d 条记忆", len(a.snapshots.memories)), func() {
			if btn := components.Button(c, "新建记忆", components.ButtonPrimary); btn.Clicked() {
				a.openMemEdit(true, "")
			}
		})

		listSearch(c, &a.lists.memSearch, "搜索标题")

		if len(a.snapshots.memories) == 0 {
			emptyState(c, lucide.Brain(), "暂无记忆", "保存长期偏好或约定，随时可编辑。",
				"新建记忆", func() { a.openMemEdit(true, "") })
			return
		}
		if len(memories) == 0 {
			emptyState(c, lucide.Brain(), "没有匹配的记忆", "换个关键词试试。",
				"清空搜索", func() { a.lists.memSearch = "" })
			return
		}

		components.List(c, &a.lists.memList, len(memories), func(i int) {
			m := memories[i]
			// 列表只展示 3 行摘要（摘要来自轻量快照），完整正文在编辑弹窗按需读取。
			summary := strings.TrimSpace(m.Preview)
			if summary == "" {
				summary = "（暂无正文）"
			}
			capabilityCardLines(c, m.Title, summary, false, 3, func(c *ui.Context) {
				cardMenuButton(c, func(mn *ui.Menu) {
					if mn.Item("编辑").Chosen() {
						a.openMemEdit(false, m.Title)
					}
					if it := mn.Item("删除").Danger(); it.Chosen() {
						a.askConfirm("删除记忆", "将永久删除「"+m.Title+"」这条记忆，此操作不可撤销。", "删除", func() {
							if err := a.backend.DeleteMemory(m.Title); err != nil {
								a.showNotice("删除失败："+err.Error(), false)
								return
							}
							a.pollSnapshotsAsync()
						})
					}
				})
			})
		}).Grow(1).Gap(space8)
	})
}

// openMemEdit 打开记忆编辑器：新建时字段清空；编辑时从后端拉取既有内容。
// 标题即标识，target 就是被编辑记忆的标题。
// Esc/取消收起不清草稿：重开同一目标且仍有草稿时直接恢复，避免误按丢内容。
func (a *chatApp) openMemEdit(isNew bool, target string) {
	if keep := a.memEdit.title != "" || a.memEdit.body != ""; keep &&
		a.memEdit.isNew == isNew && a.memEdit.target == target {
		if a.memEdit.saving {
			// 保存仍在进行时重新打开：作废旧回调，避免其完成时清空新开的草稿。
			a.memEdit.gen++
			a.memEdit.saving = false
		}
		a.memEdit.open = true
		return
	}
	a.memEdit.gen++
	gen := a.memEdit.gen
	a.memEdit.isNew = isNew
	a.memEdit.target = target
	a.memEdit.title = ""
	a.memEdit.body = ""
	a.memEdit.err = ""
	a.memEdit.saving = false
	if !isNew {
		var loaded backend.MemoryEntry
		var ok bool
		runAsync(a, "ui.memoryLoad", func() {
			loaded, ok = a.backend.GetMemory(target)
		}, func() {
			if a.memEdit.gen != gen || a.memEdit.isNew || a.memEdit.target != target || !ok {
				return
			}
			// 加载窗口内用户已开始输入：不覆盖草稿。
			if a.memEdit.title != "" || a.memEdit.body != "" {
				return
			}
			a.memEdit.title = loaded.Title
			a.memEdit.body = loaded.Body
		})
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
	gen := a.memEdit.gen
	a.memEdit.saving = true
	var err error
	runAsync(a, "ui.memorySave", func() {
		err = a.backend.WriteMemory(title, body)
	}, func() {
		sameGen := a.memEdit.gen == gen
		if sameGen {
			a.memEdit.saving = false
		}
		if err != nil {
			if sameGen && a.memEdit.open {
				a.memEdit.err = "保存失败：" + err.Error()
			} else {
				a.showNotice("保存记忆失败："+err.Error(), false)
			}
			return
		}
		if sameGen && a.memEdit.open {
			a.memEdit.open = false
			a.memEdit.err = ""
			// 任务完成：清空草稿，重开（含新建）时走正常加载而不是恢复旧内容。
			a.memEdit.title, a.memEdit.body = "", ""
		}
		a.pollSnapshotsAsync()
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
		saving:          a.memEdit.saving,
		onSave:          a.saveMemory,
	})
}
