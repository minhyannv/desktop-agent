package frontend

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// 后端事件、会话标题、权限原因、定时任务历史与插件/备份警告中有一些直接生成的中文说明文本。
// 这些值随事件或快照传到前端时只有字符串、没有 errcode 错误码，因此在展示边界统一经
// trBackendText 翻译：先查精确词条（含前端共享词典），再按固定前缀/动态句式匹配。
// 词典放在独立文件与独立 map，避免污染界面文案词典（i18nEN 只收前端源码字面量）。

var i18nBackendEN = map[string]string{
	"LLM 返回空 choices（异常响应）": "LLM returned empty choices (abnormal response)",
	"LLM 返回空响应":             "LLM returned an empty response",
	"回合中断，工具未执行完":           "Turn interrupted before tools finished",
	"回合已被用户中断":              "Turn interrupted by user",
	"工具执行异常":                "Tool execution failed",
	"回合已取消":                 "Turn cancelled",
	"子代理已结束":                "Subagent finished",
	"子代理已被用户中断":             "Subagent interrupted by user",
	"子代理输出达到 max_tokens 上限": "Subagent output reached the max_tokens limit",
	"子代理出错: 响应无有效内容":        "Subagent error: response has no valid content",
	"上下文压缩未生效":              "Context compaction had no effect",
	"图片会话":                  "Image chat",

	"执行器已关闭":                              "Executor is closed",
	"任务已在执行中":                             "Task is already running",
	"已手动取消":                               "Cancelled manually",
	"回合未记录结局状态":                           "Turn did not record a final status",
	"应用退出或外部中断，运行已终止":                     "Run terminated because the app exited or was interrupted externally",
	"插件未包含有效技能":                           "Plugin contains no valid skills",
	"插件未包含技能（需要 skills/<技能名>/SKILL.md）":   "Plugin contains no skills (expected skills/<skill-name>/SKILL.md)",
	"插件未包含有效技能（需要 skills/<技能名>/SKILL.md）": "Plugin contains no valid skills (expected skills/<skill-name>/SKILL.md)",

	"执行命令":   "Run command",
	"写入文件":   "Write file",
	"修改文件":   "Edit file",
	"搜索文件内容": "Search file contents",
	"创建定时任务（到点将无人值守自动执行）": "Create scheduled task (runs unattended at the scheduled time)",
	"永久删除定时任务（不可恢复）":      "Permanently delete scheduled task (cannot be undone)",
	"保存产物": "Save artifact",
	"永久删除产物（全部版本，不可恢复）": "Permanently delete artifact (all versions, cannot be undone)",
	"读取产物": "Read artifact",
	"访问外部网页（仅公网地址）": "Access external webpage (public addresses only)",
	"向用户提问":         "Ask user a question",
}

var subagentTurnDetailRe = regexp.MustCompile(`^第 (\d+)/(\d+) 轮 · 上下文约 (\d+)(.*) tokens$`)

