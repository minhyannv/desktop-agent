package frontend

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// askPermission 处理一次权限确认请求（回合 goroutine 调用，阻塞直至用户决策）。
// 请求按 req.SessionID 归入对应会话的待决表：
//   - 当前正在查看的会话：直接弹出阻断式权限对话框；
//   - 后台会话：不自动切换视图，仅侧栏角标 + 系统通知；用户点击后切到该会话，弹窗随即出现。
//
// 每个会话同一时刻最多一条待决权限（后端 ApprovalStore 已按会话串行）；ctx 取消时按拒绝唤醒。
func (a *chatApp) askPermission(ctx context.Context, req backend.PermissionRequest) backend.PermissionDecision {
	if a.win == nil {
		return backend.PermissionDeny
	}
	sessionID := req.SessionID
	if sessionID == "" {
		sessionID = a.session.sessionID
	}
	ch := make(chan backend.PermissionDecision, 1)
	a.win.Update(func() {
		if ctx.Err() != nil {
			ch <- backend.PermissionDeny
			return
		}
		if a.permPending == nil {
			a.permPending = map[string]*pendingPermission{}
		}
		if _, exists := a.permPending[sessionID]; exists {
			ch <- backend.PermissionDeny
			return
		}
		copied := req
		a.permPending[sessionID] = &pendingPermission{req: copied, result: ch}
		if sessionID == a.session.sessionID {
			a.perm.open = true
		}
		a.notifyPermissionRequest(copied)
	})
	select {
	case dec := <-ch:
		return dec
	case <-ctx.Done():
		// Stop/Shutdown/删除会话：撤回该会话待决弹窗并唤醒回合 goroutine，绝不让它悬挂在 channel 上。
		if a.win != nil {
			a.win.Update(func() {
				a.removePendingPermission(sessionID, ch)
			})
		}
		return backend.PermissionDeny
	}
}

// removePendingPermission 移除指定通道对应的待决权限（比对通道身份，避免误删后续请求）。
func (a *chatApp) removePendingPermission(sessionID string, ch chan backend.PermissionDecision) {
	p := a.permPending[sessionID]
	if p == nil || p.result != ch {
		return
	}
	delete(a.permPending, sessionID)
	if sessionID == a.session.sessionID {
		a.perm.open = false
	}
}

// resolvePermission 结算当前会话的权限确认（主线程）：清理待决状态并唤醒阻塞的回合 goroutine。
func (a *chatApp) resolvePermission(dec backend.PermissionDecision) {
	a.resolvePermissionFor(a.session.sessionID, dec)
}

// resolvePermissionFor 结算指定会话待决的权限确认。
func (a *chatApp) resolvePermissionFor(sessionID string, dec backend.PermissionDecision) {
	p := a.permPending[sessionID]
	if p == nil {
		return
	}
	delete(a.permPending, sessionID)
	if sessionID == a.session.sessionID {
		a.perm.open = false
	}
	p.result <- dec
}

// askUserQuestion 处理一次模型提问（回合 goroutine 调用，阻塞直至用户答复）。
// 与权限确认一样按 q.SessionID 归属：后台会话只记角标并通知，切到该会话后才显示提问弹窗。
func (a *chatApp) askUserQuestion(ctx context.Context, q backend.UserQuestion) backend.UserAnswer {
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID := q.SessionID
	if sessionID == "" {
		sessionID = a.session.sessionID
	}
	ch := make(chan backend.UserAnswer, 1)
	setPending := func() {
		if a.askPending == nil {
			a.askPending = map[string]*pendingAsk{}
		}
		if _, exists := a.askPending[sessionID]; exists {
			ch <- backend.UserAnswer{Cancelled: true}
			return
		}
		copied := q
		copied.Options = append([]string(nil), q.Options...)
		a.askPending[sessionID] = &pendingAsk{q: copied, result: ch, focus: 1}
		if sessionID == a.session.sessionID {
			a.askUser.open = true
		}
		a.notifyUserQuestion(copied)
	}
	if a.win != nil {
		a.win.Update(setPending)
	} else {
		setPending()
	}

	select {
	case ans := <-ch:
		return ans
	case <-ctx.Done():
		clear := func() { a.removePendingAsk(sessionID, ch) }
		if a.win != nil {
			a.win.Update(clear)
		} else {
			clear()
		}
		return backend.UserAnswer{Cancelled: true}
	}
}

// removePendingAsk 移除指定答复通道对应的待决提问。
func (a *chatApp) removePendingAsk(sessionID string, ch chan backend.UserAnswer) {
	p := a.askPending[sessionID]
	if p == nil || p.result != ch {
		return
	}
	delete(a.askPending, sessionID)
	if sessionID == a.session.sessionID {
		a.askUser.open = false
	}
}

