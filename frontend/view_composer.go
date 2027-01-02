package frontend

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/components/chat"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
	"desktop-agent/backend/errcode"
)

// formatContextWindowTokens 把上下文窗口 token 数格式化为紧凑展示（65536 → 64k）。
func formatContextWindowTokens(window int) string {
	if window >= 1024*1024 && window%(1024*1024) == 0 {
		return fmt.Sprintf("%dM", window/(1024*1024))
	}
	if window > 0 && window%1024 == 0 {
		return fmt.Sprintf("%dk", window/1024)
	}
	return fmt.Sprintf("%dk", (window+500)/1000)
}

// activeContextWindowTokens 返回前端可推导的当前模型上下文窗口：
// 优先使用后端快照里的生效窗口；尚未创建运行时（新会话）时回落到当前模型配置。
func (a *chatApp) activeContextWindowTokens() int {
	if w := a.chat.ctxUsage.ContextWindow; w > 0 {
		return w
	}
	for _, m := range a.model.models {
		if m.Name == a.model.activeModel && !m.Disabled {
			if m.ContextWindow > 0 {
				return m.ContextWindow
			}
			return defaultModelContextWindow
		}
	}
	if a.model.activeModel == "" {
		return 0
	}
	return defaultModelContextWindow
}

// contextMeter 渲染 Composer 尾部、发送按钮左侧的紧凑上下文占用环。
// 悬浮/点击可看精确估算 token、上下文窗口大小与百分比，不再占用输入框下方的整行高度。
// 新会话尚未产生占用时也展示 0 占用与窗口大小，不依赖是否输入过内容。
func (a *chatApp) contextMeter(c *ui.Context) {
	u := a.chat.ctxUsage
	window := a.activeContextWindowTokens()
	if window <= 0 {
		return
	}
	tokens := fmt.Sprintf("%d", u.Tokens)
	if u.Tokens >= 1000 {
		tokens = fmt.Sprintf("%.1fk", float64(u.Tokens)/1000)
	}
	used := tokens
	if u.Tokens > 0 {
		used = "~" + used
	}
	windowLabel := formatContextWindowTokens(window)
	value := trTextf("%s / %s tokens（%d%%）", used, windowLabel, u.Percent)
	tooltip := trTextf("上下文 %s / %s tokens（%d%%）", used, windowLabel, u.Percent)
	if u.Compacting || a.chat.compactingNow {
		// 压缩事件即时置位，短压缩也能让上下文占用环显示压缩中。
		tooltip = trText("正在压缩上下文… ") + tooltip
	}
	chat.ContextMeter(c.Key("context-meter"), &a.chat.ctxMeter, chat.ContextMeterOptions{
		Label:    tooltip,
		Tooltip:  tooltip,
		Title:    trText("上下文占用"),
		Value:    value,
		Fraction: float64(u.Percent) / 100,
	})
}

// modelSupportsVision 报告当前会话生效模型是否声明支持图片输入（支持视觉）。
func (a *chatApp) modelSupportsVision() bool {
	for _, m := range a.model.models {
		if m.Name == a.model.activeModel {
			return !m.Disabled && m.Vision
		}
	}
	return false
}

// composerAccessory 渲染输入框底部左侧的图片按钮与模型选择器。
// 当前模型不支持图片输入时直接禁用图片按钮，避免用户添加后又被拒绝或静默丢弃。
func (a *chatApp) composerAccessory(c *ui.Context) {
	disabled := a.runningNow()
	vision := a.modelSupportsVision()
	ui.Row(c).AlignItems(ui.Center).Gap(space2).MinWidth(0).Children(func() {
		imgBtn := components.IconButton(c, lucide.ImagePlus(), trText("添加图片"), components.IconButtonCompact).
			Disabled(disabled || !vision)
		if !vision {
			imgBtn = imgBtn.Tooltip(trText("当前模型不支持图片输入，请切换支持视觉的模型"))
		}
		if imgBtn.Clicked() {
			a.pickImages()
		}
		a.modelPickerView(c)
		a.workspaceLocation(c)
	})
}

