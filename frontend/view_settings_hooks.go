package frontend

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/icons/lucide"

	"desktop-agent/backend"
)

// hookDraft 是 hook 新增/编辑表单的草稿：字段全部用字符串承载输入，
// 提交时统一校验并转为 backend.ScriptHookConfig。
type hookDraft struct {
	event     string
	command   string
	args      string // 空格分隔参数（含空格用引号，复用 splitArgs 解析）
	matcher   string // 工具事件的正则过滤
	shell     bool
	onFailure string // block / allow
	timeout   string // 超时秒数；空 = 默认 10
}

// hookEventOptions 是事件下拉选项：值用后端约定的事件名，标签补充语义说明。
var hookEventOptions = []components.NativeSelectOption[string]{
	{Value: "UserPromptSubmit", Label: "UserPromptSubmit · 提交用户输入（可拦截/注入上下文）"},
	{Value: "PreToolUse", Label: "PreToolUse · 工具调用前（可拦截/改写参数）"},
	{Value: "PostToolUse", Label: "PostToolUse · 工具调用后（可改写输出/反馈）"},
	{Value: "Stop", Label: "Stop · 回合结束（可要求继续）"},
	{Value: "SessionStart", Label: "SessionStart · 会话启动/压缩后（注入上下文）"},
	{Value: "SessionEnd", Label: "SessionEnd · 会话结束（观察）"},
	{Value: "PreCompact", Label: "PreCompact · 上下文压缩前（可给指引/阻止压缩）"},
	{Value: "SubagentStop", Label: "SubagentStop · 子代理结束（可要求继续）"},
}

// hookFailureOptions 是失败策略下拉选项。
var hookFailureOptions = []components.NativeSelectOption[string]{
	{Value: backend.ScriptHookFailureBlock, Label: "block（默认：失败/超时拦截）"},
	{Value: backend.ScriptHookFailureAllow, Label: "allow（失败/超时放行并告警）"},
}

// hooksPanel 渲染脚本 hooks 设置：已有 hook 列表、按需展开的新增表单与保存回执。
// 每次增删改都经 SetScriptHooks 整体落盘，下一次事件触发即生效，无需重启。
func (a *chatApp) hooksPanel(c *ui.Context) {
	t := c.Theme()
	settingsCard(c, func() {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "脚本 Hooks").FontSize(fontBody).Bold().Grow(1)
			label, variant := "新增 Hook", components.ButtonOutline
			if a.settings.hookAddOpen {
				label, variant = "收起", components.ButtonGhost
			}
			if btn := components.Button(c, label, variant); btn.Clicked() {
				a.settings.hookAddOpen = !a.settings.hookAddOpen
				if a.settings.hookAddOpen {
					a.settings.hookEditing = false // 新增与编辑互斥展开
					a.settings.hookEdit = hookDraft{}
					a.settings.hookEditErr = ""
					a.settings.hookAddErr = ""
					wasDefault := hookDraftIsDefault(a.settings.hookAdd)
					initHookDraftDefaults(&a.settings.hookAdd)
					if wasDefault {
						a.setSettingsBaseline("hooks") // 仅补默认值不算未保存修改
					}
				}
			}
		})
		components.Text(c, "在固定事件点同步运行外部脚本（stdin 传 JSON、stdout 返回决策），"+
			"保存后下一次事件触发即生效；内置权限与敏感词检查始终先执行，脚本无法绕过。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		if a.settings.hookAddOpen {
			a.hookForm(c, "新增 Hook", &a.settings.hookAdd, "添加", a.submitHookAdd, func() {
				a.settings.hookAddOpen = false
				a.settings.hookAddErr = ""
			}, a.settings.hookAddErr)
		}
		if len(a.settings.hooksDraft) == 0 && !a.settings.hookAddOpen {
			components.Text(c, "暂无脚本 hook，点击「新增 Hook」添加。").
				FontSize(fontCaption).TextColor(t.TextMuted)
		}
		for i, cfg := range a.settings.hooksDraft {
			a.hookCard(c, i, cfg)
		}
		statusLine(c, a.settings.hooksStatus, a.settings.hooksStatusOK, false)
	})
}

