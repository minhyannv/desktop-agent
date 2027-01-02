package backend

import (
	"os"
	"path/filepath"
	"testing"

	"desktop-agent/backend/workspace"
)

func insideWorkspace(root, target string) bool {
	_, ok := workspace.WorkspaceRel(root, target)
	return ok
}

// 数据根固定由 home 推导，不随启动 cwd / 工作区变化；否则从 home 启动会切到
// 临时目录里的另一套空配置，重启后数据分裂。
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

// 工作区等于 home（包含数据根）时不得注册为工作区，否则文件工具可直接读到
// ~/.desktop-agent 里的密钥与会话。
func TestWorkspaceFallbackIsolatesContainingHome(t *testing.T) {
	home := t.TempDir()
	dataDir := resolveUserDataDir(home, nil)
	reg := workspace.LoadRegistry(home, filepath.Join(dataDir, "workspaces.json"), dataDir)
	if list := reg.List(); len(list) != 0 {
		t.Fatalf("包含数据根的 home 不应被注册为工作区: %+v", list)
	}
	if _, err := reg.Add(home, false); err == nil {
		t.Fatal("包含数据根的目录应拒绝注册")
	}
}

// 工作区是 home 的子目录时与数据根不重叠，工作区正常注册并保留。
func TestWorkspaceSubdirWithoutDataOverlapIsKept(t *testing.T) {
	home := t.TempDir()
	dataDir := resolveUserDataDir(home, nil)
	workDir := filepath.Join(home, "projects", "app")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	reg := workspace.LoadRegistry(workDir, filepath.Join(dataDir, "workspaces.json"), dataDir)
	ws, ok := reg.First()
	if !ok {
		t.Fatal("不重叠的目录应被注册为默认工作区")
	}
	got, err := workspace.CanonicalDir(ws.Path)
	if err != nil {
		t.Fatal(err)
	}
	want, err := workspace.CanonicalDir(workDir)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("工作区 = %q, want %q", got, want)
	}
}