// composerAttachments 渲染 Composer 上方的待发送附件列表。
func (a *chatApp) composerAttachments(c *ui.Context) {
	for i, p := range a.pendingFiles {
		i, p := i, p
		name := filepath.Base(p)
		res := chat.Attachment(c, chat.AttachmentOptions{
			Label:       name,
			RemoveLabel: trText("移除图片"),
			Icon:        lucide.Image,
		})
		if res.Remove {
			a.pendingFiles = append(a.pendingFiles[:i], a.pendingFiles[i+1:]...)
		}
	}
	// Composer 自身只在文本非空时启用发送；仅带图片、没有文字时直接提供
	// 「发送图片」按钮，交互意图明确，也不依赖往草稿里塞不可见字符。
	if strings.TrimSpace(a.draft) == "" && !a.runningNow() {
		if btn := components.Button(c, trText("发送图片"), components.ButtonPrimary); btn.Clicked() {
			a.send()
		}
	}
}

// pickImages 只筛选支持的图片格式。
func (a *chatApp) pickImages() {
	a.pickFiles("ui.pickImages", trText("添加图片"), []mygo.FileFilter{{
		Name:       trText("图片"),
		Extensions: []string{"png", "jpg", "jpeg", "webp", "gif", "bmp"},
	}})
}

const maxPendingFiles = 8

// defaultModelContextWindow 与后端 config.DefaultModelContextWindow 保持一致，
// 用于后端快照未携带上下文窗口时的展示兜底。
const defaultModelContextWindow = 65536

// isImageAttachmentExt 判断路径是否属于支持的图片扩展名。
func isImageAttachmentExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
		return true
	}
	return false
}

func (a *chatApp) pickFiles(task, title string, filters []mygo.FileFilter) {
	chooseOpenPathsAsync(a, task, mygo.OpenDialogOptions{
		Title:    title,
		Multiple: true,
		Filters:  filters,
	}, func(paths []string, err error) {
		if err != nil {
			a.showNotice(trText("打开文件选择框失败：")+trErr(err), false)
			return
		}
		if parts := a.addPendingFiles(paths); len(parts) > 0 {
			a.showNotice(strings.Join(parts, trText("；")), false)
		}
	})
}

// addPendingFiles 把系统文件框选择的路径加入待发送图片列表（非图片直接忽略），
// 返回需要提示用户的问题（数量超限或模型不支持视觉等）。
// 当前模型不支持视觉时不接收任何图片，直接说明原因。
func (a *chatApp) addPendingFiles(paths []string) []string {
	hasImage := false
	for _, p := range paths {
		if p != "" && isImageAttachmentExt(p) {
			hasImage = true
			break
		}
	}
	if hasImage && !a.modelSupportsVision() {
		return []string{trText("当前模型未启用视觉输入，无法添加图片附件")}
	}
	overflow := false
	for _, p := range paths {
		if p == "" || !isImageAttachmentExt(p) {
			continue
		}
		if len(a.pendingFiles) >= maxPendingFiles {
			overflow = true
			continue
		}
		dup := false
		for _, old := range a.pendingFiles {
			if old == p {
				dup = true
				break
			}
		}
		if !dup {
			a.pendingFiles = append(a.pendingFiles, p)
		}
	}
	var parts []string
	if overflow {
		parts = append(parts, fmt.Sprintf(trText("图片最多 %d 个，已忽略超出部分"), maxPendingFiles))
	}
	parts = append(parts, a.attachmentCapabilityWarnings()...)
	return parts
}

// attachmentCapabilityWarnings 返回当前模型不支持已选图片能力时的阻断提示。
func (a *chatApp) attachmentCapabilityWarnings() []string {
	if len(a.pendingFiles) == 0 || a.modelSupportsVision() {
		return nil
	}
	return []string{trText("当前模型未启用视觉输入，请移除图片或切换支持视觉的模型后再发送")}
}

// warnAttachmentSupport 在添加图片或切换模型后提示当前模型不支持的视觉能力。
func (a *chatApp) warnAttachmentSupport() bool {
	warnings := a.attachmentCapabilityWarnings()
	if len(warnings) == 0 {
		return false
	}
	a.showNotice(strings.Join(warnings, trText("；")), false)
	return true
}

