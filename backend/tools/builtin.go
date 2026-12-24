package tools

import "desktop-agent/backend/workspace"

// providerDir 安全读取工作区 Provider 的当前目录（nil 或未初始化返回空串）。
func providerDir(p workspace.Provider) string {
	if p == nil {
		return ""
	}
	return p.Current()
}

// RegisterWorkspaceTools 注册所有基于工作区路径的内置工具。
// 主对话与子代理共用同一份基线清单，避免两处手工维护产生漂移。
// workDir 提供当前工作区目录，切换后路径工具与 bash 自动跟随。
func RegisterWorkspaceTools(reg *ToolRegistry, workDir workspace.Provider) {
	reg.Register(NewBashTool(workDir))
	reg.Register(NewReadFileTool(workDir))
	reg.Register(NewWriteFileTool(workDir))
	reg.Register(NewEditFileTool(workDir))
	reg.Register(NewGlobTool(workDir))
	reg.Register(NewGrepTool(workDir))
	reg.Register(NewGitStatusTool(workDir))
	reg.Register(NewGitDiffTool(workDir))
	reg.Register(NewGitLogTool(workDir))
}
