package frontend

import (
	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// permissionsPanel 渲染权限审批面板：工具调用审批（默认模式 + 按工具模式）与工作区边界审批。
// 两组独立可叠加：工具设为「无需审批」时，越界访问仍按边界模式确认。
// 修改即时保存，下一次工具调用按新值判定；可配置工具含内置工具与 MCP 工具。
func (a *chatApp) permissionsPanel(c *ui.Context) {
	t := c.Theme()
	sel := &a.settings.permSel
	settingsCard(c, func() {
		components.Text(c, "权限审批").FontSize(fontBody).Bold()
		components.Text(c, "每次审批：每次调用都确认；本会话审批：当前会话内同一操作确认一次；无需审批：直接放行。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		components.Text(c, "定时任务无人值守，无法弹窗确认，只能执行「无需审批」的工具。").
			FontSize(fontCaption).TextColor(t.TextMuted)

		components.Text(c, "工具调用审批").FontSize(fontCaption).Bold()
		components.Text(c, "决定调用某个工具本身是否需要确认。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "默认审批").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			permissionSelect(c, sel.ptr(backend.PermissionTargetDefault, a.settings.perm.Default), false).
				Trigger.Label("默认审批")
			components.Text(c, "未单独设置的工具").FontSize(fontCaption).TextColor(t.TextMuted)
		})
		for _, name := range a.settings.perm.ToolNames {
			ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
				components.Text(c, name).FontSize(fontSmall).Grow(1).MinWidth(120)
				permissionSelect(c, sel.ptr(name, a.settings.perm.Tools[name]), true).
					Trigger.Label(name + " 审批")
			})
			a.commitPermission(name)
		}
		a.commitPermission(backend.PermissionTargetDefault)

		components.Text(c, "工作区边界审批").FontSize(fontCaption).Bold()
		components.Text(c, "访问工作区外路径时叠加的一道闸门，与上面的工具审批叠加：工具即使「无需审批」，越界访问仍按此模式确认。").
			FontSize(fontCaption).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, "越过工作区").FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			permissionSelect(c, sel.ptr(backend.PermissionTargetOutsideWorkspace, a.settings.perm.OutsideWorkspace), false).
				Trigger.Label("越过工作区")
			components.Text(c, "读写、拷贝、重定向到工作区外路径").FontSize(fontCaption).TextColor(t.TextMuted)
		})
		a.commitPermission(backend.PermissionTargetOutsideWorkspace)

		statusLine(c, a.settings.permStatus, a.settings.permStatusOK, false)
	})
}

// permissionSelect 渲染审批模式下拉：inherit 为 true 时多一项「跟随默认」（值为空）。
func permissionSelect(c *ui.Context, value *string, inherit bool) *components.NativeSelectParts {
	options := []components.NativeSelectOption[string]{}
	if inherit {
		options = append(options, components.NativeSelectOption[string]{Value: "", Label: "跟随默认"})
	}
	options = append(options,
		components.NativeSelectOption[string]{Value: backend.PermissionModeAsk, Label: "每次审批"},
		components.NativeSelectOption[string]{Value: backend.PermissionModeSession, Label: "本会话审批"},
		components.NativeSelectOption[string]{Value: backend.PermissionModeAllow, Label: "无需审批"},
	)
	return components.NativeSelect(c, value, options)
}

// commitPermission 提交一个审批对象的模式变化，失败时就地给出回执。
func (a *chatApp) commitPermission(target string) {
	changed, err := a.settings.permSel.commit(target, func(mode string) error {
		return a.backend.SetPermissionMode(target, mode)
	})
	switch {
	case err != nil:
		setStatus(&a.settings.permStatus, &a.settings.permStatusOK, "保存失败："+err.Error(), false)
	case changed:
		setStatus(&a.settings.permStatus, &a.settings.permStatusOK, "已保存并写入配置文件，下一次工具调用生效", true)
	}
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