// hookCard 渲染单条 hook：摘要态展示事件/命令/关键参数与编辑、删除入口；
// 正在编辑该条时整卡替换为行内编辑表单。
func (a *chatApp) hookCard(c *ui.Context, i int, cfg backend.ScriptHookConfig) {
	if a.settings.hookEditing && a.settings.hookEditIdx == i {
		a.hookForm(c, "编辑 Hook #"+strconv.Itoa(i+1), &a.settings.hookEdit, "保存",
			a.submitHookEdit, a.cancelHookEdit, a.settings.hookEditErr)
		return
	}
	t := c.Theme()
	ui.Box(c).FillWidth().Padding(cardPadY, cardPadX).Radius(cardRadius).
		Background(t.Background.Mix(t.Text, .04)).Gap(space6).Children(func() {
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			components.Icon(c, lucide.Wrench()).Size(14, 14).TextColor(t.TextMuted)
			components.Badge(c, cfg.Event, components.BadgeOptions{Tone: components.BadgeAccent})
			if cfg.Shell {
				components.Badge(c, "shell", components.BadgeOptions{Tone: components.BadgeWarning})
			}
			ui.Box(c).Grow(1)
			cardMenuButton(c, func(m *ui.Menu) {
				if m.Item("编辑").Chosen() {
					a.startHookEdit(i)
				}
				if it := m.Item("删除").Danger(); it.Chosen() {
					a.askConfirm("删除 Hook",
						"将删除「"+cfg.Event+" · "+cfg.Command+"」这条 hook，此操作不可撤销。",
						"删除", func() { a.deleteHook(i) })
				}
			})
		})
		line := cfg.Command
		if len(cfg.Args) > 0 {
			line += " " + formatArgs(cfg.Args)
		}
		components.Text(c, line).FontSize(fontSmall).Selectable().Grow(1).MinWidth(0)
		var meta []string
		if cfg.Matcher != "" && cfg.Matcher != "*" {
			meta = append(meta, "匹配："+cfg.Matcher)
		}
		onFailure := cfg.OnFailure
		if onFailure == "" {
			onFailure = backend.ScriptHookFailureBlock
		}
		meta = append(meta, "失败策略："+onFailure)
		timeout := cfg.TimeoutSeconds
		if timeout <= 0 {
			timeout = backend.ScriptHookDefaultTimeoutSeconds
		}
		meta = append(meta, "超时："+strconv.Itoa(timeout)+"s")
		components.Text(c, strings.Join(meta, " · ")).FontSize(fontCaption).TextColor(t.TextMuted)
	})
}

// initHookDraftDefaults 为新 hook 草稿补齐默认事件与失败策略。
func initHookDraftDefaults(draft *hookDraft) {
	if draft.event == "" {
		draft.event = "PreToolUse"
	}
	if draft.onFailure == "" {
		draft.onFailure = backend.ScriptHookFailureBlock
	}
}

// hookDraftIsDefault 判断草稿是否尚未填写任何有效内容（仅默认值或全空）。
func hookDraftIsDefault(d hookDraft) bool {
	return (d.event == "" || d.event == "PreToolUse") &&
		(d.onFailure == "" || d.onFailure == backend.ScriptHookFailureBlock) &&
		d.command == "" && d.args == "" && d.matcher == "" && !d.shell && d.timeout == ""
}

// hookForm 渲染新增/编辑共用的 hook 表单：事件、命令、参数、匹配（仅工具事件）、
// Shell、失败策略与超时；错误就地展示，操作行带主操作与取消。
// 草稿默认值在打开表单（事件回调）时补齐，渲染阶段保持只读。
func (a *chatApp) hookForm(c *ui.Context, title string, draft *hookDraft, actionLabel string,
	onSave, onCancel func(), errText string) {
	t := c.Theme()
	ui.Box(c).FillWidth().Padding(cardPadY, cardPadX).Radius(cardRadius).
		Background(t.Background.Mix(t.Text, .04)).Gap(controlGap).Children(func() {
		components.Text(c, title).FontSize(fontBody).Bold()
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "事件").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			components.NativeSelect(c, &draft.event, hookEventOptions).Trigger.Label("Hook 事件")
		})
		settingsField(c, "命令", &draft.command, "可执行文件路径或命令（shell 模式为命令字符串）", false,
			"默认直接 exec 启动，不经过 shell；开启 Shell 后交给系统 shell 执行")
		settingsField(c, "参数", &draft.args, "空格分隔，含空格用引号", false,
			"传给可执行文件的参数；shell 模式下逐项加引号追加到命令后")
		if placeholder, tip := hookMatcherHint(draft.event); placeholder != "" {
			settingsField(c, "匹配", &draft.matcher, placeholder, false, tip)
		}
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "Shell").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			components.Switch(c, &draft.shell, "经系统 shell 执行",
				components.SwitchOptions{HideLabel: true, Compact: true})
			components.Text(c, "Windows 下 shell 参数不支持 % 与换行").
				FontSize(fontCaption).TextColor(t.TextMuted)
		})
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "失败策略").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			components.NativeSelect(c, &draft.onFailure, hookFailureOptions).Trigger.Label("Hook 失败策略")
			components.Text(c, "退出码 2 始终拦截").FontSize(fontCaption).TextColor(t.TextMuted)
		})
		settingsField(c, "超时(秒)", &draft.timeout,
			fmt.Sprintf("默认 %d，最大 %d", backend.ScriptHookDefaultTimeoutSeconds, backend.ScriptHookMaxTimeoutSeconds), false,
			"超过该秒数终止脚本，并按失败策略处理")
		if errText != "" {
			components.Text(c, "无法保存："+errText).FontSize(fontCaption).TextColor(t.Danger).Selectable()
		}
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, actionLabel, components.ButtonPrimary); btn.Clicked() {
				onSave()
			}
			if btn := components.Button(c, "取消", components.ButtonGhost); btn.Clicked() {
				onCancel()
			}
		})
	})
}

