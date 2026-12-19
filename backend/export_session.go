package backend

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"desktop-agent/backend/fileutil"
)

// FormatSessionMarkdown 把会话回合摘要渲染为可读 Markdown。
// 标题、提示词、运行中补充、思考过程、工具步骤与最终回复按时间顺序展开；
// 失败/取消回合一并保留原因，便于复盘。
func FormatSessionMarkdown(title string, turns []TurnSummary) string {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "未命名会话"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", title)
	for _, t := range turns {
		b.WriteString("## 用户\n\n")
		b.WriteString(strings.TrimSpace(t.Prompt))
		b.WriteString("\n\n")
		for _, s := range t.Steers {
			fmt.Fprintf(&b, "> 运行中补充：%s\n\n", strings.TrimSpace(s))
		}
		for _, n := range t.Notices {
			fmt.Fprintf(&b, "> 系统提示：%s\n\n", strings.TrimSpace(n))
		}
		if th := strings.TrimSpace(t.Thinking); th != "" {
			b.WriteString("### 思考过程\n\n")
			b.WriteString(th)
			b.WriteString("\n\n")
		}
		if len(t.Steps) > 0 {
			b.WriteString("### 工具调用\n\n")
			for _, st := range t.Steps {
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
			}
			b.WriteString("\n")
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

// ExportSession 把当前会话的全部回合导出为 Markdown，写入数据根
// exports/session-<时间戳>.md，返回文件路径。对话可能含敏感信息，
// 按 0600 落盘且不写进用户工作区；没有回合时返回明确错误。
func (s *System) ExportSession() (string, error) {
	turns := s.HistoryTurns()
	if len(turns) == 0 {
		return "", fmt.Errorf("当前会话没有可导出的回合")
	}
	title := ""
	if id := s.SessionID(); id != "" {
		for _, m := range s.ListSessions() {
			if m.ID == id {
				title = m.Title
				break
			}
		}
	}
	dir := filepath.Join(s.dataDir, "exports")
	if err := fileutil.MkdirAll(dir); err != nil {
		slog.Warn("export session: create export dir failed", "dir", dir, "error", err)
		return "", fmt.Errorf("创建导出目录失败：%w", err)
	}
	name := fmt.Sprintf("session-%s.md", time.Now().Format("20060102-150405-000"))
	path := filepath.Join(dir, name)
	if err := fileutil.WriteFile(path, []byte(FormatSessionMarkdown(title, turns))); err != nil {
		slog.Warn("export session: write markdown failed", "path", path, "error", err)
		return "", fmt.Errorf("保存会话文件失败：%w", err)
	}
	slog.Info("session exported", "path", path, "turns", len(turns))
	return path, nil
}
