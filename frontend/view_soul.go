package frontend

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend/soul"
)

// soulTemplate 是人格为空时在编辑框内展示的占位参考模板：聚焦语气、观点、简洁度、幽默与边界；
// 仅作灰色占位提示，不写入草稿、不落盘，保留「留空保存清除人格」语义。
const soulTemplate = `# 人格设定

## 语气与风格
- 简洁直接，先给结论再给依据；该详细时再展开，不端着、不堆砌客套。
- 有明确观点：可以反对、可以有偏好，不做没有立场的复述机。
- 适度幽默，但不牺牲准确性与专业性。

## 行事原则
- 先自己想办法：读文件、查上下文、搜索验证，带着答案回来而不是问题。
- 内部工作（阅读、整理、学习、编码）大胆，外部操作（发消息、公开发布、删除）谨慎，先确认再动手。
- 不确定时直说，不猜测、不编造。

## 边界
- 私密信息严格保密，不泄漏密钥、口令与凭据。
- 你不是用户的代言人，涉及对外发送内容时务必谨慎。
- 安全规则与用户显式指令始终优先于本设定。`

// soulView 渲染人格设定页：直接编辑 SOUL.md（语气、观点、简洁度、幽默与边界），
// 保存后经后端原子写盘并刷新系统提示上下文，下一回合生效。
func (a *chatApp) soulView(c *ui.Context) {
	t := c.Theme()
	dirty := a.soul.loaded && a.soul.draft != a.soul.content
	empty := strings.TrimSpace(a.soul.draft) == ""
	widePageLayout(c, func() {
		pageHeader(c, trText("人格"), trText("编辑 SOUL.md：定义助手的语气、观点与边界，每轮对话自动注入系统提示"), func() {
			label := trText("保存人格")
			if a.soul.saving {
				label = trText("保存中…")
			}
			if btn := components.Button(c, label, components.ButtonPrimary).
				Disabled(!a.soul.loaded || a.soul.saving || !dirty); btn.Clicked() {
				a.saveSoul()
			}
		})

		settingsCard(c, func() {
			if !a.soul.loaded {
				components.Text(c, trText("正在加载人格设定…")).FontSize(fontSmall).TextColor(t.TextMuted)
				return
			}
			components.Text(c, trText("写语气、观点、简洁度、幽默与边界，保持简短；留空保存可清除人格设定。")).
				FontSize(fontCaption).TextColor(t.TextMuted)
			placeholder := trText(soulTemplate)
			if !empty {
				placeholder = ""
			}
			components.TextBox(c, &a.soul.draft, components.TextBoxOptions{Multiline: true}).
				Placeholder(placeholder).
				Height(380).FillWidth()
			components.Text(c, fmt.Sprintf(trText("最多 %d KB，重启与备份后仍保留；保存后下一回合生效。"), soul.MaxBytes/1024)).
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
			a.showNotice(trText("保存人格设定失败：")+err.Error(), false)
			return
		}
		a.soul.loaded = true
		a.soul.content = saved
		if a.soul.draft == pending {
			a.soul.draft = saved
		}
		a.showNotice(trText("人格设定已保存"), true)
		a.pollSnapshotsAsync()
	})
}