// resolveUserQuestion 结算当前会话的提问（主线程）：清待决状态并把答复回传回合 goroutine。
func (a *chatApp) resolveUserQuestion(ans backend.UserAnswer) {
	p := a.askPending[a.session.sessionID]
	if p == nil {
		return
	}
	delete(a.askPending, a.session.sessionID)
	a.askUser.open = false
	p.result <- ans
}

// submitAskUserText 用当前会话提问的输入框内容结算；空白输入忽略，避免误触把空答复回传模型。
func (a *chatApp) submitAskUserText() {
	p := a.askPending[a.session.sessionID]
	if p == nil {
		return
	}
	text := strings.TrimSpace(p.draft)
	if text == "" {
		return
	}
	a.resolveUserQuestion(backend.UserAnswer{Text: text})
}

// confirmRequest 是一次危险操作的二次确认请求。
type confirmRequest struct {
	title     string
	body      string
	action    string
	onConfirm func()
	onCancel  func()
}

// askConfirm 弹出二次确认（主线程调用）。取消 / Esc / 遮罩点击均不执行操作。
func (a *chatApp) askConfirm(title, body, action string, onConfirm func()) {
	a.askConfirmWithCancel(title, body, action, onConfirm, nil)
}

// askConfirmWithCancel 同 askConfirm，并允许取消路径回滚暂态（如开关指针）。
func (a *chatApp) askConfirmWithCancel(title, body, action string, onConfirm, onCancel func()) {
	a.confirm.pending = &confirmRequest{title: title, body: body, action: action, onConfirm: onConfirm, onCancel: onCancel}
	a.confirm.open = true
}

// resolveConfirm 结算一次确认（主线程）：清状态，approve 时执行 onConfirm，否则执行 onCancel。
func (a *chatApp) resolveConfirm(approve bool) {
	req := a.confirm.pending
	if req == nil {
		return
	}
	a.confirm.pending = nil
	a.confirm.open = false
	if approve {
		if req.onConfirm != nil {
			req.onConfirm()
		}
		return
	}
	if req.onCancel != nil {
		req.onCancel()
	}
}

// frameDialog 渲染标准模态浮层：半透明遮罩 + 居中面板（宽度参数化），
// 正文经 body 回调注入；Esc / 遮罩点击由 DialogBase 置 open=false 并通过 Dismissed() 通知一次。
// confirmDialog / permissionDialog / formDialog 共用，样式收敛到一处。
// 弹窗宽度令牌：确认与重命名 SM，权限与提问 MD，表单 LG，设置 XL。
const (
	dialogSM float32 = 420
	dialogMD float32 = 440
	dialogLG float32 = 560
	dialogXL float32 = 820
)

func frameDialog(c *ui.Context, open *bool, width float32, body func()) ui.Element {
	t := c.Theme()
	// 窄窗口下收窄弹窗，避免面板超出窗口左右边缘。
	if w, _ := c.Size(); w > 0 && width > w-32 {
		width = max(0, w-32)
	}
	return ui.DialogBase(c, open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.4))
		panel.Background(t.Background).Radius(cardRadius).Border(1, t.Border).
			Shadow(0, 8, 30, 0, ui.RGBA(0, 0, 0, 0.2)).Padding(space18, space22).Width(width).
			MaxHeightPercent(92)
		panel.Children(body)
	})
}

// dialogBodyMaxHeight 计算弹窗正文滚动区的最大高度（随窗口高度伸缩并留出标题与 footer 空间），
// 保证底部操作按钮永远不随长命令/长正文被挤出可视区。
func dialogBodyMaxHeight(c *ui.Context) float32 {
	_, h := c.Size()
	if h <= 0 {
		h = 640
	}
	return max(160, min(420, h*0.55))
}

// formDialogCard 渲染表单弹窗内的分组卡片：统一表面、边框与内边距，
// 让不同配置分组在视觉上清晰分层（子代理配置使用）。
func formDialogCard(c *ui.Context, title string, required bool, caption string, body func()) {
	t := c.Theme()
	ui.Box(c).FillWidth().Padding(space14, space16).Radius(cardRadius).Background(t.Surface).Border(1, t.Border).Gap(space10).Children(func() {
		if title != "" || caption != "" {
			ui.Column(c).FillWidth().Gap(space2).Children(func() {
				if title != "" {
					if required {
						ui.Row(c).Gap(space2).AlignItems(ui.Center).Children(func() {
							components.Text(c, "*").FontSize(fontBody).TextColor(t.Danger)
							components.Text(c, title).FontSize(fontBody).Bold().TextColor(t.Text)
						})
					} else {
						components.Text(c, title).FontSize(fontBody).Bold().TextColor(t.Text)
					}
				}
				if caption != "" {
					components.Text(c, caption).FontSize(fontCaption).TextColor(t.TextMuted)
				}
			})
		}
		body()
	})
}

