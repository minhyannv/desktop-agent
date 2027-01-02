package frontend

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"runtime"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components/chat"
	xdraw "golang.org/x/image/draw"

	"desktop-agent/backend"
	"desktop-agent/backend/safego"
	"desktop-agent/resources"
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
		Icon:           trayIconForDisplay(),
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
		{Label: trText("打开主窗口"), Click: func(*mygo.MenuItem, *mygo.Window) { a.showMainWindow() }},
		{Label: trText("快速提问"), Accelerator: a.desktop.shortcut, Click: func(*mygo.MenuItem, *mygo.Window) {
			a.showQuickPanel()
		}},
		{Label: trText("设置"), Click: func(*mygo.MenuItem, *mygo.Window) {
			a.showMainWindow()
			a.runOnUI(func() { a.openSettings() })
		}},
		mygo.Separator(),
		{Label: trText("开机自启"), Type: mygo.MenuItemCheckbox, Checked: mygo.App.OpenAtLogin(), Click: func(item *mygo.MenuItem, _ *mygo.Window) {
			if err := mygo.App.SetOpenAtLogin(item.Checked); err != nil {
				a.logger().Warn("set open at login failed", "open", item.Checked, "error", err)
			}
		}},
		mygo.Separator(),
		{Label: trText("退出"), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
	}
	return mygo.NewMenu(items)
}

// createQuickPanel 创建隐藏的快速提问面板窗口（Panel 浮窗，不占任务栏）。
func (a *chatApp) createQuickPanel() {
	a.desktop.quickWin = mygo.NewWindow(mygo.WindowOptions{
		Title:             trText("快速提问"),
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
	// 从托盘/最小化/通知回到主窗口时补拉一次当前页，弥补窗口不在前台期间错过的状态变化。
	a.pollSnapshotsAsync()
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
		body := clipText(strings.TrimSpace(trBackendText(tr.errText)), 180)
		if body == "" {
			body = trText("回合执行失败")
		}
		a.desktopNotify(trText("回合失败"), body, "desktop-agent-turn", a.openChatFromNotification)
	default:
		body := clipText(strings.TrimSpace(tr.final), 180)
		if body == "" {
			body = trText("（无回复内容）")
		}
		a.desktopNotify(trText("回复已完成"), body, "desktop-agent-turn", a.openChatFromNotification)
	}
}

// notifyPermissionRequest 在权限确认弹窗出现时提醒用户：
// 当前会话且窗口在前台时弹窗已在眼前，不重复通知；后台会话无论窗口状态都发系统通知，
// 点击通知切到对应会话后再确认。
func (a *chatApp) notifyPermissionRequest(req backend.PermissionRequest) {
	background := req.SessionID != "" && req.SessionID != a.session.sessionID
	if !background && !a.mainWindowAway() {
		return
	}
	body := clipText(trText("工具 ")+req.Tool+trText("：")+trBackendText(req.Reason), 180)
	title := trText("需要确认权限")
	if background {
		title = trText("后台任务需要确认权限")
	}
	target := req.SessionID
	a.desktopNotify(title, body, "desktop-agent-permission-"+target, func() {
		a.openSessionFromNotification(target)
	})
}

// notifyUserQuestion 在模型提问弹窗出现时提醒用户；后台会话点击通知可直达提问。
func (a *chatApp) notifyUserQuestion(q backend.UserQuestion) {
	background := q.SessionID != "" && q.SessionID != a.session.sessionID
	if !background && !a.mainWindowAway() {
		return
	}
	body := clipText(strings.TrimSpace(q.Question), 180)
	if body == "" {
		body = trText("助手需要你的回答")
	}
	title := trText("需要你的回答")
	if background {
		title = trText("后台任务需要你的回答")
	}
	target := q.SessionID
	a.desktopNotify(title, body, "desktop-agent-question-"+target, func() {
		a.openSessionFromNotification(target)
	})
}

// openSessionFromNotification 点击通知后打开主窗口并切到发起请求的会话（弹窗随即显示）。
func (a *chatApp) openSessionFromNotification(sessionID string) {
	a.showMainWindow()
	a.runOnUI(func() {
		a.setNav("chat")
		if sessionID != "" {
			a.openSessionByID(sessionID)
		}
	})
}

// 托盘图标候选像素尺寸：常规 DPI 16，常见高分屏 32，超高 DPI 48。
var trayIconSizes = []int{16, 32, 48}

// decodeAppIcon 只解码一次内嵌的 resources/icon.png，作为托盘图标唯一来源。
var decodeAppIcon = sync.OnceValues(func() (image.Image, error) {
	return png.Decode(bytes.NewReader(resources.IconPNG))
})

// templateIconSource 从资源图标提取白色字形的 alpha 掩码，统一为纯黑模板源。
// resources/icon.png 由暖陶土底色 + 近白字形构成，按最小通道亮度分离字形并保留抗锯齿边缘。
var templateIconSource = sync.OnceValues(func() (image.Image, error) {
	src, err := decodeAppIcon()
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	mask := image.NewNRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := src.At(x, y).RGBA()
			if a == 0 {
				continue
			}
			// 16 位通道转 8 位后取最小通道：暖陶土底色约 30~80，近白字形约 240+。
			minCh := min(uint8(r>>8), uint8(g>>8), uint8(bl>>8))
			if minCh <= 90 {
				continue
			}
			v := float64(minCh-90) / float64(230-90)
			if v > 1 {
				v = 1
			}
			mask.SetNRGBA(x, y, color.NRGBA{A: uint8(v * 255)})
		}
	}
	return mask, nil
})

// trayIconForDisplay 返回当前平台与显示缩放下的托盘图标：
// macOS 固定用 32px 黑白模板（菜单栏按 18pt 渲染并随明暗着色）；
// Windows/Linux 按 DPI 在 16/32/48 中选择，直接从 resources/icon.png 缩放保证与应用图标一致。
func trayIconForDisplay() []byte {
	if runtime.GOOS == "darwin" {
		return renderTrayIcon(32, true)
	}
	return renderTrayIcon(trayIconSizeForScale(trayDisplayScale()), false)
}

// trayDisplayScale 返回指针所在显示器的缩放因子，取不到时回退 1。
func trayDisplayScale() float64 {
	if d := mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint()); d.ScaleFactor > 0 {
		return d.ScaleFactor
	}
	return 1
}

// trayIconSizeForScale 按显示缩放因子选择托盘图标像素尺寸。
func trayIconSizeForScale(scale float64) int {
	switch {
	case scale >= 2.5:
		return 48
	case scale >= 1.25:
		return 32
	default:
		return 16
	}
}

// renderTrayIcon 从内嵌 resources/icon.png 缩放生成指定像素尺寸的托盘 PNG。
// template=true 时使用从同一图标字形提取的黑白模板（macOS 菜单栏）。
func renderTrayIcon(size int, template bool) []byte {
	if size <= 0 {
		size = 32
	}
	src, err := decodeAppIcon()
	if err != nil {
		return nil
	}
	if template {
		src, err = templateIconSource()
		if err != nil {
			return nil
		}
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil
	}
	return buf.Bytes()
}