// hookMatcherHint 返回当前事件的 matcher 输入提示与说明；
// UserPromptSubmit / Stop 没有可匹配字段，返回空串表示不展示该输入框。
func hookMatcherHint(event string) (placeholder, tip string) {
	switch event {
	case "PreToolUse", "PostToolUse":
		return "工具名正则；空或 * 匹配全部", "匹配工具名（如 bash、read_file）"
	case "SessionStart":
		return "source 正则（startup/clear/resume/compact）", "匹配 SessionStart 的 source"
	case "SessionEnd":
		return "reason 正则（如 clear、prompt_input_exit）", "匹配 SessionEnd 的 reason"
	case "PreCompact":
		return "trigger 正则（manual / auto）", "匹配 PreCompact 的 trigger"
	case "SubagentStop":
		return "agent_type 正则；空或 * 匹配全部", "匹配 SubagentStop 的 agent_type"
	default:
		return "", ""
	}
}

// hookDraftFromConfig 把持久化配置回填为表单草稿（OnFailure 空值显示为默认 block）。
func hookDraftFromConfig(cfg backend.ScriptHookConfig) hookDraft {
	onFailure := cfg.OnFailure
	if onFailure == "" {
		onFailure = backend.ScriptHookFailureBlock
	}
	timeout := ""
	if cfg.TimeoutSeconds > 0 {
		timeout = strconv.Itoa(cfg.TimeoutSeconds)
	}
	return hookDraft{
		event:     cfg.Event,
		command:   cfg.Command,
		args:      formatArgs(cfg.Args),
		matcher:   cfg.Matcher,
		shell:     cfg.Shell,
		onFailure: onFailure,
		timeout:   timeout,
	}
}

// parseHookDraft 校验表单草稿并转为后端配置：空事件/空命令/非法 matcher 正则/
// 未知失败策略/非 1-300 的超时秒数均就地报错；平台相关限制（如 Windows shell
// 参数含 %）交给后端返回错误。
// 校验规则需与 backend/config/script_hooks.go normalizeScriptHook 保持一致：
// 前端负责即时提示且更严格（拒绝越界超时），后端负责最终兜底（越界收敛/默认）。
func parseHookDraft(d hookDraft) (backend.ScriptHookConfig, error) {
	event := strings.TrimSpace(d.event)
	if event == "" {
		return backend.ScriptHookConfig{}, fmt.Errorf("请选择事件")
	}
	command := strings.TrimSpace(d.command)
	if command == "" {
		return backend.ScriptHookConfig{}, fmt.Errorf("命令不能为空")
	}
	matcher := strings.TrimSpace(d.matcher)
	if matcher != "" && matcher != "*" {
		if _, err := regexp.Compile(matcher); err != nil {
			return backend.ScriptHookConfig{}, fmt.Errorf("匹配正则非法：%v", err)
		}
	}
	failure := backend.ScriptHookFailureBlock
	switch strings.TrimSpace(d.onFailure) {
	case "", backend.ScriptHookFailureBlock:
		failure = backend.ScriptHookFailureBlock
	case backend.ScriptHookFailureAllow:
		failure = backend.ScriptHookFailureAllow
	default:
		return backend.ScriptHookConfig{}, fmt.Errorf("未知失败策略 %q（支持 block / allow）", d.onFailure)
	}
	timeout := 0
	if s := strings.TrimSpace(d.timeout); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > backend.ScriptHookMaxTimeoutSeconds {
			return backend.ScriptHookConfig{}, fmt.Errorf("超时秒数必须是 1-%d 的数字，当前为 %q",
				backend.ScriptHookMaxTimeoutSeconds, d.timeout)
		}
		timeout = n
	}
	return backend.ScriptHookConfig{
		Event:          event,
		Command:        command,
		Args:           splitArgs(strings.TrimSpace(d.args)),
		Matcher:        matcher,
		Shell:          d.shell,
		OnFailure:      failure,
		TimeoutSeconds: timeout,
	}, nil
}

