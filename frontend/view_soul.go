package frontend

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend/soul"
)

// soulView 渲染人格设定页：直接编辑 SOUL.md（语气、观点、简洁度、幽默与边界），
// 保存后经后端原子写盘并刷新系统提示上下文，下一回合生效。
func (a *chatApp) soulView(c *ui.Context) {
	t := c.Theme()
	dirty := a.soul.loaded && a.soul.draft != a.soul.content
	widePageLayout(c, func() {
		pageHeader(c, "人格", "编辑 SOUL.md：定义助手的语气、观点与边界，每轮对话自动注入系统提示", func() {
			label := "保存人格"
			if a.soul.saving {
				label = "保存中…"
			}
			if btn := components.Button(c, label, components.ButtonPrimary).
				Disabled(!a.soul.loaded || a.soul.saving || !dirty); btn.Clicked() {
				a.saveSoul()
			}
		})

		settingsCard(c, func() {
			if !a.soul.loaded {
				components.Text(c, "正在加载人格设定…").FontSize(fontSmall).TextColor(t.TextMuted)
				return
			}
			components.Text(c, "参考 OpenClaw 的 SOUL.md：写语气、观点、简洁度、幽默与边界，保持简短；留空保存可清除人格设定。").
				FontSize(fontCaption).TextColor(t.TextMuted)
			components.TextBox(c, &a.soul.draft, components.TextBoxOptions{Multiline: true}).
				Placeholder("例如：语气简洁直接，先给结论；有明确观点；不确定时直说。").
				Height(380).FillWidth()
			components.Text(c, fmt.Sprintf("最多 %d KB，重启与备份后仍保留；保存时自动遮蔽凭据形态。", soul.MaxBytes/1024)).
				FontSize(fontCaption).TextColor(t.TextMuted)
		})
	})
}

// saveSoul 异步保存人格设定：成功后同步已保存内容与草稿，
// 保存期间用户继续输入时保留新草稿；失败给出提示，不清空已保存内容。
func (a *chatApp) saveSoul() {
	if a.soul.saving || !a.soul.loaded {
		return
	}
	pending := a.soul.draft
	a.soul.saving = true
	var err error
	saved := pending
	runAsync(a, "ui.soulSave", func() {
		err = a.backend.WriteSoul(pending)
		if err == nil {
			saved = a.backend.GetSoul()
		}
	}, func() {
		a.soul.saving = false
		if err != nil {
			a.showNotice("保存人格设定失败："+err.Error(), false)
			return
		}
		a.soul.loaded = true
		a.soul.content = saved
		if a.soul.draft == pending {
			a.soul.draft = saved
		}
		a.showNotice("人格设定已保存", true)
		a.pollSnapshotsAsync()
	})
}
