package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend/memory"
)

// memoryBodyPlaceholder 是记忆为空时的灰色多行占位提示，按「偏好 / 约定 / 事实」举例；
// 仅作提示，不写入草稿、不落盘。
const memoryBodyPlaceholder = `- 偏好：回答先给结论、代码注释用中文、保持简洁
- 约定：本项目使用 Go，测试命令为 CGO_ENABLED=0 go test ./...
- 事实：数据库配置位于 config/config.yaml，服务默认监听 8080 端口

可按需要只写其中一类或自由记录。`

// memoryView 渲染记忆设定页：直接编辑单份 MEMORY.md（整份纯文本），
// 与人格页对称，保存后经后端原子写盘并刷新系统提示上下文，下一回合生效。
func (a *chatApp) memoryView(c *ui.Context) {
	t := c.Theme()
	dirty := a.memory.loaded && a.memory.draft != a.memory.content
	empty := strings.TrimSpace(a.memory.draft) == ""
	widePageLayout(c, func() {
		pageHeader(c, trText("记忆"), trText("编辑 MEMORY.md：记录长期偏好、项目约定与持久事实，每轮对话自动注入系统提示"), func() {
			label := trText("保存记忆")
			if a.memory.saving {
				label = trText("保存中…")
			}
			if btn := components.Button(c, label, components.ButtonPrimary).
				Disabled(!a.memory.loaded || a.memory.saving || !dirty); btn.Clicked() {
				a.saveMemory()
			}
		})

		// 记忆总开关关闭时顶部提示当前状态与恢复入口。
		if !a.snapshots.memoryEnabled {
			ui.Box(c).FillWidth().Padding(space10, space12).Radius(cardRadius).
				Background(t.Surface).Border(1, t.Warning).Children(func() {
				components.Text(c, trText("记忆功能已关闭")).FontSize(fontSmall).Bold().TextColor(t.Warning)
				components.Text(c, trText("自动注入与记忆读写工具均已停用；可在「设置 → 安全与隐私」中重新启用。")).
					FontSize(fontCaption).TextColor(t.TextMuted)
			})
		}

		settingsCard(c, func() {
			if !a.memory.loaded {
				components.Text(c, trText("正在加载记忆设定…")).FontSize(fontSmall).TextColor(t.TextMuted)
				return
			}
			components.Text(c, trText("写长期偏好、项目约定与持久事实，保持简短；留空保存可清除记忆设定。")).
				FontSize(fontCaption).TextColor(t.TextMuted)
			placeholder := trText(memoryBodyPlaceholder)
			if !empty {
				placeholder = ""
			}
			components.TextBox(c, &a.memory.draft, components.TextBoxOptions{Multiline: true}).
				Placeholder(placeholder).Height(380).FillWidth()
			components.Text(c, fmt.Sprintf(trText("最多 %d KB，重启与备份后仍保留；保存后下一回合生效。"), memory.MaxBytes/1024)).
				FontSize(fontCaption).TextColor(t.TextMuted)
		})
	})
}

// saveMemory 异步保存整份记忆：成功后同步已保存内容与草稿，
// 保存期间用户继续输入时保留新草稿；失败给出提示，不清空已保存内容。
func (a *chatApp) saveMemory() {
	if a.memory.saving || !a.memory.loaded {
		return
	}
	pending := a.memory.draft
	a.memory.saving = true
	var err error
	saved := pending
	runAsync(a, "ui.memorySave", func() {
		err = a.backend.WriteMemory(pending)
		if err == nil {
			saved = a.backend.GetMemory()
		}
	}, func() {
		a.memory.saving = false
		if err != nil {
			a.showNotice(trText("保存记忆设定失败：")+err.Error(), false)
			return
		}
		a.memory.content = saved
		if a.memory.draft == pending {
			a.memory.draft = saved
		}
		a.showNotice(trText("记忆设定已保存"), true)
		a.pollSnapshotsAsync()
	})
}
