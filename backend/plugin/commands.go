package plugin

import (
	"sort"
	"strconv"
	"strings"
)

// SlashCommandInfo 是插件斜杠命令的只读快照（UI 展示与补全用）。
type SlashCommandInfo struct {
	Name         string // 限定名 plugin:command
	Plugin       string
	Command      string
	Description  string
	ArgumentHint string
}

// SlashCommands 返回已启用插件提供的全部斜杠命令（按限定名排序）。
func (m *Manager) SlashCommands() []SlashCommandInfo {
	var out []SlashCommandInfo
	for _, b := range m.EnabledBundles() {
		for _, c := range b.Commands {
			out = append(out, SlashCommandInfo{
				Name:         b.Name + ":" + c.Name,
				Plugin:       b.Name,
				Command:      c.Name,
				Description:  c.Description,
				ArgumentHint: c.ArgumentHint,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ExpandSlashCommand 解析以 "/" 开头的输入并展开为提示词。
// 仅匹配已启用插件的命令（限定名 plugin:command；短名唯一时也接受 /command）。
// 未匹配返回 ("", false)，调用方按普通输入处理。
func (m *Manager) ExpandSlashCommand(input string) (string, bool) {
	trimmed := strings.TrimSpace(input)
	if !strings.HasPrefix(trimmed, "/") || len(trimmed) < 2 {
		return "", false
	}
	rest := trimmed[1:]
	token, argText := rest, ""
	if idx := strings.IndexAny(rest, " \t\n"); idx >= 0 {
		token = rest[:idx]
		argText = strings.TrimSpace(rest[idx:])
	}
	if token == "" {
		return "", false
	}

	var target *Bundle
	var cmd Command
	bareMatches := 0
	for _, b := range m.EnabledBundles() {
		for _, c := range b.Commands {
			qualified := b.Name + ":" + c.Name
			if token == qualified {
				bb, cc := b, c
				target, cmd, bareMatches = bb, cc, 1
			} else if token == c.Name {
				bareMatches++
				if bareMatches == 1 {
					bb, cc := b, c
					target, cmd = bb, cc
				}
			}
		}
	}
	if target == nil || bareMatches != 1 {
		return "", false
	}
	args := splitCommandArgs(argText)
	userVals := m.userConfigVars(target.Name, target.UserConfig)
	v := varCtx{root: target.Root, dataDir: target.DataDir, user: userConfigLookup(target.UserConfig, userVals)}
	body := v.expand(cmd.Body)
	expanded := expandCommandTemplate(body, argText, args)
	return expanded, true
}

// expandCommandTemplate 替换 $ARGUMENTS / ${ARGUMENTS} / $1..$9；
// 模板未包含占位符且带参数时把参数追加到末尾（对齐 Claude 命令语义）。
func expandCommandTemplate(body, argText string, args []string) string {
	hadPlaceholder := false
	out := body
	if strings.Contains(out, "$ARGUMENTS") || strings.Contains(out, "${ARGUMENTS}") {
		hadPlaceholder = true
		out = strings.ReplaceAll(out, "${ARGUMENTS}", argText)
		out = strings.ReplaceAll(out, "$ARGUMENTS", argText)
	}
	for i := 9; i >= 1; i-- {
		placeholder := "$" + strconv.Itoa(i)
		if strings.Contains(out, placeholder) {
			hadPlaceholder = true
			val := ""
			if i <= len(args) {
				val = args[i-1]
			}
			out = strings.ReplaceAll(out, placeholder, val)
		}
	}
	if !hadPlaceholder && argText != "" {
		out = strings.TrimRight(out, "\n") + "\n\n" + argText
	}
	return out
}

// splitCommandArgs 按空白拆分参数，支持单/双引号包裹（引号内保留空白）。
func splitCommandArgs(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var out []string
	var sb strings.Builder
	quote := byte(0)
	flush := func() {
		if sb.Len() > 0 {
			out = append(out, sb.String())
			sb.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				continue
			}
			sb.WriteByte(ch)
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case ' ', '\t', '\n':
			flush()
		default:
			sb.WriteByte(ch)
		}
	}
	flush()
	return out
}
