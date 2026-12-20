package workspace

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRootCurrentAndSwitch(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	r := NewRoot(a, Options{})

	wantA, err := CanonicalDir(a)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Current(); got != wantA {
		t.Fatalf("Current() = %q, want %q", got, wantA)
	}

	if err := r.Switch(b); err != nil {
		t.Fatalf("Switch(%q): %v", b, err)
	}
	wantB, _ := CanonicalDir(b)
	if got := r.Current(); got != wantB {
		t.Fatalf("切换后 Current() = %q, want %q", got, wantB)
	}
	recent := r.Recent()
	if len(recent) != 1 || recent[0] != wantA {
		t.Fatalf("Recent() = %v, want [%q]（不含当前目录）", recent, wantA)
	}

	// 切回原目录：当前不重复进入最近列表。
	if err := r.Switch(a); err != nil {
		t.Fatal(err)
	}
	recent = r.Recent()
	if len(recent) != 1 || recent[0] != wantB {
		t.Fatalf("切回后 Recent() = %v, want [%q]", recent, wantB)
	}
}

func TestRootSwitchRejectsInvalidDirs(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := NewRoot(root, Options{})
	for _, dir := range []string{"", filepath.Join(root, "missing"), file} {
		if err := r.Switch(dir); err == nil {
			t.Errorf("Switch(%q) 应失败", dir)
		}
	}
	if r.Current() == "" {
		t.Error("失败的切换不应清空当前目录")
	}
}

func TestRootSwitchRejectsDataDirOverlap(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	data := filepath.Join(base, "data")
	insideData := filepath.Join(data, "sub")
	parentOfData := base
	for _, d := range []string{work, data, insideData} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r := NewRoot(work, Options{DataDir: data})
	for _, dir := range []string{data, insideData, parentOfData} {
		if err := r.Switch(dir); err == nil {
			t.Errorf("与数据根重叠的目录 %q 应被拒绝", dir)
		}
	}
	other := filepath.Join(base, "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.Switch(other); err != nil {
		t.Errorf("正常目录应允许切换: %v", err)
	}
}

func TestRootSwitchRejectedWhileHeld(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	r := NewRoot(a, Options{})

	dir, release := r.Hold()
	if dir == "" {
		t.Fatal("Hold 应返回当前目录")
	}
	if err := r.Switch(b); !errors.Is(err, ErrBusy) {
		t.Fatalf("持有期间 Switch 错误 = %v, want ErrBusy", err)
	}
	release()

	if err := r.Switch(b); err != nil {
		t.Fatalf("释放后应可切换: %v", err)
	}
}

func TestRootSwitchPersistsAndLoadsState(t *testing.T) {
	base := t.TempDir()
	statePath := filepath.Join(base, "data", "workspace.json")
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b")
	c := filepath.Join(base, "c")
	for _, d := range []string{a, b, c} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r := NewRoot(a, Options{StatePath: statePath, DataDir: filepath.Join(base, "data")})
	if err := r.Switch(b); err != nil {
		t.Fatal(err)
	}
	if err := r.Switch(c); err != nil {
		t.Fatal(err)
	}

	// 文件权限 0600 且可由 LoadRoot 恢复。
	st, err := os.Stat(statePath)
	if err != nil {
		t.Fatalf("状态文件未写入: %v", err)
	}
	// Windows 的 os.Chmod 只能控制只读位，无法表达 0600。
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("状态文件权限 = %o, want 600", st.Mode().Perm())
	}
	loaded := LoadRoot(a, Options{StatePath: statePath, DataDir: filepath.Join(base, "data")})
	wantC, _ := CanonicalDir(c)
	wantB, _ := CanonicalDir(b)
	wantA, _ := CanonicalDir(a)
	if loaded.Current() != wantC {
		t.Errorf("恢复的当前目录 = %q, want %q", loaded.Current(), wantC)
	}
	recent := loaded.Recent()
	if len(recent) != 2 || recent[0] != wantB || recent[1] != wantA {
		t.Errorf("恢复的最近目录 = %v, want [%q %q]", recent, wantB, wantA)
	}

	// 最近目录上限 8。
	dirs := []string{a, b, c}
	for i := 0; i < 10; i++ {
		d := filepath.Join(base, "extra-"+string(rune('0'+i)))
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, d)
		if err := r.Switch(d); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var saved State
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Recent) != recentLimit {
		t.Errorf("持久化 recent 数 = %d, want %d", len(saved.Recent), recentLimit)
	}
	if saved.WorkDir != saved.Recent[0] {
		t.Errorf("recent 首位应为当前目录: workDir=%q recent=%v", saved.WorkDir, saved.Recent)
	}
}

func TestLoadRootFallsBackOnInvalidPersistedDir(t *testing.T) {
	base := t.TempDir()
	statePath := filepath.Join(base, "workspace.json")
	fallback := filepath.Join(base, "fallback")
	dataDir := filepath.Join(base, "data")
	insideData := filepath.Join(dataDir, "sub")
	for _, d := range []string{fallback, insideData} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	payload, _ := json.Marshal(State{
		WorkDir: insideData,
		Recent:  []string{insideData, filepath.Join(base, "missing"), fallback},
	})
	if err := os.WriteFile(statePath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	root := LoadRoot(fallback, Options{StatePath: statePath, DataDir: dataDir})
	wantFallback, _ := CanonicalDir(fallback)
	if root.Current() != wantFallback {
		t.Errorf("当前目录 = %q, want fallback %q", root.Current(), wantFallback)
	}
	for _, d := range append([]string{root.Current()}, root.Recent()...) {
		if strings.HasPrefix(d, insideData) || d == insideData {
			t.Errorf("过滤后不应包含数据目录内路径: %v", root.Recent())
		}
	}

	// 损坏文件同理回退。
	if err := os.WriteFile(statePath, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	root = LoadRoot(fallback, Options{StatePath: statePath, DataDir: dataDir})
	if root.Current() != wantFallback {
		t.Errorf("损坏状态文件应回退，got %q", root.Current())
	}
}

func TestRootSwitchPersistenceFailureKeepsMemory(t *testing.T) {
	base := t.TempDir()
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	blocker := filepath.Join(base, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 状态文件父路径是普通文件：目录创建失败，模拟持久化失败。
	r := NewRoot(a, Options{StatePath: filepath.Join(blocker, "workspace.json")})
	wantA, _ := CanonicalDir(a)
	if err := r.Switch(b); err == nil {
		t.Fatal("状态文件不可写时 Switch 应失败")
	}
	if got := r.Current(); got != wantA {
		t.Errorf("持久化失败后 Current() = %q, want %q", got, wantA)
	}
	if recent := r.Recent(); len(recent) != 0 {
		t.Errorf("持久化失败后 Recent() = %v, want 空", recent)
	}
}

func TestRootSwitchCanonicalizesSymlink(t *testing.T) {
	base := t.TempDir()
	a := filepath.Join(base, "a")
	real := filepath.Join(base, "real")
	link := filepath.Join(base, "link")
	for _, d := range []string{a, real} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("当前环境无法创建符号链接：%v", err)
	}
	r := NewRoot(a, Options{})
	if err := r.Switch(link); err != nil {
		t.Fatalf("Switch(link): %v", err)
	}
	wantReal, _ := CanonicalDir(real)
	if got := r.Current(); got != wantReal {
		t.Errorf("Current() = %q, want 解析后的真实路径 %q", got, wantReal)
	}
	if recent := r.Recent(); len(recent) != 1 {
		t.Errorf("Recent() = %v, want 仅原目录（不重复记录链接路径）", recent)
	}
}
