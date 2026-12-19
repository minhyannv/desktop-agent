package frontend

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components/chat"

	"desktop-agent/backend"
	"desktop-agent/backend/safego"
)

// desktopState 是桌面集成状态（仅主线程读写）：托盘、全局快捷键、
// 快速输入面板、系统通知与关闭到托盘的退出标志。
type desktopState struct {
	tray            *mygo.Tray
	quickWin        *mygo.Window
	quitting        bool   // App.Quit 开始后置位，放行主窗口与快速面板真正关闭
	shortcut        string // 注册成功的快速提问快捷键
	notify          func(title, body, id string, onClick func())
	away            func() bool // 测试注入：报告主窗口是否不在前台
	showMainOnReady bool        // 应用未就绪时收到二次启动，就绪后显示主窗口
}

// AcquireSingleInstance 抢占桌面应用单实例锁（须在 backend.Setup 前调用）。
// 返回 false 表示已有实例在运行，启动参数已转交给首实例，本进程应直接退出。
func AcquireSingleInstance() bool {
	mygo.App.SetName("Desktop Agent")
	return mygo.App.RequestSingleInstanceLock()
}

// quickInputState 是快速提问面板的草稿与焦点请求状态（主线程读写）。
type quickInputState struct {
	draft string
	err   string
	focus uint64 // FocusBind 目标值；每次打开递增以请求输入框聚焦
}

// trayShortcutCandidates 是快速提问的候选全局快捷键（按顺序尝试）。
var trayShortcutCandidates = []string{"CmdOrCtrl+Shift+Space", "CmdOrCtrl+Alt+Space"}

// setupDesktopIntegration 在应用就绪后装配托盘、全局快捷键、快速提问窗口与系统通知。
// 任何一项失败只记录日志，不影响主窗口启动；托盘/快捷键至少一项可用时
// 关闭主窗口改为隐藏到后台，退出走托盘菜单或系统退出。
func (a *chatApp) setupDesktopIntegration() {
	// 退出流程开始后放行所有窗口的 OnClose（主窗口隐藏到托盘、快速面板隐藏都依赖它）。
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { a.desktop.quitting = true })

	a.desktop.notify = func(title, body, id string, onClick func()) {
		if !mygo.NotificationsSupported() {
			return
		}
		n := mygo.NewNotification(mygo.NotificationOptions{ID: id, Title: title, Body: body})
		if onClick != nil {
			n.OnClick(onClick)
		}
		safego.Go("ui.notify", func() {
			if err := n.Show(); err != nil {
				a.logger().Warn("desktop notification failed", "id", id, "error", err)
			}
		})
	}

	for _, acc := range trayShortcutCandidates {
		if err := mygo.GlobalShortcut.Register(acc, a.toggleQuickPanel); err != nil {
			a.logger().Warn("global shortcut unavailable", "accelerator", acc, "error", err)
			continue
		}
		a.desktop.shortcut = acc
		break
	}

	if tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "desktop-agent",
		Icon:           trayIconPNG(),
		IconIsTemplate: runtime.GOOS == "darwin",
		ToolTip:        "Desktop Agent",
	}); err != nil {
		a.logger().Warn("tray unavailable", "error", err)
	} else {
		a.desktop.tray = tray
		mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
			if a.desktop.tray != nil {
				a.desktop.tray.Destroy()
			}
			if a.desktop.shortcut != "" {
				mygo.GlobalShortcut.UnregisterAll()
				a.desktop.shortcut = ""
			}
		})
	}

	if a.desktop.tray != nil || a.desktop.shortcut != "" {
		a.createQuickPanel()
		if a.desktop.tray != nil {
			a.desktop.tray.SetMenu(a.buildTrayMenu())
		}
		// 注册监听后关闭最后一个窗口不再自动退出：托盘/快捷键可重新打开主窗口。
		mygo.App.OnWindowAllClosed(func() {})
		if a.win != nil {
			a.win.OnClose(func(e *mygo.CloseEvent) {
				if a.desktop.quitting {
					return
				}
				e.PreventDefault()
				a.win.Hide()
			})
		}
	}
	if a.desktop.showMainOnReady {
		a.desktop.showMainOnReady = false
		a.showMainWindow()
	}
}

// handleSecondInstance 处理第二次启动：已有实例收到转交的参数后唤起主窗口。
// 主窗口尚未就绪时先记标志，由 setupDesktopIntegration 在就绪后显示。
func (a *chatApp) handleSecondInstance() {
	if a.win == nil {
		a.desktop.showMainOnReady = true
		return
	}
	a.showMainWindow()
}

