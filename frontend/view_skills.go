// view_skills.go：技能面板 —— 技能列表、开关、搜索与新建/编辑/导入/删除。
package frontend

import (
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend/skill"
)

// skillsView 渲染技能面板：skills/ 目录下全部技能的名称、描述与启用开关，
// 并支持新建 / 编辑 / 删除（经 skillDialog）；顶部搜索框按名称/描述过滤。
func (a *chatApp) skillsView(c *ui.Context) {
	t := c.Theme()

	// 搜索过滤：列表长时快速定位（名称 + 描述，大小写不敏感）
	skills := filterByKey(a.snapshots.skills, a.lists.skillSearch, func(s skill.SkillEntry) string {
		return s.Name + " " + s.Description
	})
	// Key 必须绑定 List 实际渲染的切片（即过滤结果）：
	// 旧实现绑定全量 a.skills，输入搜索词后行数与 Key 序列错位，
	// 行身份与滚动状态张冠李戴。
	a.lists.skillList.Key = func(i int) any { return skills[i].Name }

	ui.Column(c).Fill().Padding(24, 16).Gap(14).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Baseline).Children(func() {
			components.Text(c, "技能").FontSize(20).Bold()
			components.Text(c, fmt.Sprintf("%d 个技能", len(a.snapshots.skills))).
				FontSize(12).TextColor(t.TextMuted)
			ui.Box(c).Grow(1)
			if btn := components.Button(c, "导入压缩包", components.ButtonOutline).Disabled(a.importing); btn.Clicked() {
				a.importSkill()
			}
			if btn := components.Button(c, "新建技能", components.ButtonPrimary); btn.Clicked() {
				a.openSkillEdit(true, "")
			}
		})

		components.TextBox(c, &a.lists.skillSearch, components.TextBoxOptions{}).
			Placeholder("搜索技能（名称 / 描述）").Width(280)

		if len(a.snapshots.skills) == 0 {
			emptyState(c, lucide.BookOpen(), "暂无技能", "", nil)
			return
		}
		if len(skills) == 0 {
			emptyState(c, lucide.BookOpen(), "没有匹配的技能", "", nil)
			return
		}

		components.List(c, &a.lists.skillList, len(skills), func(i int) {
			s := skills[i]
			capabilityCard(c, s.Name, s.Description, !s.Enabled, func(c *ui.Context) {
				if btn := components.Button(c, "编辑", components.ButtonGhost); btn.Clicked() {
					a.openSkillEdit(false, s.Name)
				}
				if btn := components.Button(c, "删除", components.ButtonGhost); btn.Clicked() {
					a.askConfirm("删除技能", "将永久删除「"+s.Name+"」及其 SKILL.md，此操作不可撤销。", "删除", func() {
						if err := a.backend.DeleteSkill(s.Name); err != nil {
							a.showNotice("删除失败："+err.Error(), false)
							return
						}
						a.pollSnapshotsAsync()
					})
				}
				components.Switch(c, a.toggles.skillOn.ptr(s.Name, s.Enabled), "启用 "+s.Name,
					components.SwitchOptions{HideLabel: true, Compact: true})
			})
			a.toggles.skillOn.commit(s.Name, func(on bool) {
				if err := a.backend.SetSkillEnabled(s.Name, on); err != nil {
					a.showNotice("技能开关保存失败："+err.Error(), false)
				}
			})
		}).Grow(1).Gap(8)
	})
}

