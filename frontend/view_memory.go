package frontend

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// memoryView 渲染记忆面板：全部跨会话记忆的列表，
// 并支持查看 / 编辑 / 删除（经 memDialog）；顶部搜索框按标题或正文全文搜索。
func (a *chatApp) memoryView(c *ui.Context) {
	t := c.Theme()
	q := strings.TrimSpace(a.lists.memSearch)
	memories := a.snapshots.memories
	searchReady := q != "" && a.memSearch.done && a.memSearch.query == q
	if searchReady {
		memories = a.memSearch.hits
	}
	// Key 绑定当前列表（过滤/搜索结果），标题即标识，直接作列表 Key。
	a.lists.memList.Key = func(i int) any { return memories[i].Title }

	countLabel := fmt.Sprintf("%d 条记忆", len(a.snapshots.memories))
	if searchReady {
		countLabel = fmt.Sprintf("%d 条匹配", len(memories))
	}
	pageLayout(c, func() {
		pageHeader(c, "记忆", countLabel, func() {
			if btn := components.Button(c, "新建记忆", components.ButtonPrimary); btn.Clicked() {
				a.openMemEdit(true, "")
			}
		})
		// 记忆总开关关闭时顶部提示当前状态与恢复入口。
		if !a.snapshots.memoryEnabled {
			ui.Box(c).FillWidth().Padding(space10, space12).Radius(cardRadius).
				Background(t.Surface).Border(1, t.Warning).Children(func() {
				components.Text(c, "记忆功能已关闭").FontSize(fontSmall).Bold().TextColor(t.Warning)
				components.Text(c, "自动注入与记忆读写工具均已停用；可在「设置 → 审批与安全」中重新启用。").
					FontSize(fontCaption).TextColor(t.TextMuted)
			})
		}

		listSearchOnChange(c, &a.lists.memSearch, "搜索标题或正文", func() {
			a.ensureMemorySearch(strings.TrimSpace(a.lists.memSearch))
		})

		if q != "" && !searchReady {
			components.Text(c, "搜索中…").FontSize(fontCaption).TextColor(t.TextMuted)
			return
		}
		if len(memories) == 0 {
			if q != "" {
				emptyState(c, lucide.Brain(), "没有匹配的记忆", "换个关键词试试，或清空搜索。",
					"清空搜索", func() {
						a.lists.memSearch = ""
						a.ensureMemorySearch("")
					})
			} else {
				emptyState(c, lucide.Brain(), "暂无记忆", "保存长期偏好或约定，随时可编辑。",
					"新建记忆", func() { a.openMemEdit(true, "") })
			}
			return
		}

		components.List(c, &a.lists.memList, len(memories), func(i int) {
			a.memoryCard(c, memories[i])
		}).Grow(1).Gap(space8)
	})
}

// memoryCard 渲染一条记忆卡片：标题 + 更新时间 + 3 行摘要，菜单含编辑/删除。
func (a *chatApp) memoryCard(c *ui.Context, m backend.MemorySummary) {
	t := c.Theme()
	summary := strings.TrimSpace(m.Preview)
	if summary == "" {
		summary = "（暂无正文）"
	}
	ui.Box(c).Padding(cardPadY, cardPadX).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space4).Children(func() {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, m.Title).FontSize(fontSmall).Bold().Grow(1).MinWidth(0)
			if m.UpdatedAt > 0 {
				components.Text(c, fmtRelative(time.Unix(m.UpdatedAt, 0))).
					FontSize(fontCaption).TextColor(t.TextMuted)
			}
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
						a.refreshMemorySearchAfterMutation()
						a.pollSnapshotsAsync()
					})
				}
			})
		})
		components.Text(c, summary).FontSize(fontCaption).TextColor(t.TextMuted).
			Selectable().MaxLines(3).Ellipsis("…")
	})
}