// buildTrayMenu 构建托盘菜单：打开主窗口、快速提问、设置、开机自启与退出。
// 回调均在主线程执行；状态变更经 runOnUI 回到视图构建线程。
func (a *chatApp) buildTrayMenu() *mygo.Menu {
	items := []*mygo.MenuItem{
		{Label: "打开主窗口", Click: func(*mygo.MenuItem, *mygo.Window) { a.showMainWindow() }},
		{Label: "快速提问", Accelerator: a.desktop.shortcut, Click: func(*mygo.MenuItem, *mygo.Window) {
			a.showQuickPanel()
		}},
		{Label: "设置", Click: func(*mygo.MenuItem, *mygo.Window) {
			a.showMainWindow()
			a.runOnUI(func() { a.openSettings() })
		}},
		mygo.Separator(),
		{Label: "开机自启", Type: mygo.MenuItemCheckbox, Checked: mygo.App.OpenAtLogin(), Click: func(item *mygo.MenuItem, _ *mygo.Window) {
			if err := mygo.App.SetOpenAtLogin(item.Checked); err != nil {
				a.logger().Warn("set open at login failed", "open", item.Checked, "error", err)
			}
		}},
		mygo.Separator(),
		{Label: "退出", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
	}
	return mygo.NewMenu(items)
}

// createQuickPanel 创建隐藏的快速提问面板窗口（Panel 浮窗，不占任务栏）。
func (a *chatApp) createQuickPanel() {
	a.desktop.quickWin = mygo.NewWindow(mygo.WindowOptions{
		Title:             "快速提问",
		Width:             560,
		Height:            190,
		Hidden:            true,
		Panel:             true,
		Frameless:         true,
		Transparent:       true,
		CornerRadius:      16,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		Content:           ui.View(a.quickView),
	})
	w := a.desktop.quickWin
	w.OnClose(func(e *mygo.CloseEvent) {
		// 关闭快捷键/Alt+F4 只隐藏；App.Quit 放行真正销毁。
		if a.desktop.quitting {
			return
		}
		e.PreventDefault()
		w.Hide()
	})
	w.OnBlur(func() { w.Hide() })
}

// showMainWindow 显示并聚焦主窗口（从托盘、通知、快速提问提交后调用）。
func (a *chatApp) showMainWindow() {
	if a.win == nil {
		return
	}
	if mygo.App.IsHidden() {
		mygo.App.Show()
	}
	if a.win.IsMinimized() {
		a.win.Restore()
	}
	if !a.win.IsVisible() {
		a.win.Show()
	}
	a.win.Focus()
}

// showQuickPanel 在指针所在显示器的上方居中位置显示快速提问面板并聚焦输入框。
func (a *chatApp) showQuickPanel() {
	w := a.desktop.quickWin
	if w == nil {
		return
	}
	a.quick.err = ""
	a.quick.focus++
	ww, wh := w.Size()
	if d := mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint()); d.WorkArea.Width > 0 && d.WorkArea.Height > 0 {
		wa := d.WorkArea
		x := wa.X + (wa.Width-ww)/2
		y := wa.Y + (wa.Height-wh)/3
		x = max(wa.X, min(x, wa.X+max(0, wa.Width-ww)))
		y = max(wa.Y, min(y, wa.Y+max(0, wa.Height-wh)))
		w.SetPosition(x, y)
	}
	w.Show()
	w.Focus()
}

// hideQuickPanel 隐藏快速提问面板（保留草稿，成功提交时另行清空）。
func (a *chatApp) hideQuickPanel() {
	if a.desktop.quickWin != nil {
		a.desktop.quickWin.Hide()
	}
}

// toggleQuickPanel 全局快捷键与托盘入口共用的显示/隐藏切换。
func (a *chatApp) toggleQuickPanel() {
	if a.desktop.quickWin == nil {
		return
	}
	if a.desktop.quickWin.IsVisible() {
		a.hideQuickPanel()
		return
	}
	a.showQuickPanel()
}

// runOnUI 在主线程执行状态变更并触发主窗口重绘；无窗口（单测）时同步执行。
func (a *chatApp) runOnUI(fn func()) {
	if a.win != nil {
		a.win.Update(fn)
		return
	}
	fn()
}

// mainWindowAway 报告主窗口是否不在可见前台（隐藏、最小化、未聚焦）。
func (a *chatApp) mainWindowAway() bool {
	if a.desktop.away != nil {
		return a.desktop.away()
	}
	w := a.win
	if w == nil {
		return false
	}
	return !w.IsVisible() || w.IsMinimized() || !w.IsFocused()
}

// desktopNotify 经可注入通知函数发送系统通知；测试默认 nil 不触发系统弹窗。
func (a *chatApp) desktopNotify(title, body, id string, onClick func()) {
	if a.desktop.notify == nil {
		return
	}
	a.desktop.notify(title, body, id, onClick)
}

