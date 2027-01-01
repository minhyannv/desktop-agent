package artifact

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// 同名产物重复保存自动递增版本号（首版 0），最新版与历史版本均可回读。
func TestSaveLoadListVersions(t *testing.T) {
	root := t.TempDir()
	svc := NewService(root)
	info := Info{SessionID: "s-1"}
	ctx := context.Background()

	v0, err := svc.SaveArtifact(ctx, info, "report.txt", &Artifact{
		Data:     []byte("第一版报告内容"),
		MimeType: "text/plain",
		Name:     "日报",
	})
	if err != nil {
		t.Fatal(err)
	}
	if v0 != 0 {
		t.Fatalf("首版版本号 = %d, want 0", v0)
	}
	v1, err := svc.SaveArtifact(ctx, info, "report.txt", &Artifact{
		Data:     []byte("第二版报告内容（已修订）"),
		MimeType: "text/plain",
		Name:     "日报",
	})
	if err != nil {
		t.Fatal(err)
	}
	if v1 != 1 {
		t.Fatalf("次版版本号 = %d, want 1", v1)
	}

	latest, err := svc.LoadArtifact(ctx, info, "report.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(latest.Data) != "第二版报告内容（已修订）" || latest.Version != 1 ||
		latest.Name != "日报" || latest.MimeType != "text/plain" {
		t.Errorf("最新版 = %+v", latest)
	}
	first, err := svc.LoadArtifact(ctx, info, "report.txt", &v0)
	if err != nil {
		t.Fatal(err)
	}
	if string(first.Data) != "第一版报告内容" || first.Version != 0 {
		t.Errorf("首版 = %+v", first)
	}
	keys, err := svc.ListArtifactKeys(ctx, info)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0] != "report.txt" {
		t.Errorf("keys = %v", keys)
	}
	versions, err := svc.ListVersions(ctx, info, "report.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 || versions[0] != 0 || versions[1] != 1 {
		t.Errorf("versions = %v", versions)
	}

	// 落盘后换新 Service 实例仍可读（重启恢复）。
	reopened := NewService(root)
	got, err := reopened.LoadArtifact(ctx, info, "report.txt", nil)
	if err != nil || string(got.Data) != "第二版报告内容（已修订）" {
		t.Fatalf("重开后读取失败: %+v, %v", got, err)
	}
	// 字节落在应用数据权限约束下；Windows 不保留 POSIX 权限位，跳过精确 0600 断言但仍校验文件存在可读。
	if fi, err := os.Stat(filepath.Join(root, "s-1", "report.txt", "0.data")); err != nil {
		t.Errorf("产物数据文件不存在: err=%v", err)
	} else if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("产物数据文件权限异常: %o", fi.Mode().Perm())
	} else if fi.Size() == 0 {
		t.Error("产物数据文件不应为空")
	}
}

func TestScopeIsolationAndEmptyList(t *testing.T) {
	svc := NewService(t.TempDir())
	ctx := context.Background()
	s1, s2 := Info{SessionID: "s-1"}, Info{SessionID: "s-2"}

	keys, err := svc.ListArtifactKeys(ctx, s1)
	if err != nil || len(keys) != 0 {
		t.Fatalf("空会话产物列表 = %v, err=%v", keys, err)
	}
	if _, err := svc.SaveArtifact(ctx, s1, "a.txt", &Artifact{Data: []byte("s1")}); err != nil {
		t.Fatal(err)
	}
	keys2, err := svc.ListArtifactKeys(ctx, s2)
	if err != nil || len(keys2) != 0 {
		t.Errorf("其他会话不应看到该产物: %v, err=%v", keys2, err)
	}
	if _, err := svc.LoadArtifact(ctx, s2, "a.txt", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("跨会话读取应 ErrNotFound, got %v", err)
	}
	if _, err := svc.SaveArtifact(ctx, s2, "a.txt", &Artifact{Data: []byte("s2")}); err != nil {
		t.Fatal(err)
	}
	// 两个会话同名产物互不影响，各自从 0 起版。
	v, err := svc.SaveArtifact(ctx, s2, "a.txt", &Artifact{Data: []byte("s2-v2")})
	if err != nil || v != 1 {
		t.Errorf("s2 第二版 = %d, err=%v", v, err)
	}
	got1, _ := svc.LoadArtifact(ctx, s1, "a.txt", nil)
	got2, _ := svc.LoadArtifact(ctx, s2, "a.txt", nil)
	if string(got1.Data) != "s1" || string(got2.Data) != "s2-v2" {
		t.Errorf("会话隔离失效: s1=%q s2=%q", got1.Data, got2.Data)
	}
}