// formFieldLabel 统一渲染字段标签：必填项在文字前加红色星号。
// width 为 0 时按内容自适应；行内标签可传入固定宽度保持输入框对齐。
func formFieldLabel(c *ui.Context, label string, required bool, fontSize, width float32) {
	render := func() {
		if required {
			components.Text(c, "*").FontSize(fontSize).TextColor(c.Theme().Danger)
		}
		components.Text(c, label).FontSize(fontSize).TextColor(c.Theme().TextMuted)
	}
	row := ui.Row(c).Gap(space2).AlignItems(ui.Center)
	if width > 0 {
		row.Width(width).Children(render)
		return
	}
	row.Children(render)
}

// formFieldColumn 渲染纵向字段列：上方字段名、中间输入控件、下方说明提示。
func formFieldColumn(c *ui.Context, label string, required bool, hint string, field func()) {
	ui.Column(c).Gap(space4).Grow(1).MinWidth(180).Children(func() {
		formFieldLabel(c, label, required, fontSmall, 0)
		field()
		if hint != "" {
			components.Text(c, hint).FontSize(fontCaption).TextColor(c.Theme().TextMuted)
		}
	})
}

// formDialogDivider 渲染表单分组内的细分隔线。
func formDialogDivider(c *ui.Context) {
	ui.Box(c).FillWidth().Height(1).Background(c.Theme().Border)
}

// dialogHeader 渲染统一弹窗标题栏：标题统一字号 + 右上角关闭按钮。
// onClose 为 nil 时不渲染关闭按钮（极少数只需要正文的弹窗）。
func dialogHeader(c *ui.Context, title string, onClose func()) {
	dialogHeaderIcon(c, title, nil, ui.Color{}, onClose)
}

// dialogHeaderIcon 是带前置状态图标的 dialogHeader，用于确认/权限等警示类弹窗。
func dialogHeaderIcon(c *ui.Context, title string, icon *ui.SVG, iconColor ui.Color, onClose func()) {
	ui.Row(c).FillWidth().Gap(controlGap).AlignItems(ui.Center).Children(func() {
		if icon != nil {
			components.Icon(c, icon).Size(18, 18).Shrink(0).TextColor(iconColor)
		}
		components.Text(c, title).FontSize(fontDialog).Bold().Grow(1).MinWidth(0)
		if onClose != nil {
			if components.IconButton(c, lucide.X(), trText("关闭"), components.IconButtonPlain).Clicked() {
				onClose()
			}
		}
	})
}

// dangerButton 渲染破坏性操作的主按钮（红色填充，区别于常规主操作）。
func dangerButton(c *ui.Context, label string) ui.Element {
	return components.Button(c, label, components.ButtonPrimary).
		Background(c.Theme().Danger)
}

// dialogAction 描述弹窗页脚的一个按钮。
type dialogAction struct {
	label    string
	variant  components.ButtonVariant
	danger   bool
	disabled bool
	onClick  func()
}

// dialogActions 渲染统一弹窗页脚：按钮靠右同行排列，危险主操作用 Danger 底色。
func dialogActions(c *ui.Context, actions ...dialogAction) {
	ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(controlGap).Children(func() {
		for _, act := range actions {
			var btn ui.Element
			if act.danger {
				btn = dangerButton(c, act.label)
			} else {
				btn = components.Button(c, act.label, act.variant)
			}
			btn.Disabled(act.disabled)
			if btn.Clicked() && act.onClick != nil {
				act.onClick()
			}
		}
	})
}

// confirmDialog 渲染危险操作确认对话框（全局浮层，位于所有导航页之上）。
func (a *chatApp) confirmDialog(c *ui.Context) {
	req := a.confirm.pending
	if req == nil {
		return
	}
	dlg := frameDialog(c, &a.confirm.open, dialogMD, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeaderIcon(c, req.title, lucide.CircleAlert(), c.Theme().Warning, func() {
				a.resolveConfirm(false)
			})
			// 正文限高滚动，底部操作按钮固定在弹窗外层不随正文推出屏幕。
			scrollView(c).
				FillWidth().MaxHeight(dialogBodyMaxHeight(c)).Children(func() {
				components.Text(c, req.body).FillWidth().FontSize(fontSmall).TextColor(c.Theme().Text).Selectable()
			})
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, onClick: func() {
					a.resolveConfirm(false)
				}},
				dialogAction{label: req.action, danger: true, onClick: func() {
					a.resolveConfirm(true)
				}},
			)
		})
	})
	// 仅在用户真实 Esc/点遮罩关闭（Dismissed 通知）时按取消结算；程序化关闭不重复触发。
	if dlg.Dismissed() && a.confirm.pending != nil {
		a.resolveConfirm(false)
	}
}