// openChatFromNotification 点击通知后打开主窗口并切到对话页。
func (a *chatApp) openChatFromNotification() {
	a.showMainWindow()
	a.runOnUI(func() { a.setNav("chat") })
}

// notifyTurnFinished 在主回合结束且主窗口不在前台时发系统通知。
func (a *chatApp) notifyTurnFinished(tr *turnRecord) {
	if tr == nil || !a.mainWindowAway() {
		return
	}
	switch tr.status {
	case chat.Cancelled:
		return
	case chat.Failed:
		body := clipText(strings.TrimSpace(tr.errText), 180)
		if body == "" {
			body = "回合执行失败"
		}
		a.desktopNotify("回合失败", body, "desktop-agent-turn", a.openChatFromNotification)
	default:
		body := clipText(strings.TrimSpace(tr.final), 180)
		if body == "" {
			body = "（无回复内容）"
		}
		a.desktopNotify("回复已完成", body, "desktop-agent-turn", a.openChatFromNotification)
	}
}

// notifyPermissionRequest 在权限确认弹窗出现且主窗口不在前台时提醒用户。
func (a *chatApp) notifyPermissionRequest(req backend.PermissionRequest) {
	if !a.mainWindowAway() {
		return
	}
	body := clipText("工具 "+req.Tool+"："+req.Reason, 180)
	a.desktopNotify("需要确认权限", body, "desktop-agent-permission", a.showMainWindow)
}

// notifyUserQuestion 在模型提问弹窗出现且主窗口不在前台时提醒用户。
func (a *chatApp) notifyUserQuestion(q backend.UserQuestion) {
	if !a.mainWindowAway() {
		return
	}
	body := clipText(strings.TrimSpace(q.Question), 180)
	if body == "" {
		body = "助手需要你的回答"
	}
	a.desktopNotify("需要你的回答", body, "desktop-agent-question", a.showMainWindow)
}

// trayIconPNG 生成 32x32 托盘图标，与 resources/icon.png 同一品牌语言：
// 暖陶土渐变圆角方块 + 白色提示符「>」与光标短条（终端/对话意象）。
// macOS 用模板图标（纯黑 + alpha，仅绘制符号本身），由菜单栏按明暗渲染。
func trayIconPNG() []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	template := runtime.GOOS == "darwin"
	// 品牌暖陶土：自上而下由浅橙过渡到深陶土。
	top := color.NRGBA{R: 237, G: 152, B: 110, A: 255}
	bottom := color.NRGBA{R: 189, G: 72, B: 27, A: 255}
	ink := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	if template {
		ink = color.NRGBA{A: 255}
	}
	glyph := func(cx, cy float64) bool {
		// 「>」两段折线 + 右下光标短条（圆头由线段距离自然形成）。
		return distToSegment(cx, cy, 10, 9, 21, 16) <= 1.7 ||
			distToSegment(cx, cy, 10, 23, 21, 16) <= 1.7 ||
			distToSegment(cx, cy, 19, 22.5, 25, 22.5) <= 1.7
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			cx, cy := float64(x)+0.5, float64(y)+0.5
			if template {
				if glyph(cx, cy) {
					img.SetNRGBA(x, y, ink)
				}
				continue
			}
			if !inRoundedRect(cx, cy, 2, 2, 30, 30, 7) {
				continue
			}
			if glyph(cx, cy) {
				img.SetNRGBA(x, y, ink)
				continue
			}
			t := float64(y) / float64(size-1)
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(float64(top.R)*(1-t) + float64(bottom.R)*t),
				G: uint8(float64(top.G)*(1-t) + float64(bottom.G)*t),
				B: uint8(float64(top.B)*(1-t) + float64(bottom.B)*t),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// distToSegment 返回点 (px,py) 到线段 (ax,ay)-(bx,by) 的最短距离。
func distToSegment(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		return math.Hypot(px-ax, py-ay)
	}
	t := ((px-ax)*dx + (py-ay)*dy) / lenSq
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}

// inRoundedRect 判断点是否落在圆角矩形内（用于程序化绘制托盘 PNG）。
func inRoundedRect(x, y, x0, y0, x1, y1, r float64) bool {
	if x < x0 || x > x1 || y < y0 || y > y1 {
		return false
	}
	dx, dy := 0.0, 0.0
	switch {
	case x < x0+r:
		dx = x0 + r - x
	case x > x1-r:
		dx = x - (x1 - r)
	}
	switch {
	case y < y0+r:
		dy = y0 + r - y
	case y > y1-r:
		dy = y - (y1 - r)
	}
	return dx*dx+dy*dy <= r*r+math.SmallestNonzeroFloat64
}
