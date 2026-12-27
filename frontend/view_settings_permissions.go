package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// permissionsPanel 渲染权限审批面板：工具审批（默认模式 + 按工具模式）与越界审批。
// 两组独立可叠加：工具设为「无需审批」时，越界访问仍按边界模式确认。
// 修改即时保存，下一次工具调用按新值判定；可配置工具含内置工具与 MCP 工具。
func (a *chatApp) permissionsPanel(c *ui.Context) {
	t := c.Theme()
	sel := &a.settings.permSel
	settingsCard(c, func() {
		components.Text(c, trText("权限审批")).FontSize(fontBody).Bold()
		components.Text(c, trText("「本会话审批」仅当前会话有效，同一操作只确认一次；任何弹窗都可临场选择「本会话允许」。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		components.Text(c, trText("定时任务无人值守，仅能执行「无需审批」的工具。")).
			FontSize(fontCaption).TextColor(t.TextMuted)

		components.Text(c, trText("工具审批")).FontSize(fontCaption).Bold()
		components.Text(c, trText("决定调用某个工具本身是否需要确认。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("默认审批")).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			defPtr := sel.ptr(backend.PermissionTargetDefault, a.settings.perm.Default)
			selDefault := permissionSelect(c, defPtr, false)
			selDefault.Trigger.Label(trText("默认审批")).Disabled(a.settings.permSaving)
			if selDefault.Changed() {
				a.savePermissionMode(backend.PermissionTargetDefault, *defPtr)
			}
			components.Text(c, trText("其余工具")).FontSize(fontCaption).TextColor(t.TextMuted)
		})

		// 按工具定制默认折叠，避免二十多个工具下拉把面板撑长；折叠时标出已单独配置数量。
		customCount := 0
		for _, name := range a.settings.perm.ToolNames {
			if strings.TrimSpace(a.settings.perm.Tools[name]) != "" {
				customCount++
			}
		}
		label := trText("按工具定制")
		if a.settings.permCustomOpen {
			label = trText("收起按工具定制")
		} else if customCount > 0 {
			label = fmt.Sprintf(trText("按工具定制（已配置 %d）"), customCount)
		}
		ui.Row(c).FillWidth().Wrap().Gap(controlGap).AlignItems(ui.Center).Children(func() {
			if btn := components.Button(c, label, components.ButtonGhost); btn.Clicked() {
				a.settings.permCustomOpen = !a.settings.permCustomOpen
			}
			components.Text(c, fmt.Sprintf(trText("共 %d 个可配置工具"), len(a.settings.perm.ToolNames))).
				FontSize(fontCaption).TextColor(t.TextMuted)
		})
		if a.settings.permCustomOpen {
			components.Text(c, trText("未单独配置的工具跟随「默认审批」；可逐个覆盖为「本会话审批」或「无需审批」。")).
				FontSize(fontCaption).TextColor(t.TextMuted)
			for _, name := range a.settings.perm.ToolNames {
				ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
					components.Text(c, name).FontSize(fontSmall).Grow(1).MinWidth(120)
					p := sel.ptr(name, a.settings.perm.Tools[name])
					selItem := permissionSelect(c, p, true)
					selItem.Trigger.Label(name + trText(" 审批")).Disabled(a.settings.permSaving)
					if selItem.Changed() {
						a.savePermissionMode(name, *p)
					}
				})
			}
		}

		components.Text(c, trText("越界审批")).FontSize(fontCaption).Bold()
		components.Text(c, trText("访问工作区外路径时额外适用；工具为「无需审批」时，越界仍需确认。")).
			FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("越界访问")).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			outPtr := sel.ptr(backend.PermissionTargetOutsideWorkspace, a.settings.perm.OutsideWorkspace)
			selOutside := permissionSelect(c, outPtr, false)
			selOutside.Trigger.Label(trText("越界访问")).Disabled(a.settings.permSaving)
			if selOutside.Changed() {
				a.savePermissionMode(backend.PermissionTargetOutsideWorkspace, *outPtr)
			}
			components.Text(c, trText("读写、拷贝、重定向到工作区外路径")).FontSize(fontCaption).TextColor(t.TextMuted)
		})

		statusLine(c, a.settings.permStatus, a.settings.permStatusOK, false)
	})
}

// permissionSelect 渲染审批模式下拉：inherit 为 true 时多一项「跟随默认」（值为空）。
func permissionSelect(c *ui.Context, value *string, inherit bool) *components.NativeSelectParts {
	options := []components.NativeSelectOption[string]{}
	if inherit {
		options = append(options, components.NativeSelectOption[string]{Value: "", Label: trText("跟随默认")})
	}
	options = append(options,
		components.NativeSelectOption[string]{Value: backend.PermissionModeAsk, Label: trText("每次审批")},
		components.NativeSelectOption[string]{Value: backend.PermissionModeSession, Label: trText("本会话审批")},
		components.NativeSelectOption[string]{Value: backend.PermissionModeAllow, Label: trText("无需审批")},
	)
	return components.NativeSelect(c, value, options)
}

// savePermissionMode 由 NativeSelect.Changed() 触发：后台异步写入权限配置，
// 成功同步 sent 与本地快照，失败把下拉拨回上次已提交值并就地显示错误。
func (a *chatApp) savePermissionMode(target, mode string) {
	prev := a.settings.permSel.sentVal(target)
	if a.settings.permSaving || mode == prev {
		if mode != prev {
			a.settings.permSel.rollback(target, prev)
		}
		return
	}
	a.settings.permSaving = true
	a.domains.perm.beginPending()
	var err error
	runAsync(a, "ui.permMode", func() { err = a.backend.SetPermissionMode(target, mode) }, func() {
		a.settings.permSaving = false
		a.domains.perm.settle(a.backend.StateVersion())
		if err != nil {
			a.settings.permSel.rollback(target, prev)
			setStatus(&a.settings.permStatus, &a.settings.permStatusOK, trText("保存失败：")+err.Error(), false)
		} else {
			a.settings.permSel.markSent(target, mode)
			switch target {
			case backend.PermissionTargetDefault:
				a.settings.perm.Default = mode
			case backend.PermissionTargetOutsideWorkspace:
				a.settings.perm.OutsideWorkspace = mode
			default:
				if a.settings.perm.Tools != nil {
					a.settings.perm.Tools[target] = mode
				}
			}
			setStatus(&a.settings.permStatus, &a.settings.permStatusOK, trText("已保存并写入配置文件，下一次工具调用生效"), true)
		}
		a.pollSnapshotsAsync()
	})
}

// permSelectValues 把审批配置快照转成下拉绑定值：两个全局对象 + 每个可配置工具
// （未单独配置的工具值为空，即跟随默认）。
func permSelectValues(p backend.PermissionSettings) map[string]string {
	on := make(map[string]string, len(p.ToolNames)+2)
	on[backend.PermissionTargetDefault] = p.Default
	on[backend.PermissionTargetOutsideWorkspace] = p.OutsideWorkspace
	for _, name := range p.ToolNames {
		on[name] = p.Tools[name]
	}
	return on
}
