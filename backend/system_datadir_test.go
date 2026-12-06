package backend

import (
	"os"
	"path/filepath"
	"testing"

	"desktop-agent/backend/workspace"
)

// insideWorkspace 是断言用的词法判定：target == root 或 target 在 root 目录树内。
func insideWorkspace(root, target string) bool {
	_, ok := workspace.WorkspaceRel(root, target)
	return ok
}

// resolveUserDataDir 本身只解析 home，不感知工作区；隔离由 userDataDir 层的
// dataDirOutsideWorkspace 完成。这个分层保证原有 home/fallback 语义不变。
func TestResolveUserDataDirUsesHomeUnchanged(t *testing.T) {
	home := t.TempDir()
	dataDir := resolveUserDataDir(home, nil)
	if want := filepath.Join(home, ".desktop-agent"); dataDir != want {
		t.Fatalf("resolveUserDataDir() = %q, want %q", dataDir, want)
	}
	if !insideWorkspace(home, dataDir) {
		t.Fatalf("未经隔离的原始数据目录 %q 应落在 home %q 内", dataDir, home)
	}
}

// P1-7 修复：在 home 目录启动程序时（workDir == home），数据根必须被移出
// 工作区，否则 read_file(".desktop-agent/config.json") 能默认读出密钥。
func TestDataDirOutsideWorkspaceWhenLaunchedFromHome(t *testing.T) {
	home := t.TempDir()
	dataDir := dataDirOutsideWorkspace(resolveUserDataDir(home, nil), home)

	if insideWorkspace(home, dataDir) {
		t.Errorf("数据目录 %q 仍落在工作区 %q 内", dataDir, home)
	}
	if !filepath.IsAbs(dataDir) {
		t.Errorf("回退目录应为绝对路径, got %q", dataDir)
	}
	if dataDir == home {
		t.Errorf("回退目录不能等于工作区 %q", home)
	}
}

// 数据根等于工作区本身也要隔离（Setup 还会在此执行 TightenTree）。
func TestDataDirOutsideWorkspaceWhenDataDirEqualsWorkspace(t *testing.T) {
	workDir := t.TempDir()
	got := dataDirOutsideWorkspace(workDir, workDir)
	if insideWorkspace(workDir, got) {
		t.Errorf("数据目录 %q 仍落在工作区 %q 内", got, workDir)
	}
}

// 反向场景：工作区是 home 的子目录时，数据根本来就在工作区之外，
// 必须原样返回 —— 否则会把用户已有的配置/技能/记忆搬走。
func TestDataDirOutsideWorkspaceWhenWorkspaceIsSubdir(t *testing.T) {
	home := t.TempDir()
	workDir := filepath.Join(home, "projects", "app")
	dataDir := resolveUserDataDir(home, nil)

	if insideWorkspace(workDir, dataDir) {
		t.Fatalf("数据目录 %q 不应落在工作区 %q 内", dataDir, workDir)
	}
	if got := dataDirOutsideWorkspace(dataDir, workDir); got != dataDir {
		t.Errorf("无冲突时不得改写数据目录: got %q, want %q", got, dataDir)
	}
}

// 极端场景：工作区是磁盘根，整盘都是文件工具白名单，没有可隔离的位置。
// 仍须返回绝对路径的回退目录（并告警），不能把数据根留在 home 里。
func TestDataDirOutsideWorkspaceWhenWorkspaceIsDriveRoot(t *testing.T) {
	home := t.TempDir()
	root := filepath.VolumeName(home) + string(filepath.Separator)
	got := dataDirOutsideWorkspace(resolveUserDataDir(home, nil), root)

	if !filepath.IsAbs(got) {
		t.Errorf("回退目录应为绝对路径, got %q", got)
	}
	if got == home {
		t.Errorf("回退目录不能等于 home %q", home)
	}
	if want := filepath.Join(os.TempDir(), "desktop-agent"); got != want {
		t.Errorf("回退目录 = %q, want %q", got, want)
	}
}