// permissionDialog 渲染权限确认对话框（全局浮层）。
// Esc / 点击背景关闭（perm.open 被置 false）视为拒绝，避免回合 goroutine 悬挂。
// 决策两档：允许一次 / 本会话允许（当前会话内同一审批对象不再询问）。
// 无论配置为每次审批还是本会话审批，弹窗都同时提供这两档。
func (a *chatApp) permissionDialog(c *ui.Context) {
	pending := a.permPending[a.session.sessionID]
	if pending == nil {
		a.perm.open = false
		return
	}
	// 对话框只属于当前查看的会话；后台会话的待决请求只体现为侧栏角标与通知。
	if !a.perm.open {
		a.perm.open = true
	}
	req := &pending.req
	t := c.Theme()
	dlg := frameDialog(c, &a.perm.open, dialogMD, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeaderIcon(c, trText("权限确认"), lucide.CircleAlert(), t.Warning, func() {
				a.resolvePermission(backend.PermissionDeny)
			})
			// 限高滚动正文：长 bash 脚本/长路径在内部滚动查看，底部按钮始终可见。
			scrollView(c).
				FillWidth().MaxHeight(dialogBodyMaxHeight(c)).Gap(space10).Children(func() {
				components.Text(c, trText("工具 ")+req.Tool+trText("：")+trBackendText(req.Reason)).
					FillWidth().FontSize(fontSmall).TextColor(t.Text).Selectable()
				if detail := permInputDetail(req); detail != "" {
					ui.Box(c).FillWidth().Padding(space12, space14).Radius(radiusMD).
						Background(t.Background.Mix(t.Text, .06)).Children(func() {
						components.Text(c, detail).FillWidth().FontSize(fontCaption).Selectable()
					})
				}
			})
			// 最小授权优先：主按钮给「允许一次」，放权更广的「本会话允许」降为次级按钮。
			dialogActions(c,
				dialogAction{label: trText("拒绝"), variant: components.ButtonOutline, onClick: func() {
					a.resolvePermission(backend.PermissionDeny)
				}},
				dialogAction{label: trText("本会话允许"), variant: components.ButtonSecondary, onClick: func() {
					a.resolvePermission(backend.PermissionAllowSession)
				}},
				dialogAction{label: trText("允许一次"), variant: components.ButtonPrimary, onClick: func() {
					a.resolvePermission(backend.PermissionAllowOnce)
				}},
			)
			components.Text(c, trText("Esc 拒绝")).
				FontSize(fontCaption).TextColor(t.TextMuted)
		})
	})
	// 用户真实 Esc / 背景点击关闭（Dismissed 通知）：按拒绝结算，回合 goroutine 不悬挂。
	if dlg.Dismissed() && a.permPending[a.session.sessionID] != nil {
		a.resolvePermission(backend.PermissionDeny)
	}
}

// userQuestionDialog 渲染模型发起的提问（全局浮层）：0~4 个快捷选项按钮 +
// 一个自由文本输入框。选项只是快捷方式，用户总能自己作答。
// Esc / 背景点击视为未作答，避免回合 goroutine 悬挂等待。
func (a *chatApp) userQuestionDialog(c *ui.Context) {
	pending := a.askPending[a.session.sessionID]
	if pending == nil {
		a.askUser.open = false
		return
	}
	if !a.askUser.open {
		a.askUser.open = true
	}
	q := &pending.q
	t := c.Theme()
	dlg := frameDialog(c, &a.askUser.open, dialogMD, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, trText("请回答"), func() {
				a.resolveUserQuestion(backend.UserAnswer{Cancelled: true})
			})
			// 问题与选项放限高滚动区；输入框与发送按钮固定在底部不被推出可视区。
			scrollView(c).
				FillWidth().MaxHeight(dialogBodyMaxHeight(c)).Gap(space10).Children(func() {
				components.Text(c, q.Question).FillWidth().FontSize(fontSmall).TextColor(t.Text).Selectable()
				if len(q.Options) > 0 {
					ui.Column(c).FillWidth().Gap(space8).Children(func() {
						for _, opt := range q.Options {
							label := opt
							if components.Button(c, label, components.ButtonSecondary).Clicked() {
								a.resolveUserQuestion(backend.UserAnswer{Choice: label})
								return
							}
						}
					})
				}
			})
			placeholder := trText("输入你的回答…")
			if len(q.Options) > 0 {
				placeholder = trText("或直接输入你的回答…")
			}
			input := components.TextBox(c.Key("ask-user-input"), &pending.draft,
				components.TextBoxOptions{}).
				Placeholder(placeholder).
				FocusBind(&pending.focus, pending.focus)
			submitted := input.Submitted()
			dialogActions(c, dialogAction{
				label:    trText("发送"),
				variant:  components.ButtonPrimary,
				disabled: strings.TrimSpace(pending.draft) == "",
				onClick:  func() { submitted = true },
			})
			if submitted {
				a.submitAskUserText()
			}
		})
	})
	if dlg.Dismissed() && a.askPending[a.session.sessionID] != nil {
		a.resolveUserQuestion(backend.UserAnswer{Cancelled: true})
	}
}

