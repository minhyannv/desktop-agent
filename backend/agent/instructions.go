package agent

import (
	"log/slog"
	"strings"

	"desktop-agent/backend/instructions"
)

// refreshInstructions 刷新两级自定义指令缓存：全局指令每次读取（上限 8KB），
// 项目指令按工作区 / mtime + size 缓存刷新。读取失败只记录日志并跳过该级注入，
// 不阻断回合；超限文件不会被静默截断注入。
func (a *Agent) refreshInstructions() {
	a.refreshProjectInstructions()

	user := ""
	if a.dataDir != "" {
		content, err := instructions.ReadGlobal(a.dataDir)
		if err != nil {
			slog.Warn("instructions: global read failed", "err", err)
		} else {
			user = strings.TrimSpace(content)
		}
	}
	a.instrMu.Lock()
	a.userInstr = user
	a.instrMu.Unlock()
}

// refreshProjectInstructions 刷新当前工作区 AGENTS.md 的缓存与状态。
func (a *Agent) refreshProjectInstructions() {
	content, info := a.projectCache.Load(a.currentWorkDir())
	if info.Error != "" {
		content = ""
	}
	content = strings.TrimSpace(content)

	a.instrMu.Lock()
	prevErr := a.projectErr
	a.projectInfo = info
	a.projectInstr = content
	a.projectErr = info.Error
	a.instrMu.Unlock()

	if info.Error != "" && info.Error != prevErr {
		slog.Warn("instructions: project read failed", "err", info.Error)
	}
}

// instructionSnapshot 返回最近一次刷新的两级指令内容（空表示未配置或读取失败）。
func (a *Agent) instructionSnapshot() (user, project string) {
	a.instrMu.Lock()
	defer a.instrMu.Unlock()
	return a.userInstr, a.projectInstr
}

// ProjectInstructionsInfo 刷新并返回当前工作区项目指令状态（设置页展示用）。
func (a *Agent) ProjectInstructionsInfo() instructions.Info {
	a.refreshProjectInstructions()
	a.instrMu.Lock()
	defer a.instrMu.Unlock()
	return a.projectInfo
}
