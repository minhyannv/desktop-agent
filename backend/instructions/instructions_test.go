package instructions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGlobalInstructionsReadWrite(t *testing.T) {
	dir := t.TempDir()
	path := GlobalPath(dir)
	if path != filepath.Join(dir, GlobalFilename) {
		t.Fatalf("GlobalPath = %q", path)
	}
	// 不存在时返回空、nil。
	content, err := ReadGlobal(dir)
	if err != nil || content != "" {
		t.Fatalf("不存在时应返回空: content=%q err=%v", content, err)
	}
	// 写入后可读回，且权限为 0600。
	if err := WriteGlobal(dir, "默认用中文回答"); err != nil {
		t.Fatal(err)
	}
	content, err = ReadGlobal(dir)
	if err != nil || content != "默认用中文回答" {
		t.Fatalf("读回 = %q, err=%v", content, err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("指令文件权限 = %o, want 0600", st.Mode().Perm())
	}
	// 覆盖写入。
	if err := WriteGlobal(dir, "新内容"); err != nil {
		t.Fatal(err)
	}
	if content, _ := ReadGlobal(dir); content != "新内容" {
		t.Errorf("覆盖后 = %q", content)
	}
	// 空内容清空。
	if err := WriteGlobal(dir, ""); err != nil {
		t.Fatal(err)
	}
	if content, _ := ReadGlobal(dir); content != "" {
		t.Errorf("清空后 = %q", content)
	}
}

func TestGlobalInstructionsRejectOversize(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("a", MaxBytes+1)
	if err := WriteGlobal(dir, big); err == nil {
		t.Fatal("超过 8KB 应返回错误")
	}
	if _, err := os.Stat(GlobalPath(dir)); !os.IsNotExist(err) {
		t.Error("超限写入不应落盘")
	}
	// 手动放一个超限文件：读回内容供编辑，但返回明确错误。
	if err := os.WriteFile(GlobalPath(dir), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	content, err := ReadGlobal(dir)
	if err == nil || !strings.Contains(err.Error(), "超过") {
		t.Fatalf("超限读取应返回明确错误: %v", err)
	}
	if content != big {
		t.Error("超限时仍应返回完整内容供设置页编辑")
	}
	// 恰好 8KB 允许。
	ok := strings.Repeat("a", MaxBytes)
	if err := WriteGlobal(dir, ok); err != nil {
		t.Errorf("恰好 8KB 应允许: %v", err)
	}
}

func TestReadProjectInstructions(t *testing.T) {
	dir := t.TempDir()
	if content, info := ReadProject(dir); content != "" || info.Exists || info.Error != "" {
		t.Fatalf("不存在时应返回空状态: content=%q info=%+v", content, info)
	}
	if _, info := ReadProject(""); info.Path != "" || info.Error != "" {
		t.Fatalf("空工作区应返回空状态: %+v", info)
	}
	if err := os.WriteFile(filepath.Join(dir, ProjectFilename), []byte("项目约定\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	content, info := ReadProject(dir)
	if content != "项目约定\n" || !info.Exists || info.Error != "" {
		t.Fatalf("读取项目指令失败: content=%q info=%+v", content, info)
	}
	if info.Chars != 5 || info.SizeBytes != len("项目约定\n") {
		t.Errorf("字符/字节统计错误: %+v", info)
	}
	if info.Path != filepath.Join(dir, ProjectFilename) {
		t.Errorf("Path = %q", info.Path)
	}
}

func TestReadProjectInstructionsRejectsOversize(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("x", MaxBytes+1)
	if err := os.WriteFile(filepath.Join(dir, ProjectFilename), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	content, info := ReadProject(dir)
	if !info.Exists || info.Error == "" || !strings.Contains(info.Error, "超过") {
		t.Fatalf("超限应标记错误: info=%+v", info)
	}
	if content != big {
		t.Error("超限时仍应返回内容供状态展示")
	}
}

func TestReadProjectInstructionsRejectsSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{work, outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(secret, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(work, ProjectFilename)); err != nil {
		t.Skipf("当前平台无法创建符号链接: %v", err)
	}
	content, info := ReadProject(work)
	if content != "" || info.Error == "" {
		t.Fatalf("符号链接逃逸必须拒绝: content=%q info=%+v", content, info)
	}
	if !strings.Contains(info.Error, "拒绝") {
		t.Errorf("错误信息应明确拒绝读取: %q", info.Error)
	}
}

func TestProjectCacheRefreshesOnModifyAndWorkspaceSwitch(t *testing.T) {
	base := t.TempDir()
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pathA := filepath.Join(a, ProjectFilename)
	if err := os.WriteFile(pathA, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b, ProjectFilename), []byte("B"), 0o600); err != nil {
		t.Fatal(err)
	}

	var cache ProjectCache
	if content, info := cache.Load(a); content != "v1" || info.Error != "" {
		t.Fatalf("首次读取 = %q %+v", content, info)
	}
	// 同尺寸但 mtime 变化：显式改 mtime 验证能刷新。
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(pathA, []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(pathA, future, future); err != nil {
		t.Fatal(err)
	}
	if content, _ := cache.Load(a); content != "v2" {
		t.Errorf("mtime 变化后应刷新: %q", content)
	}
	// 切到另一工作区。
	if content, _ := cache.Load(b); content != "B" {
		t.Errorf("切换工作区后应读取新项目指令: %q", content)
	}
	// 文件被删除。
	if err := os.Remove(pathA); err != nil {
		t.Fatal(err)
	}
	if content, info := cache.Load(a); content != "" || info.Exists {
		t.Errorf("删除后应返回空: %q %+v", content, info)
	}
	// 空工作区。
	if content, info := cache.Load(""); content != "" || info.Path != "" || info.Error != "" {
		t.Errorf("空工作区 = %q %+v", content, info)
	}
}