// permInputDetail 提取权限请求的关键参数用于展示：优先 command/path/url 字段，
// 其余压缩 JSON。允许较长内容在滚动区内查看，仅对极端超长（>16KB）兜底截断并标注。
func permInputDetail(req *backend.PermissionRequest) string {
	const maxDetail = 16 * 1024
	clip := func(s string) string {
		if len(s) > maxDetail {
			cut := maxDetail
			for cut > 0 && !utf8.RuneStart(s[cut]) {
				cut--
			}
			return s[:cut] + trText("\n…（内容过长已截断显示）")
		}
		return s
	}
	for _, k := range []string{"command", "path", "url"} {
		if s, ok := req.Input[k].(string); ok && s != "" {
			return clip(s)
		}
	}
	if len(req.Input) == 0 {
		return ""
	}
	data, err := json.Marshal(req.Input)
	if err != nil {
		return ""
	}
	return clip(string(data))
}

// formDialogOptions 是技能/记忆「新建/编辑」表单浮层的参数集，按名传入提升可读性。
type formDialogOptions struct {
	open            *bool             // 浮层开关（Esc / 取消只收起，草稿保留）
	title           string            // 标题
	renderFields    func(*ui.Context) // 自定义字段区（nil = 只渲染正文框）
	body            *string           // 多行正文绑定
	bodyLabel       string            // 正文区标签
	bodyRequired    bool              // 正文是否必填：true 时标签前展示红色星号
	bodyPlaceholder string            // 正文占位文案
	errMsg          string            // 就地错误（空 = 不渲染）
	saving          bool              // 保存进行中：禁用保存按钮并展示进行态
	saveDisabled    bool              // 额外禁用保存（如编辑时正文尚未加载完成）
	onSave          func()            // 「保存」回调
}

// formDialog 渲染技能/记忆共用的「新建/编辑」表单浮层：
// 标题 + 自定义字段区 + 多行正文框 + 就地错误 + 取消/保存。
// Esc / 取消只收起并保留草稿，重开同一目标时恢复未保存内容。
// 面板样式统一经 frameDialog 渲染。
func (a *chatApp) formDialog(c *ui.Context, opts formDialogOptions) {
	frameDialog(c, opts.open, dialogLG, func() {
		t := c.Theme()
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			var close func()
			if !opts.saving {
				close = func() { *opts.open = false }
			}
			dialogHeader(c, opts.title, close)
			// 正文（字段 + 编辑框 + 报错）放进限高滚动区，底部按钮固定在滚动区外：
			// 小窗口或超长报错文本都不会把「取消/保存」挤出可视区域。
			scrollView(c).
				MaxHeight(dialogBodyMaxHeight(c)).Gap(sectionGap).Children(func() {
				if opts.renderFields != nil {
					opts.renderFields(c)
				}
				ui.Column(c).FillWidth().Gap(space6).Children(func() {
					formFieldLabel(c, opts.bodyLabel, opts.bodyRequired, fontSmall, 0)
					components.TextBox(c, opts.body, components.TextBoxOptions{Multiline: true}).
						Placeholder(opts.bodyPlaceholder).Height(220)
				})
				if opts.errMsg != "" {
					components.Text(c, opts.errMsg).FontSize(fontCaption).TextColor(t.Danger).Selectable()
				}
			})
			saveLabel := trText("保存")
			if opts.saving {
				saveLabel = trText("保存中…")
			}
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, disabled: opts.saving, onClick: func() {
					*opts.open = false
				}},
				dialogAction{label: saveLabel, variant: components.ButtonPrimary, disabled: opts.saving || opts.saveDisabled, onClick: opts.onSave},
			)
		})
	})
}
