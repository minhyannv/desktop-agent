package tools

import (
	"fmt"

	"desktop-agent/backend/artifact"
	"desktop-agent/backend/workspace"
)

// SessionIDProvider 返回工具调用时所在的会话 ID（*agent.Agent 满足）。
// 产物工具按会话隔离，注册时绑定来源、调用时实时读取当前会话。
type SessionIDProvider interface {
	SessionID() string
}

// RegisterArtifactTools 注册全部产物工具，共享同一产物服务、会话来源与工作区。
func RegisterArtifactTools(reg *ToolRegistry, svc *artifact.Service, sessions SessionIDProvider, workDir workspace.Provider) {
	reg.Register(NewSaveArtifactTool(svc, sessions, workDir))
	reg.Register(NewLoadArtifactTool(svc, sessions))
	reg.Register(NewListArtifactsTool(svc, sessions))
	reg.Register(NewListArtifactVersionsTool(svc, sessions))
	reg.Register(NewDeleteArtifactTool(svc, sessions))
}

// artifactInfo 构造当前会话的产物作用域；服务或会话不可用时返回错误。
func artifactInfo(sessions SessionIDProvider) (artifact.Info, error) {
	if sessions == nil {
		return artifact.Info{}, fmt.Errorf("artifact session unavailable")
	}
	id := sessions.SessionID()
	if id == "" {
		return artifact.Info{}, fmt.Errorf("artifact session unavailable")
	}
	return artifact.Info{SessionID: id}, nil
}
