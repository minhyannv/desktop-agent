package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// skillsView 渲染技能面板：skills/ 目录下全部技能的名称、描述与启用开关，
// 并支持新建 / 编辑 / 删除（经 skillDialog）；顶部搜索框按名称/描述过滤。
func (a *chatApp) skillsView(c *ui.Context) {
	// 搜索过滤：列表长时快速定位（名称 + 描述，大小写不敏感）。
	skills := filterByKey(a.snapshots.skills, a.lists.skillSearch, func(s backend.SkillEntry) string {
		return s.Name + " " + s.Description
	})
	// Key 绑定 List 实际渲染的切片（过滤结果），保证行身份与滚动状态对应。
	a.lists.skillList.Key = func(i int) any { return skills[i].Name }

	widePageLayout(c, func() {
		pageHeader(c, trText("技能"), fmt.Sprintf(trText("%d 个技能"), len(a.snapshots.skills)), func() {
			if btn := components.Button(c, trText("导入压缩包"), components.ButtonOutline).Disabled(a.importing); btn.Clicked() {
				a.importSkill()
			}
			if btn := components.Button(c, trText("新建技能"), components.ButtonPrimary); btn.Clicked() {
				a.openSkillEdit(true, "")
			}
		})

		listSearch(c, &a.lists.skillSearch, trText("搜索名称 / 描述"))

		if len(a.snapshots.skills) == 0 {
			emptyState(c, lucide.BookOpen(), trText("暂无技能"), trText("在 skills 目录放置，或导入 / 新建技能。"),
				trText("新建技能"), func() { a.openSkillEdit(true, "") })
			return
		}
		if len(skills) == 0 {
			emptyState(c, lucide.BookOpen(), trText("没有匹配的技能"), trText("换个关键词试试。"),
				trText("清空搜索"), func() { a.lists.skillSearch = "" })
			return
		}

		scrollList(c, &a.lists.skillList, len(skills), func(i int) {
			s := skills[i]
			capabilityCard(c, s.Name, s.Description, !s.Enabled, func(c *ui.Context) {
				appSwitch(c, a.toggles.skillOn.ptr(s.Name, s.Enabled), trText("启用 ")+s.Name, a.toggles.skillOn.isPending(s.Name), func(on bool) {
					a.saveBoolToggle(&a.toggles.skillOn, s.Name, on, &a.domains.skills, func() error {
						return a.backend.SetSkillEnabled(s.Name, on)
					}, trText("技能开关保存失败"))
				})
				// 只读来源（内置 / 插件）不提供编辑、删除入口，并标明来源。
				if s.ReadOnly {
					if s.Source == "builtin" {
						components.Badge(c, trText("内置"), components.BadgeOptions{Tone: components.BadgeNeutral})
					} else if owner, ok := strings.CutPrefix(s.Source, "plugin:"); ok && owner != "" {
						components.Badge(c, trText("插件 · ")+owner, components.BadgeOptions{Tone: components.BadgeNeutral})
					}
					return
				}
				cardMenuButton(c, func(m *ui.Menu) {
					if m.Item(trText("编辑")).Chosen() {
						a.openSkillEdit(false, s.Name)
					}
					if it := m.Item(trText("删除")).Danger(); it.Chosen() {
						a.askConfirm(trText("删除技能"), trText("将永久删除「")+s.Name+trText("」及其 SKILL.md，此操作不可撤销。"), trText("删除"), func() {
							if err := a.backend.DeleteSkill(s.Name); err != nil {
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

// openSkillEdit 打开技能编辑器：新建时填入 SKILL.md 模板；编辑时从后端
// 拉取既有完整内容（含 frontmatter）。
// Esc/取消收起不清草稿：重开同一目标且仍有草稿时直接恢复，避免误按丢内容。
func (a *chatApp) openSkillEdit(isNew bool, name string) {
	if a.rejectOtherOrdinaryDialog(dialogSkill) {
		return
	}
	// 正文非空或正在加载中的草稿才恢复；新建空草稿（占位模板未落正文）按正常新建重新初始化。
	if keep := !a.skillEdit.loadFailed && (a.skillEdit.loading || a.skillEdit.body != ""); keep &&
		a.skillEdit.isNew == isNew && a.skillEdit.name == name {
		if a.skillEdit.saving {
			// 保存仍在进行时重新打开：作废旧回调，避免其完成时清空新输入的草稿。
			a.skillEdit.gen.invalidate()
			a.skillEdit.saving = false
		}
		a.skillEdit.open = true
		return
	}
	gen := a.skillEdit.gen.next()
	a.skillEdit.isNew = isNew
	a.skillEdit.name = name
	a.skillEdit.body = ""
	a.skillEdit.err = ""
	a.skillEdit.loading = false
	a.skillEdit.loadFailed = false
	a.skillEdit.saving = false
	if isNew {
		// 新建不预填正文：模板只作为灰色占位提示，用户开始输入后即替换（与人格/记忆一致）。
		a.skillEdit.body = ""
	} else {
		// GetSkill 读磁盘，不能阻塞 UI 主线程；加载期间展示加载态并禁用保存。
		a.skillEdit.loading = true
		var loaded backend.Skill
		var ok bool
		runAsync(a, "ui.skillLoad", func() {
			loaded, ok = a.backend.GetSkill(name)
		}, func() {
			if !a.skillEdit.gen.current(gen) || a.skillEdit.isNew || a.skillEdit.name != name {
				return
			}
			a.skillEdit.loading = false
			if !ok {
				a.skillEdit.loadFailed = true
				a.skillEdit.err = trText("读取技能失败：技能不存在或无法读取")
				return
			}
			// 加载窗口内用户已开始输入：不覆盖草稿。
			if a.skillEdit.body == "" {
				a.skillEdit.body = loaded.Content
			}
		})
	}
	a.skillEdit.open = true
}

// skillTemplate 是新建技能时的编辑器初始内容：frontmatter 骨架。
const skillTemplate = "---\nname: my-skill\ndescription: 一句话说明这个技能做什么\n---\n\n# 指令\n\n在这里写技能的详细指令（markdown）。"

// saveSkill 提交技能编辑：直接把完整内容交给后端校验落盘，
// 撞名/校验错误就地展示；改名（内容里的 name 与原技能名不同）由
// 后端先写新目录再删旧目录完成。
func (a *chatApp) saveSkill() {
	if a.skillEdit.saving || a.skillEdit.loading || a.skillEdit.loadFailed {
		return
	}
	srcName := ""
	if !a.skillEdit.isNew {
		srcName = a.skillEdit.name
	}
	body := a.skillEdit.body
	if strings.TrimSpace(body) == "" {
		a.skillEdit.err = trText("请填写 SKILL.md 内容：需要包含 name 与 description 的 frontmatter")
		return
	}
	gen := a.skillEdit.gen.value()
	a.skillEdit.saving = true
	var err error
	runAsync(a, "ui.skillSave", func() {
		err = a.backend.WriteSkill(srcName, body)
	}, func() {
		sameGen := a.skillEdit.gen.current(gen)
		if sameGen {
			a.skillEdit.saving = false
		}
		if err != nil {
			if sameGen && a.skillEdit.open {
				a.skillEdit.err = trErr(err)
			} else {
				a.showNotice(trText("保存技能失败：")+trErr(err), false)
			}
			return
		}
		if sameGen && a.skillEdit.open {
			a.skillEdit.open = false
			a.skillEdit.err = ""
			// 任务完成：清空草稿，重开（含新建）时走正常加载而不是恢复旧内容。
			a.skillEdit.body = ""
		}
		a.pollSnapshotsAsync()
	})
}

// importSkill 打开系统文件选择框挑 zip，交给后端校验导入；
// 文件对话框与解包都可能阻塞，放后台执行，结果经全局提示回执。
func (a *chatApp) importSkill() {
	if a.importing {
		return
	}
	a.importing = true
	chooseOpenPathAsync(a, "ui.skillImport", mygo.OpenDialogOptions{
		Title:   trText("导入技能压缩包"),
		Filters: []mygo.FileFilter{{Name: trText("Zip 压缩包"), Extensions: []string{"zip"}}},
	}, func(path string, err error) {
		if err != nil {
			a.importing = false
			a.showNotice(trText("打开文件选择框失败：")+trErr(err), false)
			return
		}
		if path == "" {
			a.importing = false
			return // 用户取消：不打扰
		}
		var name string
		var importErr error
		runAsync(a, "ui.skillImport", func() {
			name, importErr = a.backend.ImportSkillZip(path)
		}, func() {
			a.importing = false
			if importErr != nil {
				a.showNotice(trText("导入失败：")+trErr(importErr), false)
				return
			}
			a.showNotice(trText("已导入技能：")+name, true)
			a.pollSnapshotsAsync()
		})
	})
}

// skillDialog 渲染技能新建/编辑浮层（共用 formDialog）：
// 单编辑框填完整 SKILL.md，校验交给后端。
func (a *chatApp) skillDialog(c *ui.Context) {
	if !a.skillEdit.open {
		return
	}
	title := trText("新建技能")
	if !a.skillEdit.isNew {
		title = trText("编辑技能")
	}
	bodyPlaceholder := trText(skillTemplate)
	if !a.skillEdit.isNew {
		bodyPlaceholder = trText("---\nname: my-skill\ndescription: ...\n---\n\n正文（markdown）")
	}
	if a.skillEdit.loading {
		bodyPlaceholder = trText("正在加载技能内容…")
	}
	a.formDialog(c, formDialogOptions{
		open:            &a.skillEdit.open,
		title:           title,
		body:            &a.skillEdit.body,
		bodyLabel:       "SKILL.md",
		bodyRequired:    true,
		bodyPlaceholder: bodyPlaceholder,
		errMsg:          a.skillEdit.err,
		saving:          a.skillEdit.saving,
		saveDisabled:    a.skillEdit.loading || a.skillEdit.loadFailed,
		onSave:          a.saveSkill,
	})
}
