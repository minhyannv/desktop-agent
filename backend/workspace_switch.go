package backend

import (
	"errors"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/workspace"
)

// currentWorkspace 返回当前工作区目录（未初始化时为空串）。
func (s *System) currentWorkspace() string {
	if s.ws == nil {
		return ""
	}
	return s.ws.Current()
}

// SwitchWorkspace 切换当前工作区：校验目录存在且不与数据根重叠，
// 拒绝在回合或定时任务运行中切换；成功后立即刷新主 Agent 系统提示上下文
// 并持久化当前目录与最近目录。只影响文件工具根、bash cwd、系统提示工作目录
// 与越界审批边界，会话/记忆/技能/定时任务保持全局共享。
func (s *System) SwitchWorkspace(dir string) error {
	if s.ws == nil {
		return errcode.New(errcode.ErrWorkspaceIsNotInitialized)
	}
	if s.engine != nil {
		release, ok := s.engine.TryLockIdle()
		if !ok {
			return errcode.New(errcode.ErrATurnIsRunningCannotSwitchWorkspaceNow)
		}
		defer release()
	}
	if s.cronR != nil && len(s.cronR.RunningJobs()) > 0 {
		return errcode.New(errcode.ErrACronJobIsRunningCannotSwitchWorkspaceNow)
	}
	if err := s.ws.Switch(dir); err != nil {
		if errors.Is(err, workspace.ErrBusy) {
			return errcode.New(errcode.ErrATurnOrCronJobIsRunningCannotSwitchWorkspaceNow)
		}
		return err
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logger().Info("workspace switched", "workDir", s.ws.Current())
	return nil
}

// RecentWorkspaces 返回最近使用过的工作区目录（最近在前，不含当前目录）。
func (s *System) RecentWorkspaces() []string {
	if s.ws == nil {
		return nil
	}
	return s.ws.Recent()
}
