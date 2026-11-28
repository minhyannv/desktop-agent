package tools

// RegisterWorkspaceTools 注册所有基于工作区路径的内置工具。
// 主对话与子代理共用同一份基线清单，避免两处手工维护产生漂移。
func RegisterWorkspaceTools(reg *ToolRegistry, workDir string) {
	reg.Register(NewBashTool())
	reg.Register(NewReadFileTool(workDir))
	reg.Register(NewWriteFileTool(workDir))
	reg.Register(NewEditFileTool(workDir))
	reg.Register(NewGlobTool(workDir))
}
