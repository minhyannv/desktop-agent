package backend

import (
	"errors"
	"testing"

	"desktop-agent/backend/errcode"
)

// 开发构建（非 MyGo 打包）下 MyGo 更新通道关闭：检查不报错返回 Enabled=false，
// 安装返回结构化错误码 no_update_available。
func TestUpdateUnavailableInDevBuild(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)

	info, err := sys.CheckUpdate()
	if err != nil {
		t.Fatalf("CheckUpdate: %v", err)
	}
	if info.Enabled || info.HasUpdate {
		t.Errorf("开发构建不应启用应用内更新: %+v", info)
	}
	if info.Current != Version {
		t.Errorf("Current=%q, want %q", info.Current, Version)
	}

	err = sys.InstallUpdate()
	var ce *errcode.Error
	if !errors.As(err, &ce) || ce.Code() != errcode.ErrNoUpdateAvailable {
		t.Fatalf("InstallUpdate 无待安装更新应返回 no_update_available，got %v", err)
	}
}
