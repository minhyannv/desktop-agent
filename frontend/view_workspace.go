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

// taskListIndent 是工作区下任务行的左缩进：与工作区名称起点对齐，体现从属层级。
// 工作区行左内边距 10 + 折叠箭头 12 + 间距 4 + 文件夹图标 12 + 间距 4 = 42。
const taskListIndent float32 = 42

// workspaceBase 返回目录的末级名称（用于紧凑展示）；根路径保持原样。
func workspaceBase(dir string) string {
	if dir == "" {
		return trText("未选择")
	}
	trimmed := strings.TrimRight(dir, `/\`)
	if trimmed == "" {
		return dir
	}
	if i := strings.LastIndexAny(trimmed, `/\`); i >= 0 {
		if base := trimmed[i+1:]; base != "" {
			return base
		}
	}
	return trimmed
}

// taskSidebar 渲染侧栏任务区：按工作区分组的任务列表。
// 顶部是「工作区」标题与添加工作区的「+」按钮；每个工作区一行（可新建任务/移除），
// 下面列出该工作区的会话及运行/待确认/未读状态；点击会话切换视图，后台任务继续运行不受影响。
func (a *chatApp) taskSidebar(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(space6, t.Space(3), space4, t.Space(3)).Gap(space4).Children(func() {
		// 「工作区」本身作为与全局菜单同款的菜单项（同款内边距、圆角、图标尺寸与文字样式），
		// 点击折叠/展开其下的工作区列表；添加按钮独立放在最右侧。
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			if ui.ButtonBase(c).Key("nav-workspace").Label(trText("工作区")).FillWidth().Grow(1).
				Justify(ui.Start).Padding(t.Space(1.75), t.Space(2)).Gap(t.Space(2)).Radius(t.Radius).
				Background(ui.Color{}).TextColor(t.Text).
				Children(func() {
					components.Icon(c, lucide.Folder()).Size(t.Space(4.5), t.Space(4.5)).TextColor(t.TextMuted)
					components.Text(c, trText("工作区")).SingleLine()
				}).Clicked() {
				a.workspace.collapsed = !a.workspace.collapsed
			}
			if components.IconButton(c, lucide.Plus(), trText("添加工作区"), components.IconButtonCompact).Clicked() {
				if a.rejectOtherOrdinaryDialog(dialogWorkspace) {
					return
				}
				a.pickWorkspace()
			}
		})
		if a.workspace.collapsed {
			return
		}
		if len(a.workspace.list) == 0 {
			components.Text(c, trText("添加文件夹后即可创建任务")).
				FontSize(fontCaption).TextColor(t.TextMuted).Padding(space4, space6)
			return
		}
		ui.Column(c).FillWidth().Gap(space2).Children(func() {
			for _, ws := range a.workspace.list {
				ws := ws
				ui.Column(c).FillWidth().Gap(space1).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(space4).
						Padding(space4, space10, 0, space10).Children(func() {
						collapsed := a.workspace.collapsedTasks[ws.ID]
						name := ws.Name
						if name == "" {
							name = workspaceBase(ws.Path)
						}
						chevron := lucide.ChevronDown
						if collapsed {
							chevron = lucide.ChevronRight
						}
						toggle := ui.ButtonBase(c).Label(name).Expanded(!collapsed).
							Grow(1).MinWidth(0).Justify(ui.Start).AlignItems(ui.Center).
							Gap(space4).Padding(0).Background(ui.Color{}).TextColor(t.TextMuted)
						toggle.Children(func() {
							components.Icon(c, chevron).Size(12, 12).Shrink(0).TextColor(t.TextMuted)
							components.Icon(c, lucide.Folder()).Size(12, 12).Shrink(0).TextColor(t.TextMuted)
							components.Text(c, name).FontSize(fontSmall).Bold().
								TextColor(t.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").
								Tooltip(ws.Path)
						})
						if toggle.Clicked() {
							if a.workspace.collapsedTasks == nil {
								a.workspace.collapsedTasks = map[string]bool{}
							}
							a.workspace.collapsedTasks[ws.ID] = !collapsed
						}
						if components.IconButton(c, lucide.Copy(), trText("复制路径"), components.IconButtonCompact).Clicked() {
							a.copyText(ws.Path, trText("已复制路径"))
						}
						if components.IconButton(c, lucide.FolderOpen(), trText("打开路径"), components.IconButtonCompact).Clicked() {
							a.openWorkspacePath(ws.Path)
						}
						if components.IconButton(c, lucide.Plus(), trText("新建任务"), components.IconButtonCompact).Clicked() {
							a.openNewTaskDialog(ws.ID)
						}
						if components.IconButton(c, lucide.Minus(), trText("移除工作区"), components.IconButtonCompact).Clicked() {
							a.confirmRemoveWorkspace(ws)
						}
					})
					if a.workspace.collapsedTasks[ws.ID] {
						return
					}
					count := 0
					for _, s := range a.session.sessions {
						if s.WorkspaceID != ws.ID {
							continue
						}
						count++
						a.sidebarTaskRowTyped(c, s.ID, s.Worktree != nil, s.Title)
					}
					if count == 0 {
						components.Text(c, trText("暂无任务")).FontSize(fontCaption).
							TextColor(t.TextMuted).Padding(0, space6, space2, taskListIndent)
					}
				})
			}
		})
	})
}

// sidebarTaskRowTyped 渲染一条后台可并行的任务：标题 + 运行/待确认/已完成状态。
func (a *chatApp) sidebarTaskRowTyped(c *ui.Context, id string, worktree bool, title string) {
	t := c.Theme()
	current := id == a.session.sessionID
	var bg ui.Color
	if current {
		bg = t.Accent.Mix(t.Surface, .90)
	}
	display := title
	if display != "" {
		display = trBackendText(display)
	}
	if display == "" {
		display = trText("未命名任务")
	}
	ui.Box(c).Key("sidebar-task-"+id).FillWidth().Padding(space4, space8, space4, taskListIndent).
		Radius(radiusSM).Background(bg).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(space4).MinWidth(0).Children(func() {
			// 只有标题区域负责切换任务；右侧状态与删除按钮独立响应，避免误触切换。
			ui.Box(c).Grow(1).MinWidth(0).OnClick(func() { a.openSessionByID(id) }).Children(func() {
				components.Text(c, display).FontSize(fontSmall).Grow(1).MinWidth(0).
					SingleLine().Ellipsis("…").TextColor(t.Text)
			})
			if n := a.pendingAttention(id); n > 0 {
				components.Badge(c, trText("待确认"), components.BadgeOptions{Tone: components.BadgeWarning})
			} else if a.session.running[id] {
				components.Badge(c, trText("运行中"), components.BadgeOptions{Tone: components.BadgeAccent})
			} else if a.session.unread[id] {
				components.Badge(c, trText("已完成"), components.BadgeOptions{Tone: components.BadgeSuccess})
			} else if worktree {
				components.Badge(c, trText("隔离"), components.BadgeOptions{Tone: components.BadgeNeutral})
			}
			if components.IconButton(c, lucide.Minus(), trText("删除任务"), components.IconButtonCompact).Clicked() {
				a.deleteSessionAction(id, display)
			}
		})
	})
}

// openWorkspacePath 在系统文件管理器中打开工作区目录。
func (a *chatApp) openWorkspacePath(path string) {
	if strings.TrimSpace(path) == "" || a.win == nil {
		return
	}
	if err := mygo.Shell.OpenPath(path); err != nil {
		a.showNotice(trText("打开路径失败：")+trErr(err), false)
	}
}

// openNewTaskDialog 打开新建任务弹窗：实时检测工作区是否为 Git 仓库，
// 新建任务默认共享工作区目录，可按需开启独立 worktree。
func (a *chatApp) openNewTaskDialog(wsID string) {
	ws := a.workspaceByID(wsID)
	if ws == nil {
		a.showNotice(trText("工作区不存在"), false)
		return
	}
	if a.rejectOtherOrdinaryDialog(dialogNewTask) {
		return
	}
	isGit := a.backend.WorkspaceIsGit(wsID)
	ws.IsGit = isGit
	a.workspace.taskWS = wsID
	a.workspace.taskIsolate = false
	a.workspace.taskErr = ""
	a.workspace.taskOpen = true
}

// newTaskDialog 渲染新建任务弹窗：展示工作区信息与 worktree 隔离开关。
func (a *chatApp) newTaskDialog(c *ui.Context) {
	if !a.workspace.taskOpen {
		return
	}
	t := c.Theme()
	ws := a.workspaceByID(a.workspace.taskWS)
	frameDialog(c, &a.workspace.taskOpen, dialogMD, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			var close func()
			if !a.workspace.taskBusy {
				close = func() { a.workspace.taskOpen = false }
			}
			dialogHeader(c, trText("新建任务"), close)
			if ws == nil {
				components.Text(c, trText("工作区不存在或已被移除")).FontSize(fontSmall).TextColor(t.Danger)
			} else {
				components.Text(c, ws.Name).FontSize(fontBody).Bold().TextColor(t.Text)
				components.Text(c, ws.Path).FontSize(fontCaption).TextColor(t.TextMuted).Selectable()
				if ws.IsGit {
					components.Switch(c, &a.workspace.taskIsolate, trText("在独立 worktree 中运行"), components.SwitchOptions{})
					components.Text(c, trText("开启后基于当前 HEAD 创建新分支隔离目录；关闭则共享工作区目录并行执行，可能与其他任务互相影响。")).
						FontSize(fontCaption).TextColor(t.TextMuted)
				} else {
					components.Text(c, trText("该工作区不是 Git 仓库：新任务共享同一目录并行执行，修改可能互相影响。")).
						FontSize(fontCaption).TextColor(t.TextMuted)
				}
			}
			if a.workspace.taskErr != "" {
				components.Text(c, a.workspace.taskErr).FontSize(fontCaption).TextColor(t.Danger).Selectable()
			}
			createLabel := trText("创建")
			if a.workspace.taskBusy {
				createLabel = trText("创建中…")
			}
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, disabled: a.workspace.taskBusy, onClick: func() {
					a.workspace.taskOpen = false
				}},
				dialogAction{label: createLabel, variant: components.ButtonPrimary, disabled: a.workspace.taskBusy || ws == nil, onClick: func() {
					if ws == nil {
						return
					}
					isolate := ws.IsGit && a.workspace.taskIsolate
					a.createSession(ws.ID, isolate)
				}},
			)
		})
	})
}

// pickWorkspace 调起系统文件夹选择框，选中后把文件夹注册为工作区。
func (a *chatApp) pickWorkspace() {
	if a.workspace.busy {
		return
	}
	defaultPath := ""
	if len(a.workspace.list) > 0 {
		defaultPath = a.workspace.list[0].Path
	}
	chooseOpenPathAsync(a, "ui.pickWorkspace", mygo.OpenDialogOptions{
		Title:       trText("选择工作区文件夹"),
		DefaultPath: defaultPath,
		ButtonLabel: trText("选择"),
		Directory:   true,
	}, func(path string, err error) {
		if err != nil {
			a.showNotice(trText("打开文件夹选择框失败：")+trErr(err), false)
			return
		}
		if path == "" {
			return
		}
		a.createWorkspace(path)
	})
}

// createWorkspace 后台注册工作区（检测 Git 仓库可能需要执行命令）。
func (a *chatApp) createWorkspace(dir string) {
	if a.workspace.busy {
		return
	}
	a.workspace.busy = true
	var ws backend.Workspace
	var err error
	runAsync(a, "ui.createWorkspace", func() {
		ws, err = a.backend.CreateWorkspace(dir)
	}, func() {
		a.workspace.busy = false
		if err != nil {
			a.showNotice(trText("添加工作区失败：")+trErr(err), false)
			return
		}
		a.workspace.list = a.backend.Workspaces()
		a.showNotice(trText("已添加工作区：")+ws.Name, true)
		a.pollSnapshotsAsync()
	})
}

// confirmRemoveWorkspace 二次确认后移除工作区（同时删除其下全部任务与 worktree）。
func (a *chatApp) confirmRemoveWorkspace(ws backend.Workspace) {
	if a.workspace.busy {
		return
	}
	a.askConfirm(trText("移除工作区"),
		trText("将移除工作区「")+ws.Name+trText("」并删除其下全部任务记录与 worktree（不会删除磁盘上的项目文件夹）。"),
		trText("移除"), func() {
			a.workspace.busy = true
			var err error
			runAsync(a, "ui.removeWorkspace", func() {
				err = a.backend.RemoveWorkspace(ws.ID)
			}, func() {
				a.workspace.busy = false
				if err != nil {
					a.showNotice(trText("移除工作区失败：")+trErr(err), false)
					return
				}
				for _, s := range a.session.sessions {
					if s.WorkspaceID == ws.ID {
						a.dropSessionView(s.ID)
					}
				}
				a.workspace.list = a.backend.Workspaces()
				a.session.sessions = a.backend.ListSessions()
				delete(a.workspace.collapsedTasks, ws.ID)
				if a.session.sessionID != "" && !a.hasSession(a.session.sessionID) {
					a.draft = ""
					a.pendingFiles = nil
					a.perm.open = false
					a.askUser.open = false
					a.refreshSessions()
				}
				a.showNotice(trText("已移除工作区：")+ws.Name, true)
				a.pollSnapshotsAsync()
			})
		})
}

// openWorktreeDiff 打开当前任务 worktree 相对基准提交的差异弹窗。
func (a *chatApp) openWorktreeDiff(sessionID, branch string) {
	if a.rejectOtherOrdinaryDialog(dialogWorktreeDiff) {
		return
	}
	a.workspace.diffSessionID = sessionID
	a.workspace.diffTitle = branch
	a.workspace.diffText = ""
	a.workspace.diffErr = ""
	a.workspace.diffOpen = true
	var text string
	var err error
	runAsync(a, "ui.worktreeDiff", func() {
		text, err = a.backend.WorktreeDiff(sessionID)
	}, func() {
		if a.workspace.diffSessionID != sessionID {
			return
		}
		if err != nil {
			a.workspace.diffErr = trErr(err)
			return
		}
		a.workspace.diffText = text
	})
}

// worktreeDiffDialog 渲染 worktree 差异弹窗。
func (a *chatApp) worktreeDiffDialog(c *ui.Context) {
	if !a.workspace.diffOpen {
		return
	}
	t := c.Theme()
	frameDialog(c, &a.workspace.diffOpen, dialogLG, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			title := trText("Worktree 差异")
			if a.workspace.diffTitle != "" {
				title += " · " + a.workspace.diffTitle
			}
			dialogHeader(c, title, func() { a.workspace.diffOpen = false })
			if a.workspace.diffErr != "" {
				components.Text(c, a.workspace.diffErr).FontSize(fontCaption).TextColor(t.Danger).Selectable()
			} else {
				body := a.workspace.diffText
				if strings.TrimSpace(body) == "" {
					body = trText("相对于基准提交没有改动。")
				}
				scrollView(c).
					FillWidth().MaxHeight(dialogBodyMaxHeight(c)).Gap(space10).Children(func() {
					components.Text(c, body).FillWidth().FontSize(fontCaption).TextColor(t.Text).Selectable()
				})
			}
		})
	})
}

// mergeWorktreeAction 先预检隔离任务与主工作区状态，再按状态动态确认是否自动提交后合并。
func (a *chatApp) mergeWorktreeAction(sessionID, branch string) {
	if a.workspace.diffBusy {
		return
	}
	a.workspace.diffBusy = true
	var st backend.WorktreeStatus
	var err error
	runAsync(a, "ui.worktreeStatus", func() {
		st, err = a.backend.WorktreeStatus(sessionID)
	}, func() {
		a.workspace.diffBusy = false
		if err != nil {
			a.showNotice(trText("读取合并状态失败：")+trErr(err), false)
			return
		}
		if st.MainDirty {
			a.showNotice(trText("主工作区有未提交改动，请先提交或暂存后再合并"), false)
			return
		}
		if !st.HasChanges {
			a.showNotice(trText("没有可合并的改动"), false)
			return
		}
		target := st.MainBranch
		if target == "" {
			target = trText("当前分支")
		}
		body := trText("将分支「") + branch + trText("」合并回主工作区（") + target + trText("）。")
		action := trText("合并")
		if st.Dirty {
			body += fmt.Sprintf(trText("隔离目录有 %d 个未提交文件，将先自动提交到任务分支再合并。"), st.DirtyFiles)
			action = trText("提交并合并")
		}
		a.askConfirm(trText("合并分支"), body, action, func() {
			a.workspace.diffBusy = true
			var mergeErr error
			runAsync(a, "ui.mergeWorktree", func() {
				mergeErr = a.backend.MergeWorktree(sessionID)
			}, func() {
				a.workspace.diffBusy = false
				if mergeErr != nil {
					a.showNotice(trText("合并失败：")+trErr(mergeErr), false)
					return
				}
				a.showNotice(trText("已合并分支：")+branch, true)
				a.pollSnapshotsAsync()
			})
		})
	})
}
