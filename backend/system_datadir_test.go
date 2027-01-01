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

// 工作区等于 home（包含数据根）时，不改写数据目录，而是让工作区回退到
// 与数据根隔离的临时工作区，保证文件工具默认无法访问 ~/.desktop-agent。
func TestWorkspaceFallbackIsolatesContainingHome(t *testing.T) {
	home := t.TempDir()
	dataDir := resolveUserDataDir(home, nil)
	root := workspace.LoadRoot(home, workspace.Options{DataDir: dataDir})
	cur := root.Current()
	if insideWorkspace(home, cur) {
		t.Fatalf("工作区 %q 不应仍落在包含数据根的 home %q 内", cur, home)
	}
	if cur == home {
		t.Fatalf("工作区回退目录不能等于 home %q", home)
	}
	if !filepath.IsAbs(cur) {
		t.Errorf("回退工作区应为绝对路径, got %q", cur)
	}
}

// 工作区是 home 的子目录时与数据根不重叠，工作区正常保留。
func TestWorkspaceSubdirWithoutDataOverlapIsKept(t *testing.T) {
	home := t.TempDir()
	dataDir := resolveUserDataDir(home, nil)
	workDir := filepath.Join(home, "projects", "app")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	root := workspace.LoadRoot(workDir, workspace.Options{DataDir: dataDir})
	got, err := workspace.CanonicalDir(root.Current())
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
