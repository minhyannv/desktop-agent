package backend

import (
	"fmt"
	"strings"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
)

// FormatSessionMarkdown 把会话回合摘要渲染为可读 Markdown。
// 标题、用户输入、思考过程、工具调用、系统提示按回合时间线顺序展开，最后是最终回复；
// 失败/取消回合一并保留原因，便于复盘。
func FormatSessionMarkdown(title string, turns []TurnSummary) string {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "未命名会话"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", title)
	for _, t := range turns {
		for _, it := range t.Items {
			switch it.Kind {
			case TurnItemKindUser:
				if s := strings.TrimSpace(it.Text); s != "" {
					b.WriteString("## 用户\n\n")
					b.WriteString(s)
					b.WriteString("\n\n")
				}
			case TurnItemKindAssistant:
				if s := strings.TrimSpace(it.Text); s != "" {
					b.WriteString("### 助手\n\n")
					b.WriteString(s)
					b.WriteString("\n\n")
				}
			case TurnItemKindThinking:
				if s := strings.TrimSpace(it.Text); s != "" {
					b.WriteString("### 思考过程\n\n")
					b.WriteString(s)
					b.WriteString("\n\n")
				}
			case TurnItemKindNotice:
				if s := strings.TrimSpace(it.Text); s != "" {
					fmt.Fprintf(&b, "> 系统提示：%s\n\n", s)
				}
			case TurnItemKindTool:
				if it.Step == nil {
					continue
				}
				st := it.Step
				b.WriteString("### 工具调用\n\n")
				line := fmt.Sprintf("- `%s`", st.Action)
				if d := strings.TrimSpace(st.Detail); d != "" {
					line += " " + d
				}
				if st.Status != "" {
					line += "（" + st.Status + "）"
				}
				b.WriteString(line + "\n")
				if out := strings.TrimSpace(st.Output); out != "" {
					fmt.Fprintf(&b, "\n  ```text\n  %s\n  ```\n", strings.ReplaceAll(out, "\n", "\n  "))
				}
				b.WriteString("\n")
			}
		}
		if f := strings.TrimSpace(t.Final); f != "" {
			b.WriteString("### 助手\n\n")
			b.WriteString(f)
			b.WriteString("\n\n")
		}
		if t.Result != "" && t.Result != "done" {
			if e := strings.TrimSpace(t.Error); e != "" {
				fmt.Fprintf(&b, "> 回合结束（%s）：%s\n\n", t.Result, e)
			} else {
				fmt.Fprintf(&b, "> 回合结束（%s）\n\n", t.Result)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// ExportSession 把指定会话的全部回合导出为 Markdown，写入用户选定的目标路径。
// 会话可从历史列表任选（当前会话取内存态，其余读会话存储）；没有可导出回合时返回错误。
// 目标路径由保存对话框决定，不受数据根限制；对话可能含敏感信息，按 0600 原子写。
func (s *System) ExportSession(id, path string) error {
	if path == "" {
		return errcode.Errorf(errcode.ErrNoExportPathSpecified)
	}
	meta, ok := s.sessions.GetMeta(id)
	if !ok {
		return errcode.Errorf(errcode.ErrSessionDoesNotExist)
	}
	turns := s.HistoryTurns(id)
	if len(turns) == 0 {
		return errcode.Errorf(errcode.ErrThisSessionHasNoTurnsToExport)
	}
	title := meta.Title
	if err := fileutil.WriteFile(path, []byte(FormatSessionMarkdown(title, turns))); err != nil {
		s.logger().Warn("export session: write markdown failed", "path", path, "error", err)
		return errcode.Errorf(errcode.ErrFailedToSaveSessionFile, err)
	}
	s.logger().Info("session exported", "id", id, "path", path, "turns", len(turns))
	return nil
}
