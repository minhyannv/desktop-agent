package hooks

import (
	"regexp"
	"strings"
	"sync"
)

// ToolAliases 把 Claude 风格的工具名映射到本应用的原生工具名。
// 子代理 tools 可用工具列表与脚本 hooks matcher 共用这份唯一映射，避免两处维护漂移。
var ToolAliases = map[string]string{
	"Read":              "read_file",
	"Write":             "write_file",
	"Edit":              "edit_file",
	"Glob":              "glob",
	"Grep":              "grep",
	"Bash":              "bash",
	"WebFetch":          "web_fetch",
	"WebSearch":         "web_search",
	"TodoWrite":         "todo_write",
	"AskUserQuestion":   "ask_user",
	"GetCurrentTime":    "get_current_time",
	"SendEmail":         "send_email",
	"LoadSkill":         "load_skill",
	"ListSkills":        "list_skills",
	"LoadSkillResource": "load_skill_resource",
}

// CanonicalToolName 把 Claude 工具名（如 Bash）映射为本应用原生工具名（如 bash）；
// 已是原生工具名或未收录的名字去空白后原样返回。
func CanonicalToolName(name string) string {
	trimmed := strings.TrimSpace(name)
	if mapped, ok := ToolAliases[trimmed]; ok {
		return mapped
	}
	return trimmed
}

// simpleMatcherToolNames 识别由纯工具名组成的逗号/竖线分隔列表（如 "Edit, Write"、"Bash|Read"），
// 返回去空白并映射为原生工具名后的候选列表。任一项含正则元字符或为空时返回 false，交由正则分支处理。
func simpleMatcherToolNames(pattern string) ([]string, bool) {
	parts := strings.Split(strings.ReplaceAll(pattern, "|", ","), ",")
	items := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if !isSimpleToolName(part) {
			return nil, false
		}
		items = append(items, CanonicalToolName(part))
	}
	if len(items) == 0 {
		return nil, false
	}
	return items, true
}

// isSimpleToolName 只允许普通工具标识符字符（字母、数字、下划线、连字符），
// 排除 . * + ? ( ) [ ] ^ $ \ 等正则元字符，避免误改合法正则的匹配语义。
func isSimpleToolName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '_' || c == '-':
		default:
			return false
		}
	}
	return true
}

// scriptMatcherCacheLimit 是 matcher 正则编译缓存的容量上限，超过后清空重建，防止无限膨胀。
const scriptMatcherCacheLimit = 512

type compiledScriptMatcher struct {
	re  *regexp.Regexp
	err error
}

// scriptMatcherCache 并发安全地缓存正则编译结果（含编译失败结果，避免每次事件重复 Compile）。
var scriptMatcherCache = struct {
	sync.RWMutex
	items map[string]compiledScriptMatcher
}{items: make(map[string]compiledScriptMatcher)}

// compileScriptMatcher 返回缓存的编译结果；缓存达到容量上限时清空重建后再写入。
func compileScriptMatcher(pattern string) (*regexp.Regexp, error) {
	scriptMatcherCache.RLock()
	entry, ok := scriptMatcherCache.items[pattern]
	scriptMatcherCache.RUnlock()
	if ok {
		return entry.re, entry.err
	}

	re, err := regexp.Compile(pattern)

	scriptMatcherCache.Lock()
	if len(scriptMatcherCache.items) >= scriptMatcherCacheLimit {
		scriptMatcherCache.items = make(map[string]compiledScriptMatcher, scriptMatcherCacheLimit)
	}
	scriptMatcherCache.items[pattern] = compiledScriptMatcher{re: re, err: err}
	scriptMatcherCache.Unlock()
	return re, err
}
