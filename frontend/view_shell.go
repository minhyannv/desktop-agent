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
		a.newSessionAction(true)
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
	return a.perm.pending != nil || a.askUser.pending != nil || a.confirm.pending != nil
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

// leftNav 渲染左侧导航：上部按职责分三组——协作（对话 / 定时任务）、
// 能力（工具 / 技能 / 插件 / 子代理）、助手（人格 / 记忆 / 指令）；
// 这些是页面菜单项，选中项强调色加粗，仅带快捷键的入口悬停显示提示。
// 设置是打开弹窗的工具动作、不对应导航页，因此独立放在分隔线下的底部
// 工具条里（纯图标按钮），不参与菜单选中态，避免和页面入口混淆。
// 徽标只展示有意义的数字：定时任务数、已启用的工具数/技能数；记忆无启用态不占徽标。
func (a *chatApp) leftNav(c *ui.Context) {
	t := c.Theme()
	// build 构建单个导航项元素；调用方负责 Tooltip 与 OnClick。
	build := func(label string, selected bool, icon *ui.SVG, count int) ui.Element {
		return components.SidebarItemWithContent(c, label, selected,
			func(c *ui.Context, size float32) {
				// 图标随选中态变色：当前页强调色、其余弱化。
				color := t.TextMuted
				if selected {
					color = t.Accent
				}
				components.Icon(c, icon).Size(size, size).TextColor(color)
			},
			func(c *ui.Context) ui.Element {
				// 文字随选中态变色加粗，与图标一起标识当前页。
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
		el := build(trText(label), a.nav == id, icon, count)
		if tip != "" {
			el = el.Tooltip(tip)
		}
		el.OnClick(func() { a.setNav(id) })
	}
	runningCron := 0
	for _, on := range a.cron.running {
		if on {
			runningCron++
		}
	}
	mcpFailed := 0
	for _, s := range a.snapshots.mcps {
		if s.LastError != "" {
			mcpFailed++
		}
	}
	ui.Column(c).Fill().Padding(shell.HeaderHeight(c), 0, 0, 0).
		// 浅灰侧栏（5% 对比度）：与右侧暖白内容区拉开层次（3% 在 #fcfbf9 底色上过淡，左右像连成一片）。
		Background(t.Background.Mix(t.Text, .05)).
		Children(func() {
			// 上部导航菜单占满剩余高度，把设置工具条固定在侧栏底部。
			ui.Column(c).FillWidth().Grow(1).Children(func() {
				// 当前工作区入口：点击打开切换弹窗（仅改变工作区，会话/记忆共享）。
				a.workspaceSwitcher(c)
				components.Sidebar(c).Children(func() {
					a.navSection(c, trText("协作"), func() {
						item("chat", trText("对话"), acceleratorLabel("CmdOrCtrl+N")+trText(" 新建对话"), lucide.MessageCircle(), 0)
						item("cron", trText("定时任务"), "", lucide.AlarmClock(), runningCron)
					})
					a.navSection(c, trText("能力"), func() {
						item("tools", trText("工具"), "", lucide.Wrench(), mcpFailed)
						item("skills", trText("技能"), "", lucide.BookOpen(), 0)
						item("plugins", trText("插件"), "", lucide.Plug(), 0)
						item("subagents", trText("子代理"), "", lucide.Bot(), 0)
					})
					a.navSection(c, trText("助手"), func() {
						item("soul", trText("人格"), "", lucide.Sparkles(), 0)
						item("memory", trText("记忆"), "", lucide.Brain(), 0)
						item("commands", trText("指令"), "", lucide.Command(), 0)
					})
				})
			})
			// 底部工具条：设置是弹窗动作而不是导航页，用分隔线 + 纯图标按钮
			// 与上方整行菜单项拉开层级；打开设置不改变当前页面选中态。
			ui.Box(c).FillWidth().Height(1).Background(t.Border).
				Margin(t.Space(2), t.Space(3), 0, t.Space(3))
			ui.Row(c).FillWidth().AlignItems(ui.Center).
				Padding(t.Space(2), t.Space(3), t.Space(1), t.Space(3)).Children(func() {
				label := trText("设置") + " (" + acceleratorLabel("CmdOrCtrl+,") + ")"
				if components.IconButton(c, lucide.Settings(), label, components.IconButtonPlain).Clicked() {
					a.openSettings()
				}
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