// modelPickerView 渲染输入框卡片左下角的模型选择器（Composer.Accessory）。
// 选中即写盘并热切换；回合进行中也能切，但当前回合仍使用回合开头绑定的模型。
func (a *chatApp) modelPickerView(c *ui.Context) {
	label := trText("模型：") + modelOptionLabel(a.model.activeModel, a.model.defaultModel)
	if a.model.activeModel == "" {
		label = trText("选择模型")
	} else if a.model.defaultModel != "" && a.model.activeModel != a.model.defaultModel {
		// 当前会话单独切过模型：明确标出这是会话覆盖，不是全局默认模型。
		label = trText("本会话：") + a.model.activeModel
	}
	// 兜底提示：当前生效模型已不在配置列表（例如配置被外部改动），
	// 正常经设置页删除时后端会回落到有效默认模型，不会走到这里。
	if a.model.activeModel != "" && !modelConfigured(a.model.models, a.model.activeModel) {
		label += trText("（未配置）")
	}
	health := make(map[string]backend.ModelHealthInfo, len(a.snapshots.modelHealth))
	for _, h := range a.snapshots.modelHealth {
		health[h.Name] = h
	}
	opts := make([]chat.Option, 0, len(a.model.models))
	for _, m := range a.model.models {
		if m.Disabled {
			continue
		}
		label := m.Name
		if m.ModelID != "" && m.ModelID != m.Name {
			label += " (" + m.ModelID + ")"
		}
		detail := ""
		if m.Vision {
			detail = trText("视觉")
		}
		if m.Name == a.model.defaultModel {
			label += trText(" · 默认")
		}
		if h, ok := health[m.Name]; ok && h.Unavailable {
			label += trText(" · 暂不可用")
		}
		opts = append(opts, chat.Option{ID: m.Name, Label: label, Detail: detail})
	}
	res := chat.Picker(c, &a.model.modelPicker, chat.PickerOptions{
		Label:       label,
		Options:     opts,
		Selected:    a.model.activeModel,
		Width:       288,
		SearchLabel: trText("搜索模型"),
		EmptyText:   trText("尚未配置模型，请到设置中添加"),
	})
	if res.Chosen != "" && res.Chosen != a.model.activeModel {
		a.selectModel(res.Chosen)
	}
}

// selectModel 切换当前模型：失败给出明确原因，成功即时同步 UI 并回读确认。
func (a *chatApp) selectModel(name string) {
	sessionID := a.session.sessionID
	if sessionID == "" {
		a.showNotice(trText("请先新建任务"), false)
		return
	}
	if err := a.backend.SetSessionModel(sessionID, name); err != nil {
		a.showNotice(trText("切换模型失败：")+trErr(err), false)
		return
	}
	a.syncConfigNow()
	if !a.warnAttachmentSupport() {
		if a.runningNow() {
			a.showNotice(trText("已切换到 ")+name+trText("，当前回合继续用原模型，下一回合生效"), true)
		} else {
			a.showNotice(trText("已切换模型：")+name, true)
		}
	}
}

// composer 渲染输入区：onevra Composer（Enter 发送 / Shift+Enter 换行）。
// Accessory 插槽放模型选择器（卡片底部左侧）；上下文占用环放在 Trailing
// 插槽（发送/停止按钮左侧）；回合运行中显示 Stop，此时有草稿仍显示发送按钮
// （Enter 进入排队，等待当前回合下一步生效）。
func (a *chatApp) composer(c *ui.Context) {
	placeholder, sendLabel := trText("输入消息"), trText("发送")
	opts := chat.ComposerOptions{
		Label:       trText("消息"),
		Placeholder: placeholder,
		SendLabel:   sendLabel,
		StopLabel:   trText("停止"),
		Running:     a.runningNow(),
		Accessory:   a.composerAccessory,
		Trailing:    a.contextMeter,
	}
	if len(a.pendingFiles) > 0 {
		opts.Attachments = a.composerAttachments
	}
	// 草稿原样交给 Composer；仅附件无文本时的发送入口由 composerAttachments
	// 里的「发送图片」按钮提供（不再往草稿注入零宽占位符）。
	draft := a.draft
	res := chat.Composer(c, &draft, opts)
	a.draft = draft
	if res.Send {
		a.send()
	}
	if res.Stop {
		a.backend.Cancel(a.session.sessionID)
	}
}