// ensureMemorySearch 在搜索词变化时异步执行全文搜索（窗口未就绪时同步）。
// 结果带关键词与序号校验，过期回包直接丢弃。
func (a *chatApp) ensureMemorySearch(q string) {
	if q == a.memSearch.query {
		return
	}
	a.memSearch.query = q
	a.memSearch.done = false
	a.memSearch.seq++
	seq := a.memSearch.seq
	if q == "" {
		a.memSearch.hits = nil
		a.memSearch.done = true
		return
	}
	var hits []backend.MemorySummary
	runAsync(a, "ui.memorySearch", func() {
		hits = a.backend.SearchMemories(q)
	}, func() {
		if a.memSearch.seq != seq || a.memSearch.query != q {
			return
		}
		a.memSearch.hits = hits
		a.memSearch.done = true
	})
}

// resetMemorySearch 作废进行中的搜索结果，让下一次搜索按当前搜索词重新查询。
func (a *chatApp) resetMemorySearch() {
	a.memSearch.query = ""
	a.memSearch.hits = nil
	a.memSearch.done = false
	a.memSearch.seq++
}

// refreshMemorySearchAfterMutation 在记忆增删改后作废旧结果，并在搜索框仍有
// 关键词时立即重跑一次搜索（搜索由输入回调/动作触发，不在视图渲染里启动）。
func (a *chatApp) refreshMemorySearchAfterMutation() {
	a.resetMemorySearch()
	if q := strings.TrimSpace(a.lists.memSearch); q != "" {
		a.ensureMemorySearch(q)
	}
}

// openMemEdit 打开记忆编辑器：新建时字段清空；编辑时从后端拉取既有内容。
// 标题即标识，target 就是被编辑记忆的标题。
// Esc/取消收起不清草稿：重开同一目标且仍有草稿时直接恢复，避免误按丢内容。
func (a *chatApp) openMemEdit(isNew bool, target string) {
	if a.rejectOtherOrdinaryDialog("memory") {
		return
	}
	if keep := (a.memEdit.title != "" || a.memEdit.body != "") && !a.memEdit.loadFailed; keep &&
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
	a.memEdit.loading = false
	a.memEdit.loadFailed = false
	a.memEdit.saving = false
	if !isNew {
		// 标题即标识：先填入唯一确定的标题，读取正文期间 UI 不会出现空白只读标题。
		a.memEdit.title = target
		a.memEdit.loading = true
		var loaded backend.MemoryEntry
		var ok bool
		runAsync(a, "ui.memoryLoad", func() {
			loaded, ok = a.backend.GetMemory(target)
		}, func() {
			if a.memEdit.gen != gen || a.memEdit.isNew || a.memEdit.target != target {
				return
			}
			a.memEdit.loading = false
			if !ok {
				a.memEdit.loadFailed = true
				a.memEdit.err = "读取记忆失败：记忆不存在或无法读取"
				return
			}
			if a.memEdit.title == "" {
				a.memEdit.title = loaded.Title
			}
			// 加载窗口内用户已开始输入正文：保留草稿，不覆盖。
			if a.memEdit.body == "" {
				a.memEdit.body = loaded.Body
			}
		})
	}
	a.memEdit.open = true
}

// saveMemory 提交记忆编辑：校验标题，新建/覆盖均经后端写盘并重建索引。
func (a *chatApp) saveMemory() {
	if a.memEdit.saving || a.memEdit.loading || a.memEdit.loadFailed {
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
		a.refreshMemorySearchAfterMutation()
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
	bodyPlaceholder := "记忆正文（markdown）"
	if a.memEdit.loading {
		bodyPlaceholder = "正在加载记忆正文…"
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
		bodyPlaceholder: bodyPlaceholder,
		errMsg:          a.memEdit.err,
		saving:          a.memEdit.saving,
		saveDisabled:    a.memEdit.loading || a.memEdit.loadFailed,
		onSave:          a.saveMemory,
	})
}
