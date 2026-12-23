package frontend

import "strings"

// i18nDict 是简体中文 → English 的核心界面文案映射。
// 未收录的文案回退中文，保证新增界面不会出现空标签。
var i18nDict = map[string]string{
	"协作": "Workspace", "能力": "Capabilities", "设置": "Settings",
	"对话": "Chat", "定时任务": "Scheduled", "后台任务": "Background Jobs", "文件变更": "File Changes",
	"工具": "Tools", "技能": "Skills", "子代理": "Subagents", "插件": "Plugins", "记忆": "Memory", "命令": "Commands",
	"新建对话": "New Chat", "历史对话": "History", "搜索会话": "Search sessions",
	"搜索会话标题或消息内容": "Search session titles or messages",
	"输入消息":        "Message", "发送": "Send", "插入": "Insert", "停止": "Stop",
	"输入补充指令，插入当前回合下一步生效": "Add steering message for the current turn",
	"添加附件": "Attach files", "添加图片": "Add image", "添加音频": "Add audio", "移除附件": "Remove attachment", "取消编辑": "Cancel edit", "编辑": "Edit", "分支": "Branch",
	"复制输入": "Copy prompt", "复制回复": "Copy reply", "重试": "Retry",
	"有什么可以帮你？": "How can I help?", "尚未配置模型": "No model configured", "去设置": "Open settings",
	"总结项目进展": "Summarize progress", "梳理项目结构": "Outline the project",
	"查看定时任务": "View schedules", "你能做什么": "What can you do?",
	"模型": "Models", "助手": "Assistant", "服务": "Services", "审批与安全": "Permissions", "关于与诊断": "About",
	"外观与语言": "Appearance & Language", "主题": "Theme", "语言": "Language",
	"跟随系统": "System", "浅色": "Light", "深色": "Dark", "保存": "Save", "取消": "Cancel", "删除": "Delete",
	"用量统计": "Usage", "本会话": "This session", "今日": "Today", "累计": "Total",
	"检查更新": "Check for updates", "更新源": "Update source", "保存更新源": "Save source",
	"检查中…": "Checking…", "下载更新包": "Download update", "配置与数据备份": "Backup & Restore",
	"导出备份": "Export backup", "导入备份": "Import backup",
	"新建命令": "New command", "编辑命令": "Edit command", "命令文件（Markdown + frontmatter）": "Command file (Markdown + frontmatter)",
	"清空记录": "Clear records", "回滚": "Rollback", "查看 diff": "View diff", "收起 diff": "Hide diff",
	"展开输出": "Show output", "收起输出": "Hide output", "终止": "Stop", "运行中": "Running", "已完成": "Exited",
	"已终止": "Killed", "暂无后台任务": "No background jobs", "暂无文件变更": "No file changes", "暂无自定义命令": "No custom commands",
	"新建会话": "New session", "新建技能": "New skill", "新建记忆": "New memory", "新建子代理": "New subagent",
	"当前": "Current", "关闭": "Close", "重命名": "Rename", "导出会话": "Export", "删除会话": "Delete",
	"思考过程": "Thinking", "收起": "Collapse", "展开": "Expand", "运行中补充": "Steering",
}

// tr 按当前界面语言翻译静态文案（中文缺失或英文未收录时回退原文）。
func (a *chatApp) tr(s string) string {
	if a == nil || !strings.EqualFold(a.lang, "en") {
		return s
	}
	if v, ok := i18nDict[s]; ok {
		return v
	}
	return s
}