// sendQueuedTextNow 立即发送某条排队消息：从后端引导队列摘出该条目并中断
// 当前回合，作为新回合提交；已生效的条目由旧回合正常接收，不会重复发送。
func (a *chatApp) sendQueuedTextNow(text string) {
	if !a.runningNow() {
		return
	}
	tr := a.liveTurn()
	if tr == nil || len(tr.queued) == 0 {
		return
	}
	if a.submitting {
		a.showNotice(trText("正在处理上一条带附件的消息，请稍候再发送"), false)
		return
	}
	if a.chat.handoffTurn != nil {
		a.showNotice(trText("正在中断当前回合并等待发送，请稍候…"), false)
		return
	}
	taken, err := a.backend.SendQueuedNow(a.session.sessionID, []string{text})
	if err != nil {
		a.showNotice(trText("立即发送失败：")+trErr(err), false)
		return
	}
	if len(taken) == 0 {
		return
	}
	for _, t := range taken {
		tr.dequeueInput(t)
	}
	a.appendHandoffTurn(strings.Join(taken, "\n\n"))
	a.showNotice(trText("已中断当前回合，正在立即发送排队消息"), true)
}

// steerTurn 把用户补充消息作为引导插入当前回合（steering）：斜杠指令展开由后端完成，
// 展示与落盘保留用户原始输入；提交成功先进入排队态，等后端 EventTurnInput 在生效位置
// 落成普通用户气泡；失败返回原因，由调用方保留草稿并提示。
func (a *chatApp) steerTurn(text string) error {
	if err := a.backend.Steer(a.session.sessionID, text); err != nil {
		return err
	}
	if tr := a.liveTurn(); tr != nil {
		tr.queued = append(tr.queued, text)
	}
	return nil
}

// dequeueInput 移除一条已生效的排队输入；找不到时保留其它排队项。
func (tr *turnRecord) dequeueInput(text string) {
	for i, q := range tr.queued {
		if q == text {
			tr.queued = append(tr.queued[:i], tr.queued[i+1:]...)
			return
		}
	}
}

// submitTextOnly 只提交文本（不携带待发送附件），用于快速提问等无附件入口。
// 成功时追加本地 Waiting 回合卡；失败返回可直接展示的原因（如引擎忙）。
func (a *chatApp) submitTextOnly(text string) error {
	if !a.hasSession(a.session.sessionID) {
		return errcode.New(errcode.ErrNoActiveSession)
	}
	sessionID := a.session.sessionID
	if !a.backend.Submit(sessionID, text) {
		return backend.ErrTurnBusy
	}
	a.session.running[sessionID] = true
	delete(a.session.unread, sessionID)
	a.appendTurn(text, chat.Waiting)
	return nil
}

// rollbackTurn 撤销刚追加、尚未提交成功的 Waiting 回合卡（主线程调用）。
func (a *chatApp) rollbackTurn(tr *turnRecord) {
	if tr == nil {
		return
	}
	for i := len(a.chat.entries) - 1; i >= 0; i-- {
		if a.chat.entries[i].turn == tr {
			a.chat.entries = append(a.chat.entries[:i], a.chat.entries[i+1:]...)
			break
		}
	}
	if a.chat.currentTurn == tr {
		a.chat.currentTurn = nil
	}
}