// openSkillEdit 打开技能编辑器：新建时填入 SKILL.md 模板；编辑时从后端
// 拉取既有完整内容（含 frontmatter）。
// Esc/取消收起不清草稿：重开同一目标且仍有草稿时直接恢复，避免误按丢内容。
func (a *chatApp) openSkillEdit(isNew bool, name string) {
	if keep := a.skillEdit.body != "" && a.skillEdit.body != skillTemplate; keep &&
		a.skillEdit.isNew == isNew && a.skillEdit.name == name {
		a.skillEdit.open = true
		return
	}
	a.skillEdit.isNew = isNew
	a.skillEdit.name = name
	a.skillEdit.body = ""
	a.skillEdit.err = ""
	if isNew {
		a.skillEdit.body = skillTemplate
	} else if a.win == nil {
		if s, ok := a.backend.GetSkill(name); ok {
			a.skillEdit.body = s.Content
		}
	} else {
		// GetSkill 读磁盘，不能阻塞 UI 主线程；回包时确认用户仍停在
		// 同一个编辑目标，避免快速切换后把上一个技能内容写进当前草稿。
		go func() {
			s, ok := a.backend.GetSkill(name)
			a.win.Update(func() {
				if a.skillEdit.isNew || a.skillEdit.name != name {
					return
				}
				if ok {
					a.skillEdit.body = s.Content
				}
			})
		}()
	}
	a.skillEdit.open = true
}

// skillTemplate 是新建技能时的编辑器初始内容：frontmatter 骨架。
const skillTemplate = "---\nname: my-skill\ndescription: 一句话说明这个技能做什么\n---\n\n# 指令\n\n在这里写技能的详细指令（markdown）。"

// saveSkill 提交技能编辑：直接把完整内容交给后端校验落盘，
// 撞名/校验错误就地展示；改名（内容里的 name 与原技能名不同）由
// 后端先写新目录再删旧目录完成。
func (a *chatApp) saveSkill() {
	if a.skillEdit.saving {
		return
	}
	srcName := ""
	if !a.skillEdit.isNew {
		srcName = a.skillEdit.name
	}
	body := a.skillEdit.body
	apply := func(err error) {
		a.skillEdit.saving = false
		if err != nil {
			a.skillEdit.err = err.Error()
			return
		}
		a.skillEdit.open = false
		a.skillEdit.err = ""
		// 任务完成：清空草稿，重开（含新建）时走正常加载而不是恢复旧内容
		a.skillEdit.body = ""
		a.pollSnapshotsAsync()
	}
	a.skillEdit.saving = true
	if a.win == nil {
		apply(a.backend.WriteSkill(srcName, body))
		return
	}
	go func() {
		err := a.backend.WriteSkill(srcName, body)
		a.win.Update(func() { apply(err) })
	}()
}

// importSkill 打开系统文件选择框挑 zip，交给后端校验导入；
// 文件对话框与解包都可能阻塞，放后台执行，结果经全局提示回执。
func (a *chatApp) importSkill() {
	if a.importing {
		return
	}
	a.importing = true
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:   "导入技能压缩包",
			Filters: []mygo.FileFilter{{Name: "Zip 压缩包", Extensions: []string{"zip"}}},
		})
		var notice string
		var ok bool
		switch {
		case err != nil:
			notice = "打开文件选择框失败：" + err.Error()
		case len(paths) == 0:
			// 用户取消：不打扰
		default:
			name, err := a.backend.ImportSkillZip(paths[0])
			if err != nil {
				notice = "导入失败：" + err.Error()
			} else {
				notice = "已导入技能：" + name
				ok = true
			}
		}
		a.win.Update(func() {
			a.importing = false
			if notice != "" {
				a.showNotice(notice, ok)
			}
			if ok {
				a.pollSnapshotsAsync()
			}
		})
	}()
}

// skillDialog 渲染技能新建/编辑浮层（共用 formDialog）：
// 单编辑框填完整 SKILL.md，校验交给后端。
func (a *chatApp) skillDialog(c *ui.Context) {
	if !a.skillEdit.open {
		return
	}
	title := "新建技能"
	if !a.skillEdit.isNew {
		title = "编辑技能"
	}
	a.formDialog(c, formDialogOptions{
		open:            &a.skillEdit.open,
		title:           title,
		renderFields:    func(c *ui.Context) {},
		body:            &a.skillEdit.body,
		bodyLabel:       "SKILL.md",
		bodyPlaceholder: "---\nname: my-skill\ndescription: ...\n---\n\n正文（markdown）",
		errMsg:          a.skillEdit.err,
		onSave:          a.saveSkill,
	})
}
