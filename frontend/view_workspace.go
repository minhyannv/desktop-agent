package frontend

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
)

// workspaceBase 返回工作目录的末级目录名（用于侧栏与最近列表的紧凑展示）；
// 根目录路径保持原样，完整路径通过 Tooltip / 次行展示。
func workspaceBase(dir string) string {
	if dir == "" {
		return "未选择"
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

// workspaceSwitcher 渲染侧栏当前工作目录入口：精简为末级目录名，完整路径放 Tooltip；
// 点击打开切换弹窗。
func (a *chatApp) workspaceSwitcher(c *ui.Context) {
	t := c.Theme()
	cur := a.workspace.current
	label := "未选择"
	if cur != "" {
		label = workspaceBase(cur)
	}
	tip := "切换工作目录"
	if cur != "" {
		tip += "：" + cur
	}
	ui.Column(c).FillWidth().Padding(8, 10, 4, 10).Children(func() {
		ui.Box(c).FillWidth().Padding(10, 12).Radius(10).Background(t.Surface).
			Border(1, t.Border).Tooltip(tip).
			OnClick(func() { a.openWorkspaceDialog() }).Children(func() {
			ui.Row(c).Gap(controlGap).AlignItems(ui.Center).Children(func() {
				components.Icon(c, lucide.FolderOpen()).Size(14, 14).TextColor(t.TextMuted)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					components.Text(c, "工作目录").FontSize(fontCaption).TextColor(t.TextMuted)
					components.Text(c, label).FontSize(fontSmall).SingleLine().
						Ellipsis("…").TextColor(t.Text)
				})
			})
		})
	})
}

// openWorkspaceDialog 打开工作目录切换弹窗，并同步当前目录与最近目录。
func (a *chatApp) openWorkspaceDialog() {
	cfg := a.backend.Config()
	if cfg.WorkDir != "" {
		a.workspace.current = cfg.WorkDir
	}
	a.workspace.recent = append([]string(nil), a.backend.RecentWorkspaces()...)
	a.workspace.seq = a.snapshotSeq.Load()
	a.workspace.err = ""
	a.workspace.open = true
}

// switchWorkspace 提交一次工作目录切换：后台调用后端，成功关闭弹窗、
// 刷新快照并提示；失败就地展示错误并全局提示。
func (a *chatApp) switchWorkspace(dir string) {
	if a.workspace.busy {
		return
	}
	a.workspace.busy = true
	a.workspace.err = ""
	var err error
	runAsync(a, "ui.switchWorkspace", func() {
		err = a.backend.SwitchWorkspace(dir)
	}, func() {
		a.workspace.busy = false
		if err != nil {
			a.workspace.err = err.Error()
			a.showNotice("切换工作目录失败："+err.Error(), false)
			return
		}
		a.workspace.open = false
		a.workspace.err = ""
		cfg := a.backend.Config()
		a.workspace.current = cfg.WorkDir
		a.workspace.recent = append([]string(nil), a.backend.RecentWorkspaces()...)
		a.workspace.seq = a.snapshotSeq.Load()
		a.settings.cfg = nil // 设置页环境信息缓存失效（工作目录行需刷新）
		a.showNotice("已切换工作目录："+cfg.WorkDir, true)
		a.pollSnapshotsAsync()
	})
}

// pickWorkspace 调起系统文件夹选择框，选中后切换为当前工作目录。
// 系统对话框阻塞，放后台执行；默认路径在主线程先取值再传入，避免跨线程读状态。
func (a *chatApp) pickWorkspace() {
	if a.workspace.busy {
		return
	}
	defaultPath := a.workspace.current
	var chosen string
	var err error
	runAsync(a, "ui.pickWorkspace", func() {
		paths, derr := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:       "选择工作目录",
			DefaultPath: defaultPath,
			ButtonLabel: "选择",
			Directory:   true,
		})
		if derr != nil {
			err = derr
			return
		}
		if len(paths) > 0 {
			chosen = paths[0]
		}
	}, func() {
		if err != nil {
			a.workspace.err = "打开文件夹选择框失败：" + err.Error()
			a.showNotice("打开文件夹选择框失败："+err.Error(), false)
			return
		}
		if chosen == "" {
			return
		}
		a.switchWorkspace(chosen)
	})
}

// workspaceDialog 渲染工作目录切换弹窗：当前路径 + 选择文件夹 + 最近目录。
// 弹窗打开期间后端回合/任务运行中切换会返回错误并在就地展示。
func (a *chatApp) workspaceDialog(c *ui.Context) {
	if !a.workspace.open {
		return
	}
	t := c.Theme()
	cur := a.workspace.current
	if cur == "" {
		cur = "未选择"
	}
	frameDialog(c, &a.workspace.open, 540, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, "切换工作目录", func() { a.workspace.open = false })
			components.Text(c, "只改变文件工具根目录、bash 当前目录与越界审批边界；会话、记忆、技能与定时任务保持全局共享。").
				FontSize(fontCaption).TextColor(t.TextMuted)

			ui.Column(c).FillWidth().Gap(6).Children(func() {
				components.Text(c, "当前目录").FontSize(fontCaption).TextColor(t.TextMuted)
				ui.Box(c).FillWidth().Padding(10, 12).Radius(8).Background(t.Surface).
					Border(1, t.Border).Children(func() {
					components.Text(c, cur).FontSize(fontSmall).Selectable().TextColor(t.Text)
				})
			})

			ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
				label := "选择文件夹…"
				if a.workspace.busy {
					label = "切换中…"
				}
				if btn := components.Button(c, label, components.ButtonPrimary).
					Disabled(a.workspace.busy); btn.Clicked() {
					a.pickWorkspace()
				}
				components.Text(c, "目录必须存在；数据目录及其内部不可选。").
					FontSize(fontCaption).TextColor(t.TextMuted).Grow(1).MinWidth(0)
			})

			if len(a.workspace.recent) > 0 {
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					components.Text(c, "最近使用").FontSize(fontCaption).TextColor(t.TextMuted)
					// 最近目录改两行展示（末级目录名 + 完整路径），并限制高度可滚动，
					// 避免历史很多时把弹窗底部按钮挤出屏幕。
					components.ScrollView(c, components.ScrollViewOptions{}).
						FillWidth().MaxHeight(220).Gap(6).Children(func() {
						for _, dir := range a.workspace.recent {
							dir := dir
							ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
								Background(t.Background.Mix(t.Text, .04)).Border(1, t.Border).
								Disabled(a.workspace.busy).
								OnClick(func() { a.switchWorkspace(dir) }).Children(func() {
								ui.Row(c).Gap(controlGap).AlignItems(ui.Center).Children(func() {
									components.Icon(c, lucide.Folder()).Size(14, 14).TextColor(t.TextMuted)
									ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
										components.Text(c, workspaceBase(dir)).FontSize(fontSmall).
											SingleLine().Ellipsis("…").TextColor(t.Text)
										components.Text(c, dir).FontSize(fontCaption).
											SingleLine().Ellipsis("…").TextColor(t.TextMuted)
									})
								})
							})
						}
					})
				})
			}

			if a.workspace.err != "" {
				components.Text(c, a.workspace.err).FontSize(fontCaption).
					TextColor(t.Danger).Selectable()
			}
		})
	})
}
