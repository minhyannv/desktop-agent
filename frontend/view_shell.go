package frontend

// view_shell.go：原生窗口骨架渲染（onevra Sidebar Shell）。
//
// 骨架三层：view 是内容区入口（全局快捷键 + 顶部提示条 + 导航分派 +
// 全局浮层），leftNav 是左侧导航（工作区/能力两组），noticeBar 是
// 内容区顶部的限时提示条。各导航页的渲染在 view_*.go。

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"
	shell "github.com/oneo-me/onevra/source/shells/sidebar"
)

// view 是 Shell 的内容区视图：MyGo 每帧在主线程调用。
// 顶部留出 Shell 浮动标题栏的高度；全局快捷键在此注册。
func (a *chatApp) view(c *ui.Context) {
	// 全局快捷键：Ctrl/Cmd+N 新建会话（自动切回对话页）、Ctrl/Cmd+, 打开设置。
	c.OnShortcut(ui.Cmd, ui.KeyN, func() {
		a.newSessionAction(true)
	})
	c.OnShortcut(ui.Cmd, ui.KeyComma, func() { a.openSettings() })

	ui.Column(c).Fill().Padding(shell.HeaderHeight(c), 0, 0, 0).Children(func() {
		a.noticeBar(c)
		switch a.nav {
		case "cron":
			a.cronView(c)
		case "tools":
			a.toolsView(c)
		case "skills":
			a.skillsView(c)
		case "memory":
			a.memoryView(c)
		default:
			a.chatView(c)
		}
	})
	// 全局浮层在所有导航页之上渲染：权限确认、模型选择题、危险操作确认、技能/记忆编辑与设置弹窗
	a.permissionDialog(c)
	a.userQuestionDialog(c)
	a.confirmDialog(c)
	a.skillDialog(c)
	a.memDialog(c)
	a.settingsDialog(c)
}

// noticeBar 在内容区顶部显示一条限时提示（成功/失败反馈）。
// 无提示或已过期时不占任何空间；清空只在主线程发生。
func (a *chatApp) noticeBar(c *ui.Context) {
	if a.notice.notice == "" {
		return
	}
	if time.Since(a.notice.noticeAt) > a.noticeTTL() {
		a.notice.notice = ""
		return
	}
	t := c.Theme()
	color := t.Danger
	if a.notice.noticeOK {
		color = t.Accent
	}
	ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Box(c).MaxWidth(pageWidth).FillWidth().Padding(10, 14).Radius(10).Background(t.Surface).Border(1, t.Border).Children(func() {
			components.Text(c, a.notice.notice).FontSize(fontCaption).TextColor(color).Selectable()
		})
	})
}

// leftNav 渲染左侧导航（onevra Sidebar）：上部为工作区（对话 / 定时任务）
// 与能力（工具 / 技能 / 记忆）两个分组；设置作为独立顶层入口固定在侧栏底部，
// 与两个分组并列，不再挂在工作区组下。选中项图标与文字变强调色并加粗，
// 悬停显示快捷键提示；任务数以徽标展示；活动即对话流本身，
// 不设独立的活动导航项。
func (a *chatApp) leftNav(c *ui.Context) {
	t := c.Theme()
	// build 构建单个导航项元素；调用方负责 Tooltip 与 OnClick。
	build := func(label string, selected bool, icon *ui.SVG, count int) ui.Element {
		return components.SidebarItemWithContent(c, label, selected,
			func(c *ui.Context, size float32) {
				// 图标随选中态变色：当前页强调色、其余弱化
				color := t.TextMuted
				if selected {
					color = t.Accent
				}
				components.Icon(c, icon).Size(size, size).TextColor(color)
			},
			func(c *ui.Context) ui.Element {
				// 文字随选中态变色加粗，与图标一起标识当前页
				text := components.Text(c, label).SingleLine()
				if selected {
					text.TextColor(t.Accent).Bold()
				}
				return text
			},
			func(c *ui.Context, size float32) {
				if count > 0 {
					components.Badge(c, fmt.Sprint(count), components.BadgeOptions{})
				}
			})
	}
	// item 构建并绑定导航项：点击切换到对应导航页。
	item := func(id, label, tip string, icon *ui.SVG, count int) {
		el := build(label, a.nav == id, icon, count)
		if tip != "" {
			el = el.Tooltip(tip)
		}
		el.OnClick(func() { a.setNav(id) })
	}
	ui.Column(c).Fill().Padding(shell.HeaderHeight(c), 0, 0, 0).
		// 极浅暖灰：侧栏与白色内容区拉开层次
		Background(t.Background.Mix(t.Text, .03)).
		Children(func() {
			// 上部两个分组占满剩余高度，把设置入口推到侧栏底部
			ui.Column(c).FillWidth().Grow(1).Children(func() {
				components.Sidebar(c).Children(func() {
					a.navSection(c, "工作区", func() {
						item("chat", "对话", "Ctrl+N 新建会话", lucide.MessageCircle(), 0)
						item("cron", "定时任务", "", lucide.AlarmClock(), len(a.cron.jobs))
					})
					a.navSection(c, "能力", func() {
						item("tools", "工具", "", lucide.Wrench(), len(a.snapshots.tools))
						item("skills", "技能", "", lucide.BookOpen(), len(a.snapshots.skills))
						item("memory", "记忆", "", lucide.Brain(), len(a.snapshots.memories))
					})
				})
			})
			// 底部：设置作为独立顶层入口，点击打开设置弹窗（不切换导航页）
			components.Sidebar(c).Children(func() {
				el := build("设置", a.settings.open, lucide.Settings(), 0)
				el = el.Tooltip("Ctrl+, 打开设置")
				el.OnClick(func() { a.openSettings() })
			})
		})
}

// navSection 渲染导航分组：小号弱化标签 + 组内条目。
// 不复用组件库 SidebarSection：分组标签字号更小一档（0.75rem），
// 与可点条目拉开视觉层级。
func (a *chatApp) navSection(c *ui.Context, label string, fn func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().MinWidth(0).Gap(t.Space(2)).Children(func() {
		components.Text(c, label).FontSize(t.Rem(.75)).Bold().TextColor(t.TextMuted).
			Padding(t.Space(1), t.Space(2), t.Space(1), t.Space(2))
		fn()
	})
}
