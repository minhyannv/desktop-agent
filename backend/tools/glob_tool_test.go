package tools

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"desktop-agent/backend/workspace"
)

// dirLinkers 返回测试覆盖的目录链接创建方式：符号链接，以及 Windows 的 junction。
// 两者在 Go 里都报告为符号链接类型，但解析行为不同（EvalSymlinks 穿过 junction
// 会报错），必须分别验证。创建不了对应链接的子测试跳过。
func dirLinkers() map[string]func(t *testing.T, link, target string) {
	m := map[string]func(t *testing.T, link, target string){
		"symlink": func(t *testing.T, link, target string) {
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("当前环境无法创建符号链接：%v", err)
			}
		},
	}
	if runtime.GOOS == "windows" {
		// junction 不需要特权，是 Windows 上最常见的目录链接形态。
		m["junction"] = func(t *testing.T, link, target string) {
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
				t.Skipf("无法创建 junction：%v %s", err, out)
			}
		}
	}
	return m
}

// 工作区内指向外部目录的符号链接/junction 不得让 glob 枚举到工作区外的文件：
// 词法上结果在工作区内，必须按真实路径过滤。含 ** 与不含 ** 的两个分支口径一致。
func TestGlobDoesNotFollowLinksOutsideWorkspace(t *testing.T) {
	for linkType, makeLink := range dirLinkers() {
		t.Run(linkType, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "src"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "src", "inside.txt"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			outside := t.TempDir()
			// 外部目录里再嵌一层目录：验证链接之后的子目录也不会被继续枚举。
			if err := os.MkdirAll(filepath.Join(outside, "deep"), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{"secret.txt", filepath.Join("deep", "nested.txt")} {
				if err := os.WriteFile(filepath.Join(outside, p), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			makeLink(t, filepath.Join(root, "link"), outside)

			for _, pattern := range []string{
				"link/*.txt",      // 普通分支：经链接枚举一层
				"link/deep/*.txt", // 普通分支：经链接再进子目录
				"link/**/*.txt",   // ** 分支：经链接
				"**/*.txt",        // ** 分支：全量遍历
				"*/*.txt",         // 普通分支：模式段含通配，遍历时遇到链接
			} {
				results, _, err := globWorkspace(root, pattern)
				if err != nil {
					t.Fatalf("globWorkspace(%q): %v", pattern, err)
				}
				for _, got := range results {
					if strings.HasPrefix(got, "link") {
						t.Errorf("glob(%q) 经链接枚举到了工作区外文件：%q", pattern, got)
					}
				}
			}

			// 链接之外的正常结果不受影响（两个分支各验一次）
			inside := filepath.Join("src", "inside.txt")
			for _, pattern := range []string{"**/*.txt", "src/*.txt", "src/inside.txt"} {
				results, _, err := globWorkspace(root, pattern)
				if err != nil || len(results) != 1 || results[0] != inside {
					t.Errorf("glob(%q) 工作区内正常文件应照常匹配，got %v err=%v", pattern, results, err)
				}
			}
		})
	}
}

// glob 结果必须限流：大目录返回几十万路径会撑爆内存与上下文。
func TestGlobLimitsResultCount(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < globMaxResults+10; i++ {
		name := filepath.Join(dir, fmt.Sprintf("file-%05d.txt", i))
		if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, status := NewGlobTool(workspace.NewRoot(dir, workspace.Options{})).Execute(`{"pattern":"*.txt"}`)
	if status != ToolStatusSuccess {
		t.Fatalf("status=%v out=%s", status, out)
	}
	if !strings.Contains(out, "结果已截断") {
		t.Fatal("超出条数上限应提示截断")
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	// 最后一行是截断提示。
	if len(lines)-1 > globMaxResults {
		t.Errorf("返回条数=%d，超过上限 %d", len(lines)-1, globMaxResults)
	}
}