// samePaths 判断两个路径切片是否逐项相同（忽略顺序无关的细节，只做快照比较）。
func samePaths(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// slashHint 在输入框上方展示匹配的斜杠指令建议（点击填入指令名）。
func (a *chatApp) slashHint(c *ui.Context) {
	draft := strings.TrimSpace(a.draft)
	if !strings.HasPrefix(draft, "/") || len(a.snapshots.slashCommands) == 0 {
		return
	}
	token := draft[1:]
	if strings.ContainsAny(token, " \t") {
		return // 已开始输入参数，不再占位提示
	}
	var matched []backend.SlashCommandInfo
	for _, cmd := range a.snapshots.slashCommands {
		if strings.HasPrefix(cmd.Name, token) {
			matched = append(matched, cmd)
		}
	}
	if len(matched) == 0 {
		return
	}
	t := c.Theme()
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(space8).Children(func() {
		components.Text(c, trText("指令：")).FontSize(fontCaption).TextColor(t.TextMuted)
		for _, cmd := range matched {
			name := "/" + cmd.Name
			label := name
			if cmd.Description != "" {
				label += " · " + cmd.Description
			}
			if components.Button(c, label, components.ButtonOutline).Clicked() {
				a.draft = name + " "
			}
		}
	})
}

// send 由输入框 Enter、发送按钮或欢迎页 chip 触发（主线程）。
// 提交成功后追加一个 Waiting 状态的回合记录，后续事件由 handleEvent 归属到该回合。
// 发送即收起历史抽屉：新消息的回合流紧接着就要渲染，抽屉遮在上面没有意义。
// 带图片附件时读盘/校验/base64 编码（最多 20MB）放在后台线程，失败时展示后端给的具体原因。
func (a *chatApp) send() {
	text := strings.TrimSpace(a.draft)
	hasFiles := len(a.pendingFiles) > 0
	if text == "" && !hasFiles {
		return
	}
	if hasFiles && !a.modelSupportsVision() {
		a.showNotice(trText("当前模型未启用视觉输入，请移除图片或切换支持视觉的模型后再发送"), false)
		return
	}
	if !a.hasSession(a.session.sessionID) {
		a.showNotice(trText("请先选择或新建任务"), false)
		return
	}
	sessionID := a.session.sessionID
	// 带附件的后台提交尚未返回时，回合卡已先放进去（runningNow 为 true），
	// 必须在 steer 分支之前拦住，否则会误走「插入当前回合」并收到后端报错。
	if a.submitting {
		a.showNotice(trText("正在处理上一条带附件的消息，请稍候再发送"), false)
		return
	}
	if a.runningNow() {
		if hasFiles {
			a.showNotice(trText("回合运行中不支持附件，请等待结束或移除附件"), false)
			return
		}
		if err := a.steerTurn(text); err != nil {
			a.showNotice(trText("插入当前回合失败：")+trErr(err), false)
			return
		}
		a.draft = ""
		return
	}
	files := append([]string(nil), a.pendingFiles...)
	draftBefore := a.draft
	// 先放 Waiting 回合卡再提交：后台提交期间到达的事件可能早于完成回调，
	// 回合卡必须已存在才能被 handleEvent 正确归属；提交失败时回滚这张卡。
	tr := a.appendTurn(text, chat.Waiting)
	tr.files = append([]string(nil), files...)

	submit := func() error {
		if len(files) > 0 {
			return a.backend.SubmitWithFiles(sessionID, text, files)
		}
		if !a.backend.Submit(sessionID, text) {
			return backend.ErrTurnBusy
		}
		return nil
	}
	if len(files) == 0 {
		if err := submit(); err != nil {
			a.rollbackTurn(tr)
			a.showNotice(trText("提交失败：")+trErr(err), false)
			return
		}
		a.session.running[sessionID] = true
		delete(a.session.unread, sessionID)
		a.draft = ""
		return
	}

	a.submitting = true
	var submitErr error
	runAsync(a, "ui.submitTurn", func() {
		submitErr = submit()
	}, func() {
		a.finishAttachmentSubmit(sessionID, draftBefore, files, tr, submitErr)
	})
}

// finishAttachmentSubmit 是带附件后台提交完成后的主线程收尾：复位 submitting、
// 失败时回滚 Waiting 回合卡并提示原因、成功时清理与提交快照一致的草稿与附件；
// 后台读图期间用户切换了会话时不触碰新会话输入区，但要清掉旧会话里
// 本次已成功提交内容的暂存草稿，避免切回旧会话时已发送内容又变回未发送草稿。
func (a *chatApp) finishAttachmentSubmit(originSession, draftBefore string, files []string, tr *turnRecord, submitErr error) {
	a.submitting = false
	if submitErr != nil {
		// 回滚目标是发起提交的会话视图（后台读图期间用户可能已切到别的会话）。
		v := a.viewFor(originSession)
		prev := a.chat
		a.chat = v
		a.rollbackTurn(tr)
		a.chat = prev
		if a.session.sessionID == originSession {
			a.showNotice(trText("提交失败：")+trErr(submitErr), false)
		}
		return
	}
	a.session.running[originSession] = true
	delete(a.session.unread, originSession)
	if a.session.sessionID != originSession {
		if submitErr == nil && a.session.drafts != nil {
			if d, ok := a.session.drafts[originSession]; ok && d.text == draftBefore && samePaths(d.files, files) {
				delete(a.session.drafts, originSession)
			}
		}
		return
	}
	// 后台读图期间用户可能继续编辑草稿或增删附件：仅在未被改动时清空，避免吞掉新输入。
	if a.draft == draftBefore {
		a.draft = ""
	}
	if samePaths(a.pendingFiles, files) {
		a.pendingFiles = nil
	}
}
