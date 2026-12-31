package frontend

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// commandsView 渲染用户自定义指令面板（「指令」页）：支持新建/编辑/删除，
// 输入框以 / 开头时展示自定义斜杠指令建议。列表虚拟化并按指令名绑定稳定 Key。
func (a *chatApp) commandsView(c *ui.Context) {
	t := c.Theme()
	cmds := a.snapshots.userCommands
	widePageLayout(c, func() {
		pageHeader(c, trText("指令"), fmt.Sprintf(trText("%d 条自定义指令"), len(cmds)), func() {
			if btn := components.Button(c, trText("新建指令"), components.ButtonPrimary); btn.Clicked() {
				a.openCommandEdit(true, "")
			}
		})
		components.Text(c, trText("在输入框输入 /指令名 触发；支持 $ARGUMENTS、$1..$N 占位符与 frontmatter 的 description / argument-hint。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		if len(cmds) == 0 {
			emptyState(c, lucide.Command(), trText("暂无自定义指令"), trText("新建一条 /指令，把常用提示词固定下来。"),
				trText("新建指令"), func() { a.openCommandEdit(true, "") })
			return
		}
		a.lists.commandList.Key = func(i int) any { return cmds[i].Name }
		components.List(c, &a.lists.commandList, len(cmds), func(i int) {
			cmd := cmds[i]
			desc := cmd.Description
			if cmd.ArgumentHint != "" {
				if desc != "" {
					desc += "\n"
				}
				desc += trText("参数提示：") + cmd.ArgumentHint
			}
			capabilityCard(c, "/"+cmd.Name, desc, false, func(c *ui.Context) {
				cardMenuButton(c, func(m *ui.Menu) {
					if m.Item(trText("编辑")).Chosen() {
						a.openCommandEdit(false, cmd.Name)
					}
					if it := m.Item(trText("删除")).Danger(); it.Chosen() {
						a.askConfirm(trText("删除指令"), trText("将永久删除 /")+cmd.Name+trText("，此操作不可撤销。"), trText("删除"), func() {
							if err := a.backend.DeleteUserCommand(cmd.Name); err != nil {
								a.showNotice(trText("删除失败：")+trErr(err), false)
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

const commandTemplate = "---\nname: my-command\ndescription: 一句话说明这条指令做什么\nargument-hint: \"[参数]\"\n---\n\n请处理以下内容：$ARGUMENTS"

func (a *chatApp) openCommandEdit(isNew bool, name string) {
	if a.rejectOtherOrdinaryDialog(dialogCommand) {
		return
	}
	if keep := !a.commandEdit.loadFailed && (a.commandEdit.loading || (a.commandEdit.body != "" && a.commandEdit.body != commandTemplate && a.commandEdit.body != trText(commandTemplate))); keep &&
		a.commandEdit.isNew == isNew && a.commandEdit.name == name {
		if a.commandEdit.saving {
			a.commandEdit.gen.invalidate()
			a.commandEdit.saving = false
		}
		a.commandEdit.open = true
		return
	}
	oldGen := a.commandEdit.gen
	gen := oldGen.next()
	a.commandEdit = skillEditState{open: true, isNew: isNew, name: name, gen: oldGen}
	if isNew {
		a.commandEdit.body = trText(commandTemplate)
		return
	}
	a.commandEdit.loading = true
	var loaded backend.UserCommand
	var ok bool
	runAsync(a, "ui.commandLoad", func() {
		loaded, ok = a.backend.GetUserCommand(name)
	}, func() {
		if !a.commandEdit.gen.current(gen) || a.commandEdit.isNew || a.commandEdit.name != name {
			return
		}
		a.commandEdit.loading = false
		if !ok {
			a.commandEdit.loadFailed = true
			a.commandEdit.err = trText("读取指令失败：指令不存在或无法读取")
			return
		}
		if a.commandEdit.body == "" {
			a.commandEdit.body = loaded.Content
		}
	})
}

func (a *chatApp) saveCommand() {
	if a.commandEdit.saving || a.commandEdit.loading || a.commandEdit.loadFailed {
		return
	}
	srcName := ""
	if !a.commandEdit.isNew {
		srcName = a.commandEdit.name
	}
	body := a.commandEdit.body
	gen := a.commandEdit.gen.value()
	a.commandEdit.saving = true
	var err error
	runAsync(a, "ui.commandSave", func() {
		err = a.backend.SaveUserCommand(srcName, body)
	}, func() {
		sameGen := a.commandEdit.gen.current(gen)
		if sameGen {
			a.commandEdit.saving = false
		}
		if err != nil {
			if sameGen && a.commandEdit.open {
				a.commandEdit.err = trText("保存失败：") + trErr(err)
			} else {
				a.showNotice(trText("保存指令失败：")+trErr(err), false)
			}
			return
		}
		if sameGen && a.commandEdit.open {
			a.commandEdit.open = false
			a.commandEdit.err = ""
			a.commandEdit.body = ""
		}
		a.showNotice(trText("指令已保存"), true)
		a.pollSnapshotsAsync()
	})
}

func (a *chatApp) commandDialog(c *ui.Context) {
	if !a.commandEdit.open {
		return
	}
	title := trText("新建指令")
	if !a.commandEdit.isNew {
		title = trText("编辑指令")
	}
	bodyPlaceholder := trText("---\nname: my-command\ndescription: ...\n---\n\n提示词正文")
	if a.commandEdit.loading {
		bodyPlaceholder = trText("正在加载指令文件…")
	}
	a.formDialog(c, formDialogOptions{
		open:            &a.commandEdit.open,
		title:           title,
		body:            &a.commandEdit.body,
		bodyLabel:       trText("指令文件（Markdown + frontmatter）"),
		bodyPlaceholder: bodyPlaceholder,
		errMsg:          a.commandEdit.err,
		saving:          a.commandEdit.saving,
		saveDisabled:    a.commandEdit.loading || a.commandEdit.loadFailed,
		onSave:          a.saveCommand,
	})
}