// trBackendText 把后端生成的中文状态/警告文本翻译为当前界面语言；未识别内容原样返回。
func trBackendText(s string) string {
	if currentUILang() != "en" || s == "" {
		return s
	}
	if v, ok := i18nBackendEN[s]; ok {
		return v
	}
	if v, ok := i18nEN[s]; ok {
		return v
	}

	switch {
	case strings.HasPrefix(s, "子代理模型配置错误: "):
		return "Subagent model configuration error: " + trBackendText(strings.TrimPrefix(s, "子代理模型配置错误: "))
	case strings.HasPrefix(s, "子代理出错: "):
		return "Subagent error: " + trBackendText(strings.TrimPrefix(s, "子代理出错: "))
	case strings.HasPrefix(s, "访问工作区外路径："):
		return "Accessing paths outside workspace: " + strings.TrimPrefix(s, "访问工作区外路径：")
	case strings.HasPrefix(s, "插件目录不存在："):
		return "Plugin directory not found: " + strings.TrimPrefix(s, "插件目录不存在：")
	case strings.HasPrefix(s, "调用 MCP 工具 "):
		return "Call MCP tool " + strings.TrimPrefix(s, "调用 MCP 工具 ")
	case strings.HasPrefix(s, "调用工具 "):
		return "Call tool " + strings.TrimPrefix(s, "调用工具 ")
	case strings.HasPrefix(s, "耗时 "):
		return "Took " + strings.TrimPrefix(s, "耗时 ")
	case strings.HasPrefix(s, "运行超时（") && strings.HasSuffix(s, "）"):
		return "Timed out (" + strings.TrimSuffix(strings.TrimPrefix(s, "运行超时（"), "）") + ")"
	case strings.HasPrefix(s, "技能 ") && strings.Contains(s, " 已跳过："):
		rest := strings.TrimPrefix(s, "技能 ")
		name, detail, _ := strings.Cut(rest, " 已跳过：")
		return "Skill " + name + " skipped: " + trBackendText(detail)
	case strings.HasPrefix(s, "技能不存在："):
		return "Skill not found: " + strings.TrimPrefix(s, "技能不存在：")
	case strings.HasPrefix(s, "技能 '") && strings.HasSuffix(s, "' 已禁用"):
		return "Skill '" + strings.TrimSuffix(strings.TrimPrefix(s, "技能 '"), "' 已禁用") + "' is disabled"
	case strings.HasPrefix(s, "记忆导入失败："):
		return "Failed to import memory: " + trBackendText(strings.TrimPrefix(s, "记忆导入失败："))
	case strings.HasPrefix(s, "人格设定导入失败："):
		return "Failed to import persona: " + trBackendText(strings.TrimPrefix(s, "人格设定导入失败："))
	case strings.HasPrefix(s, "指令「") && strings.Contains(s, "」导入失败："):
		rest := strings.TrimPrefix(s, "指令「")
		name, detail, _ := strings.Cut(rest, "」导入失败：")
		return "Failed to import command \"" + name + "\": " + trBackendText(detail)
	case strings.HasPrefix(s, "技能目录「") && strings.Contains(s, "」的 SKILL.md 非法："):
		rest := strings.TrimPrefix(s, "技能目录「")
		name, detail, _ := strings.Cut(rest, "」的 SKILL.md 非法：")
		return "Invalid SKILL.md in skill directory \"" + name + "\": " + trBackendText(detail)
	case strings.HasPrefix(s, "技能「") && strings.Contains(s, "」导入失败："):
		rest := strings.TrimPrefix(s, "技能「")
		name, detail, _ := strings.Cut(rest, "」导入失败：")
		return "Failed to import skill \"" + name + "\": " + trBackendText(detail)
	case strings.HasPrefix(s, "技能「") && strings.Contains(s, "」资源目录创建失败："):
		rest := strings.TrimPrefix(s, "技能「")
		name, detail, _ := strings.Cut(rest, "」资源目录创建失败：")
		return "Failed to create resource directory for skill \"" + name + "\": " + trBackendText(detail)
	case strings.HasPrefix(s, "技能「") && strings.Contains(s, "」资源「") && strings.Contains(s, "」写入失败："):
		rest := strings.TrimPrefix(s, "技能「")
		name, rest, ok := strings.Cut(rest, "」资源「")
		if ok {
			resource, detail, ok2 := strings.Cut(rest, "」写入失败：")
			if ok2 {
				return fmt.Sprintf("Failed to write resource %q for skill %q: %s", resource, name, trBackendText(detail))
			}
		}
	}
	if m := subagentTurnDetailRe.FindStringSubmatch(s); m != nil {
		turn, _ := strconv.Atoi(m[1])
		maxTurns, _ := strconv.Atoi(m[2])
		tokens, _ := strconv.Atoi(m[3])
		return fmt.Sprintf("Turn %d/%d · context ~%d%s tokens", turn, maxTurns, tokens, m[4])
	}
	return s
}
