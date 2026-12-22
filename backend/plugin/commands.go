package plugin

import (
	"path/filepath"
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
	expanded := v.expandCommandTemplate(cmd.Body, argText, args)
	return expanded, true
}

// expandCommandTemplate 单次扫描模板并替换 $ARGUMENTS / ${ARGUMENTS} / $1..$N；
// 模板未包含占位符且带参数时把参数追加到末尾（对齐 Claude 命令语义）。
// 单次扫描确保被替换进去的用户参数不会被再次当作占位符展开；
// 参数编号按最长数字序列解析（如 $10 取第 10 个参数，而不是 $1 后跟字面量 0）。
func expandCommandTemplate(body, argText string, args []string) string {
	return expandCommandPlaceholders(body, argText, args, nil)
}

// expandCommandTemplate 在展开命令占位符的同时展开插件变量（路径 / user_config），
// 所有替换值都直接写入结果而不再回扫，避免用户参数或配置值中的 $1、${...} 被二次展开。
func (v varCtx) expandCommandTemplate(body, argText string, args []string) string {
	rootSlash := filepath.ToSlash(v.root)
	dataSlash := filepath.ToSlash(v.dataDir)
	return expandCommandPlaceholders(body, argText, args, func(name string) (string, bool) {
		switch name {
		case "CLAUDE_PLUGIN_ROOT", "PLUGIN_ROOT", "CODEX_PLUGIN_ROOT":
			return rootSlash, true
		case "CLAUDE_PLUGIN_DATA", "PLUGIN_DATA":
			return dataSlash, true
		}
		if strings.HasPrefix(name, "user_config.") {
			val, ok := v.user[strings.TrimPrefix(name, "user_config.")]
			return val, ok
		}
		return "", false
	})
}

// expandCommandPlaceholders 是命令模板展开的单次扫描实现：
// expandVar 为 nil 时只处理命令占位符；非 nil 时额外识别 ${NAME} 形式的插件变量。
func expandCommandPlaceholders(body, argText string, args []string, expandVar func(string) (string, bool)) string {
	hadPlaceholder := false
	var sb strings.Builder
	sb.Grow(len(body))
	for i := 0; i < len(body); {
		if body[i] != '$' {
			sb.WriteByte(body[i])
			i++
			continue
		}
		if strings.HasPrefix(body[i:], "${") {
			if end := strings.IndexByte(body[i+2:], '}'); end >= 0 {
				token := body[i+2 : i+2+end]
				if token == "ARGUMENTS" {
					hadPlaceholder = true
					sb.WriteString(argText)
					i += len(token) + 3
					continue
				}
				if expandVar != nil {
					if val, ok := expandVar(token); ok {
						sb.WriteString(val)
						i += len(token) + 3
						continue
					}
				}
			}
		}
		if strings.HasPrefix(body[i:], "$ARGUMENTS") {
			hadPlaceholder = true
			sb.WriteString(argText)
			i += len("$ARGUMENTS")
			continue
		}
		j := i + 1
		for j < len(body) && body[j] >= '0' && body[j] <= '9' {
			j++
		}
		if j > i+1 {
			idx, err := strconv.Atoi(body[i+1 : j])
			if err == nil && idx >= 1 {
				hadPlaceholder = true
				if idx <= len(args) {
					sb.WriteString(args[idx-1])
				}
				i = j
				continue
			}
		}
		sb.WriteByte(body[i])
		i++
	}
	if !hadPlaceholder && argText != "" {
		return strings.TrimRight(sb.String(), "\n") + "\n\n" + argText
	}
	return sb.String()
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
