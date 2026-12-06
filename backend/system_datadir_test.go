package backend

import (
	"path/filepath"
	"strings"
	"testing"
)

// withinDir 是测试内的词法判定：target == root 或 target 在 root 目录树内。
func withinDir(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// P1-7 现状基线：在 home 目录启动程序时（workDir == home），
// 数据根目录 ~/.desktop-agent 正好落在文件工具的工作区白名单内，
// read_file(".desktop-agent/config.json") 即可读出全部密钥。
// 修 P1-7 时这里改为断言 outsideWorkspace 的隔离结果。
func TestResolveUserDataDirMayLandInsideWorkspace(t *testing.T) {
	home := t.TempDir()
	dataDir := resolveUserDataDir(home, nil)
	workDir := home // 在 home 目录启动 exe

	if !withinDir(workDir, dataDir) {
		t.Fatalf("P1-7 现状：数据目录 %q 应落在工作区 %q 内（漏洞可复现）", dataDir, workDir)
	}
	if want := filepath.Join(home, ".desktop-agent"); dataDir != want {
		t.Fatalf("P1-7 现状：数据目录 = %q, want %q", dataDir, want)
	}
}

// 反向场景不属于漏洞：工作区是 home 的子目录时，数据目录在工作区之外，
// 文件工具按设计访问不到它，不应触发回退（否则会把用户数据搬走）。
func TestDataDirOutsideWorkspaceWhenWorkspaceIsSubdir(t *testing.T) {
	home := t.TempDir()
	workDir := filepath.Join(home, "projects", "app")
	dataDir := resolveUserDataDir(home, nil)

	if withinDir(workDir, dataDir) {
		t.Fatalf("数据目录 %q 不应落在工作区 %q 内", dataDir, workDir)
	}
}