func TestSaveDefaultsAndBinary(t *testing.T) {
	svc := NewService(t.TempDir())
	info := Info{SessionID: "s"}
	ctx := context.Background()

	if _, err := svc.SaveArtifact(ctx, info, "notes.md", &Artifact{Data: []byte("# 标题")}); err != nil {
		t.Fatal(err)
	}
	a, err := svc.LoadArtifact(ctx, info, "notes.md", nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "notes.md" || a.MimeType != "text/markdown; charset=utf-8" {
		t.Errorf("默认元数据 = name %q mime %q", a.Name, a.MimeType)
	}

	if _, err := svc.SaveArtifact(ctx, info, "chart.png", &Artifact{Data: []byte{0x89, 0x50, 0x4e, 0x47}, MimeType: "image/png"}); err != nil {
		t.Fatal(err)
	}
	img, err := svc.LoadArtifact(ctx, info, "chart.png", nil)
	if err != nil || img.MimeType != "image/png" || len(img.Data) != 4 {
		t.Errorf("二进制产物 = %+v, err=%v", img, err)
	}
}

func TestInvalidInputs(t *testing.T) {
	svc := NewService(t.TempDir())
	ctx := context.Background()
	info := Info{SessionID: "s-1"}

	badNames := []string{
		"", ".", "..", ".hidden", "a/b.txt", `a\b.txt`, "../escape.txt",
		"a:b.txt", "a*b.txt", "a?b.txt", "a\x00b", "CON", "nul.txt", " report.txt", "report.txt ", "trailing.", strings.Repeat("x", maxFilenameBytes+1),
	}
	for _, name := range badNames {
		if _, err := svc.SaveArtifact(ctx, info, name, &Artifact{Data: []byte("x")}); !errors.Is(err, ErrInvalidName) {
			t.Errorf("文件名 %q 应被拒绝, got %v", name, err)
		}
	}
	badInfo := []Info{{}, {SessionID: ".."}, {SessionID: "a/b"}, {SessionID: "/abs"}}
	for _, bi := range badInfo {
		if _, err := svc.SaveArtifact(ctx, bi, "ok.txt", &Artifact{Data: []byte("x")}); !errors.Is(err, ErrInvalidScope) {
			t.Errorf("作用域 %+v 应被拒绝, got %v", bi, err)
		}
	}
	if _, err := svc.SaveArtifact(ctx, info, "ok.txt", nil); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("nil 产物应被拒绝, got %v", err)
	}
	if _, err := svc.SaveArtifact(ctx, info, "ok.txt", &Artifact{Data: make([]byte, MaxArtifactBytes+1)}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("超限产物应 ErrTooLarge, got %v", err)
	}
	if _, err := svc.LoadArtifact(ctx, info, "missing.txt", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("缺失产物应 ErrNotFound, got %v", err)
	}
	neg := -1
	if _, err := svc.LoadArtifact(ctx, info, "ok.txt", &neg); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("负版本号应被拒绝, got %v", err)
	}
	// 越界文件名不得在数据根外产生文件。
	if entries, err := os.ReadDir(svc.root); err == nil && len(entries) != 0 {
		t.Errorf("非法保存不应创建目录: %v", entries)
	}
}

func TestDeleteArtifactAndSession(t *testing.T) {
	svc := NewService(t.TempDir())
	ctx := context.Background()
	info := Info{SessionID: "s-1"}
	if _, err := svc.SaveArtifact(ctx, info, "a.txt", &Artifact{Data: []byte("a")}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteArtifact(ctx, info, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteArtifact(ctx, info, "a.txt"); err != nil {
		t.Errorf("重复删除应幂等: %v", err)
	}
	keys, err := svc.ListArtifactKeys(ctx, info)
	if err != nil || len(keys) != 0 {
		t.Errorf("删除后 keys = %v, err=%v", keys, err)
	}
	if _, err := svc.SaveArtifact(ctx, info, "a.txt", &Artifact{Data: []byte("new")}); err != nil {
		t.Fatalf("删除后重新保存失败: %v", err)
	}
	v, err := svc.ListVersions(ctx, info, "a.txt")
	if err != nil || len(v) != 1 || v[0] != 0 {
		t.Errorf("删除后版本应重新从 0 开始: %v, err=%v", v, err)
	}
	if err := svc.DeleteSessionArtifacts(ctx, info); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(svc.root, "s-1")); !os.IsNotExist(err) {
		t.Errorf("会话产物目录应被删除: %v", err)
	}
}

// 并发保存同名产物时版本号不重复、不覆盖（串行分配版本）。
func TestConcurrentSaveAllocatesUniqueVersions(t *testing.T) {
	svc := NewService(t.TempDir())
	ctx := context.Background()
	info := Info{SessionID: "s-1"}
	const n = 12
	var wg sync.WaitGroup
	versions := make(chan int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			v, err := svc.SaveArtifact(ctx, info, "same.txt", &Artifact{Data: []byte{byte(i)}})
			if err != nil {
				t.Errorf("save %d: %v", i, err)
				return
			}
			versions <- v
		}(i)
	}
	wg.Wait()
	close(versions)
	seen := make(map[int]bool)
	for v := range versions {
		if seen[v] {
			t.Errorf("版本号重复: %d", v)
		}
		seen[v] = true
	}
	if len(seen) != n {
		t.Errorf("保存成功数 = %d, want %d", len(seen), n)
	}
	list, err := svc.ListVersions(ctx, info, "same.txt")
	if err != nil || len(list) != n {
		t.Fatalf("版本列表 = %v, err=%v", list, err)
	}
	for i := 0; i < n; i++ {
		if list[i] != i {
			t.Errorf("版本列表应连续升序: %v", list)
			break
		}
	}
}
