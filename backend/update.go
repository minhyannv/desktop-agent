package backend

import (
	"sync"

	"github.com/egoist/mygo"

	"desktop-agent/backend/errcode"
)

// appUpdateState 保存最近一次检查到、等待安装的 MyGo 更新对象。
type appUpdateState struct {
	mu      sync.Mutex
	pending *mygo.Update
}

func (u *appUpdateState) set(up *mygo.Update) {
	u.mu.Lock()
	u.pending = up
	u.mu.Unlock()
}

func (u *appUpdateState) get() *mygo.Update {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.pending
}

// UpdateInfo 是一次更新检查的只读快照。
type UpdateInfo struct {
	Enabled   bool   // 当前构建/安装方式是否支持应用内自动更新
	HasUpdate bool   // 是否有比当前版本更新的版本
	Current   string // 当前版本
	Latest    string // 最新版本（HasUpdate 为 true 时有效）
	Notes     string // 新版本更新说明（Markdown）
}

// CheckUpdate 通过 MyGo 签名更新通道检查新版本。
// 开发构建或由包管理器安装（不可写安装目录）的版本不支持应用内更新，返回 Enabled=false 且不报错。
func (s *System) CheckUpdate() (UpdateInfo, error) {
	info := UpdateInfo{Current: Version}
	if !mygo.Updater.Enabled() {
		s.updates.set(nil)
		return info, nil
	}
	info.Enabled = true
	up, err := mygo.Updater.Check(s.ctx)
	if err != nil {
		s.updates.set(nil)
		return UpdateInfo{}, errcode.Errorf(errcode.ErrUpdateCheckFailed, err)
	}
	if up == nil {
		s.updates.set(nil)
		return info, nil
	}
	s.updates.set(up)
	info.HasUpdate = true
	info.Latest = up.Version
	info.Notes = up.Notes
	return info, nil
}

// InstallUpdate 下载并安装已检查到的更新：MyGo 会校验签名，按需应用增量更新并替换当前安装。
// 安装成功后由前端调用 mygo.App.Relaunch 重启应用生效。
func (s *System) InstallUpdate() error {
	up := s.updates.get()
	if up == nil {
		return errcode.New(errcode.ErrNoUpdateAvailable)
	}
	if err := up.Install(s.ctx, nil); err != nil {
		return errcode.Errorf(errcode.ErrUpdateInstallFailed, err)
	}
	s.updates.set(nil)
	return nil
}