// startHookEdit 展开某条 hook 的行内编辑表单（与新增表单互斥）。
func (a *chatApp) startHookEdit(i int) {
	if i < 0 || i >= len(a.settings.hooksDraft) {
		return
	}
	a.settings.hookEditing = true
	a.settings.hookEditIdx = i
	a.settings.hookEdit = hookDraftFromConfig(a.settings.hooksDraft[i])
	a.settings.hookEditErr = ""
	a.settings.hookAddOpen = false
	a.settings.hookAdd = hookDraft{}
	a.settings.hookAddErr = ""
	a.setSettingsBaseline("hooks") // 打开编辑表单本身不算未保存修改
}

// cancelHookEdit 收起编辑表单并丢弃草稿与错误。
func (a *chatApp) cancelHookEdit() {
	a.settings.hookEditing = false
	a.settings.hookEdit = hookDraft{}
	a.settings.hookEditErr = ""
	a.setSettingsBaseline("hooks")
}

// syncHooks 用保存后的后端快照回填列表草稿并收起编辑态，同时写入回执。
func (a *chatApp) syncHooks(msg string, ok bool) {
	a.settings.hooksDraft = a.backend.ScriptHooks()
	a.settings.hookEditing = false
	a.settings.hookEdit = hookDraft{}
	a.settings.hookEditErr = ""
	a.settings.hooksStatus, a.settings.hooksStatusOK = msg, ok
	a.setSettingsBaseline("hooks")
}

// submitHookAdd 校验并追加一条 hook：后端失败保留表单草稿与错误，成功后收起并回填。
func (a *chatApp) submitHookAdd() {
	cfg, err := parseHookDraft(a.settings.hookAdd)
	if err != nil {
		a.settings.hookAddErr = err.Error()
		a.settings.hooksStatus = ""
		return
	}
	next := append(append([]backend.ScriptHookConfig(nil), a.settings.hooksDraft...), cfg)
	if err := a.backend.SetScriptHooks(next); err != nil {
		a.settings.hookAddErr = err.Error()
		a.settings.hooksStatus = ""
		return
	}
	a.settings.hookAdd = hookDraft{}
	a.settings.hookAddErr = ""
	a.settings.hookAddOpen = false
	a.syncHooks("已添加 hook（下一次事件触发生效）", true)
}

// submitHookEdit 校验并替换当前编辑的 hook：失败保留编辑态与草稿，成功后收起回填。
func (a *chatApp) submitHookEdit() {
	i := a.settings.hookEditIdx
	if !a.settings.hookEditing || i < 0 || i >= len(a.settings.hooksDraft) {
		return
	}
	cfg, err := parseHookDraft(a.settings.hookEdit)
	if err != nil {
		a.settings.hookEditErr = err.Error()
		a.settings.hooksStatus = ""
		return
	}
	next := append([]backend.ScriptHookConfig(nil), a.settings.hooksDraft...)
	next[i] = cfg
	if err := a.backend.SetScriptHooks(next); err != nil {
		a.settings.hookEditErr = err.Error()
		a.settings.hooksStatus = ""
		return
	}
	a.syncHooks("已保存 hook（下一次事件触发生效）", true)
}

// deleteHook 删除一条 hook 并整体写回；写盘失败保留原列表并给出失败回执。
func (a *chatApp) deleteHook(i int) {
	if i < 0 || i >= len(a.settings.hooksDraft) {
		return
	}
	next := make([]backend.ScriptHookConfig, 0, len(a.settings.hooksDraft)-1)
	next = append(next, a.settings.hooksDraft[:i]...)
	next = append(next, a.settings.hooksDraft[i+1:]...)
	if err := a.backend.SetScriptHooks(next); err != nil {
		a.settings.hooksStatus, a.settings.hooksStatusOK = "删除失败："+err.Error(), false
		return
	}
	a.syncHooks("已删除 hook", true)
}
