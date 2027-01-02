package frontend

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"
)

// toolHasConfig 报告内置工具是否有独立配置弹窗。
func toolHasConfig(tool string) bool {
	return tool == "send_email" || tool == "web_search"
}

// openToolConfig 打开指定内置工具的配置弹窗，并从后端重新载入最新草稿。
func (a *chatApp) openToolConfig(tool string) {
	if !toolHasConfig(tool) || a.rejectOtherOrdinaryDialog(dialogToolConfig) {
		return
	}
	cfg := a.backend.Config()
	switch tool {
	case "send_email":
		a.settings.smtpDraft = cfg.SMTP
		a.settings.smtpPortDraft = fmt.Sprint(cfg.SMTP.Port)
		a.settings.smtpTestTo = ""
		a.settings.smtpStatus = ""
		a.settings.smtpStatusOK = false
	case "web_search":
		a.settings.webSearchDraft = cfg.WebSearch
		a.settings.webSearchResultsDraft = fmt.Sprint(cfg.WebSearch.MaxResults)
		a.settings.wsStatus = ""
		a.settings.wsStatusOK = false
	}
	a.toolPanel.configTool = tool
	a.toolPanel.configOpen = true
}

// closeToolConfig 关闭工具配置弹窗；草稿在下次打开时重新从后端载入。
func (a *chatApp) closeToolConfig() {
	a.toolPanel.configOpen = false
	a.toolPanel.configTool = ""
}

// toolConfigDialog 渲染内置工具配置弹窗：统一标题、限高滚动字段区与取消/保存操作。
func (a *chatApp) toolConfigDialog(c *ui.Context) {
	tool := a.toolPanel.configTool
	if !a.toolPanel.configOpen || !toolHasConfig(tool) {
		return
	}
	title := trText("配置") + " " + tool
	closeDialog := a.closeToolConfig
	dlg := frameDialog(c, &a.toolPanel.configOpen, dialogLG, func() {
		ui.Column(c).FillWidth().Gap(sectionGap).Children(func() {
			dialogHeader(c, title, closeDialog)
			scrollView(c).
				MaxHeight(dialogBodyMaxHeight(c)).Gap(space12).Children(func() {
				switch tool {
				case "send_email":
					a.smtpConfigFields(c)
				case "web_search":
					a.webSearchConfigFields(c)
				}
			})
			dialogActions(c,
				dialogAction{label: trText("取消"), variant: components.ButtonOutline, onClick: closeDialog},
				dialogAction{label: trText("保存"), variant: components.ButtonPrimary, onClick: func() {
					ok := false
					switch tool {
					case "send_email":
						ok = a.saveSMTP()
					case "web_search":
						ok = a.saveWebSearch()
					}
					if !ok {
						return
					}
					msg := a.settings.smtpStatus
					if tool == "web_search" {
						msg = a.settings.wsStatus
					}
					closeDialog()
					if msg != "" {
						a.showNotice(msg, true)
					}
				}},
			)
		})
	})
	// Esc / 点遮罩关闭时同步清理目标工具，避免残留上次配置对象。
	if dlg.Dismissed() {
		a.toolPanel.configTool = ""
	}
}
