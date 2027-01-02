package frontend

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
	// 全局快捷键：Ctrl/Cmd+N 新建对话（自动切回对话页）、Ctrl/Cmd+, 打开设置。
	c.OnShortcut(ui.Cmd, ui.KeyN, func() {
		a.newSessionAction()
	})
	c.OnShortcut(ui.Cmd, ui.KeyComma, func() { a.openSettings() })

	ui.Column(c).Fill().Padding(shell.HeaderHeight(c), 0, 0, 0).Children(func() {
		switch a.nav {
		case "cron":
			a.cronView(c)
		case "tools":
			a.toolsView(c)
		case "skills":
			a.skillsView(c)
		case "subagents":
			a.subagentsView(c)
		case "plugins":
			a.pluginsView(c)
		case "soul":
			a.soulView(c)
		case "memory":
			a.memoryView(c)
		case "commands":
			a.commandsView(c)
		default:
			a.chatView(c)
		}
	})
	// 普通弹窗在阻断式弹窗期间也保持挂载（在底层保留滚动位置、焦点与草稿），
	// 阻断弹窗最后渲染并压在上方，接管 Esc 与点击结算。
	a.renderOrdinaryDialogs(c)
	// 阻断式弹窗最后渲染，保证永远在最上层：它们会阻塞回合 goroutine，
	// 被设置等弹窗盖住会让用户看不到请求、回合卡死。
	a.permissionDialog(c)
	a.userQuestionDialog(c)
	a.confirmDialog(c)
	// 全局提示放进 overlay 层并在所有弹窗之后构建：弹窗本身也走 overlay，
	// 普通内容层的提示会被弹窗遮罩压暗，即使调用顺序在后也无效。
	ui.Overlay(c, func() { a.noticeToast(c) })
}

// blockingModalOpen 报告是否存在必须立即处理的阻断式弹窗（权限确认、
// 模型提问、危险操作确认）。这类弹窗独占最上层，拦截全局新建/打开设置等动作。
func (a *chatApp) blockingModalOpen() bool {
	id := a.session.sessionID
	return a.permPending[id] != nil || a.askPending[id] != nil || a.confirm.pending != nil
}

// noticeToast 以悬浮 Toast 展示限时提示（成功/失败反馈）。外层容器穿透点击，
// 提示本体可点击关闭；无提示或已过期时不渲染。清空只在主线程发生。
func (a *chatApp) noticeToast(c *ui.Context) {
	if a.notice.notice == "" {
		return
	}
	if time.Since(a.notice.noticeAt) > a.noticeTTL() {
		a.notice.notice = ""
		return
	}
	t := c.Theme()
	icon, color := lucide.CircleAlert(), t.Danger
	if a.notice.noticeOK {
		icon, color = lucide.CircleCheck(), t.Success
	}
	ui.Box(c).Key("notice-toast-layer").Absolute().Left(0).Right(0).Bottom(24).
		AlignItems(ui.Center).Padding(0, space16).PassThrough().Children(func() {
		ui.Row(c).Key("notice-toast").MaxWidth(560).Gap(controlGap).AlignItems(ui.Center).
			Padding(space10, space14).Radius(radiusMD).Background(t.Surface).Border(1, t.Border).
			Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16)).
			OnClick(func() { a.notice.notice = "" }).Children(func() {
			components.Icon(c, icon).Size(16, 16).Shrink(0).TextColor(color)
			// 提示是临时反馈，不提供选中：Selectable 文本会吃掉点击，导致整行关闭失效。
			components.Text(c, a.notice.notice).FontSize(fontSmall).TextColor(color).
				Grow(1).MinWidth(0).OnClick(func() { a.notice.notice = "" })
		})
	})
}

// leftNav 是单列侧边栏：工作区/任务列表放在最上方（最常用），下方分隔线后用全局功能入口
// （定时任务、工具、技能、插件、子代理、人格、记忆、指令）。任务即会话，不再有独立的「对话」菜单。
// 中间内容区整体可滚动，工作区或任务很多时出现滚动条；设置固定在底部，不参与页面选中态。
// 徽标只展示有意义的数字：运行中的定时任务数；配置项不展示数量。
func (a *chatApp) leftNav(c *ui.Context) {
	t := c.Theme()
	// build 构建单个导航项：图标 + 文字（自然宽度，避免被压缩成省略号），仅在有动态数字时挂右侧角标。
	build := func(label string, selected bool, icon *ui.SVG, count int) ui.Element {
		leading := func(c *ui.Context, size float32) {
			color := t.TextMuted
			if selected {
				color = t.Accent
			}
			components.Icon(c, icon).Size(size, size).TextColor(color)
		}
		if count <= 0 {
			el := components.SidebarItemWithLeading(c, label, selected, leading)
			if selected {
				el.TextColor(t.Accent).Bold()
			}
			return el
		}
		return components.SidebarItemWithSlots(c, label, selected, leading, func(c *ui.Context, _ float32) {
			components.Badge(c, fmt.Sprint(count), components.BadgeOptions{})
		})
	}
	item := func(id, label string, icon *ui.SVG, count int) {
		build(trText(label), a.nav == id, icon, count).OnClick(func() { a.setNav(id) })
	}
	runningCron := 0
	for _, on := range a.cron.running {
		if on {
			runningCron++
		}
	}
	// 侧栏徽标只保留运行中的定时任务数；工具等配置项不展示数量或失败数。
	ui.Column(c).Fill().Padding(shell.HeaderHeight(c), 0, 0, 0).
		// 浅灰侧栏（5% 对比度）：与右侧暖白内容区拉开层次。
		Background(t.Background.Mix(t.Text, .05)).
		Children(func() {
			// 中间内容区：工作区/任务 + 全局功能入口整体滚动，避免任务多时内容被截断。
			scrollView(c).FillWidth().Grow(1).Children(func() {
				// 工作区/任务列表：最高频入口放最上方，带明确的「工作区」标题。
				a.taskSidebar(c)
				// 分隔线：工作区/任务与全局功能入口是并列区块，不是包含关系。
				ui.Box(c).FillWidth().Height(1).Background(t.Border).
					Margin(t.Space(2), t.Space(3), 0, t.Space(3))
				// 全局功能入口：图标 + 文字。
				components.Sidebar(c).Children(func() {
					item("cron", trText("定时任务"), lucide.AlarmClock(), runningCron)
					item("tools", trText("工具"), lucide.Wrench(), 0)
					item("skills", trText("技能"), lucide.BookOpen(), 0)
					item("plugins", trText("插件"), lucide.Plug(), 0)
					item("subagents", trText("子代理"), lucide.Bot(), 0)
					item("soul", trText("人格"), lucide.Sparkles(), 0)
					item("memory", trText("记忆"), lucide.Brain(), 0)
					item("commands", trText("指令"), lucide.Command(), 0)
				})
			})
			// 底部设置：打开弹窗的工具动作，与上方滚动内容用分隔线隔开，不进入选中态。
			ui.Box(c).FillWidth().Height(1).Background(t.Border).
				Margin(0, t.Space(3), 0, t.Space(3))
			components.Sidebar(c).Children(func() {
				el := build(trText("设置"), false, lucide.Settings(), 0)
				el.Tooltip(trText("设置") + " (" + acceleratorLabel("CmdOrCtrl+,") + ")")
				el.OnClick(a.openSettings)
			})
		})
}
