package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadRegistrySeedsFallback(t *testing.T) {
	base := t.TempDir()
	fallback := filepath.Join(base, "fallback")
	if err := os.MkdirAll(fallback, 0o700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(base, "workspaces.json")
	r := LoadRegistry(fallback, state, filepath.Join(base, "data"))
	list := r.List()
	if len(list) != 1 {
		t.Fatalf("初始工作区数量 = %d, want 1", len(list))
	}
	want, _ := CanonicalDir(fallback)
	if list[0].Path != want || list[0].Name != "fallback" {
		t.Fatalf("初始工作区 = %+v", list[0])
	}
	if _, err := os.Stat(state); err != nil {
		t.Fatalf("应持久化 workspaces.json: %v", err)
	}
}

func TestRegistryAddRenameRemovePersist(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b")
	for _, d := range []string{dataDir, a, b} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	state := filepath.Join(base, "workspaces.json")
	r := LoadRegistry(a, state, dataDir)
	wsA, ok := r.First()
	if !ok {
		t.Fatal("应播种默认工作区")
	}
	if wsA.IsGit {
		t.Errorf("普通目录不应标记为 git")
	}
	// 重复添加返回已有项。
	dup, err := r.Add(a, false)
	if err != nil || dup.ID != wsA.ID {
		t.Fatalf("重复 Add = (%+v, %v), want existing", dup, err)
	}
	wsB, err := r.Add(b, true)
	if err != nil {
		t.Fatalf("Add b: %v", err)
	}
	if wsB.Name != "b" || !wsB.IsGit || wsB.ID == "" {
		t.Fatalf("Add b = %+v", wsB)
	}
	loaded := LoadRegistry("", state, dataDir)
	got, ok := loaded.Get(wsB.ID)
	if !ok || got.Name != "b" || !got.IsGit {
		t.Fatalf("重载后 = (%+v, %v)", got, ok)
	}
	if err := loaded.Remove(wsA.ID); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	loaded2 := LoadRegistry("", state, dataDir)
	if _, ok := loaded2.Get(wsA.ID); ok {
		t.Errorf("移除后不应仍存在")
	}
	if list := loaded2.List(); len(list) != 1 || list[0].ID != wsB.ID {
		t.Errorf("移除后列表 = %+v", list)
	}
}

func TestRegistryRollsBackInMemoryStateOnPersistFailure(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state-is-a-dir")
	if err := os.Mkdir(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(base, "existing")
	target := filepath.Join(base, "target")
	for _, d := range []string{existing, target} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r := &Registry{path: stateDir, list: []Workspace{{ID: "ws-existing", Name: "existing", Path: existing}}}
	if _, err := r.Add(target, false); err == nil {
		t.Fatal("写盘失败时 Add 应返回错误")
	}
	if list := r.List(); len(list) != 1 || list[0].ID != "ws-existing" {
		t.Fatalf("Add 写盘失败后内存列表应回滚: %+v", list)
	}
	if err := r.Remove("ws-existing"); err == nil {
		t.Fatal("写盘失败时 Remove 应返回错误")
	}
	if list := r.List(); len(list) != 1 || list[0].ID != "ws-existing" {
		t.Fatalf("Remove 写盘失败后内存列表应回滚: %+v", list)
	}
}

func TestRegistryRejectsDataDirectoryOverlap(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{dataDir, filepath.Join(dataDir, "nested"), outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r := LoadRegistry(outside, "", dataDir)
	for _, dir := range []string{dataDir, filepath.Join(dataDir, "nested"), base} {
		if _, err := r.Add(dir, false); err == nil {
			t.Errorf("Add(%q) 应与数据目录重叠被拒绝", dir)
		}
	}
}

func TestLoadRegistryIgnoresInvalidEntries(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	a := filepath.Join(base, "a")
	for _, d := range []string{dataDir, a} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	state := filepath.Join(base, "workspaces.json")
	content := `{"workspaces":[
		{"id":"ws-a","name":"A","path":"` + filepath.ToSlash(a) + `"},
		{"id":"ws-a","name":"dup-id","path":"` + filepath.ToSlash(base) + `"},
		{"id":"ws-bad","name":"data","path":"` + filepath.ToSlash(dataDir) + `"},
		{"id":"","name":"empty","path":"` + filepath.ToSlash(a) + `"}
	]}`
	if err := os.WriteFile(state, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	r := LoadRegistry("", state, dataDir)
	list := r.List()
	if len(list) != 1 || list[0].ID != "ws-a" {
		t.Fatalf("过滤后列表 = %+v", list)
	}
	// 损坏 JSON 回退为空列表（不播种 fallback 为空的场景）。
	if err := os.WriteFile(state, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = LoadRegistry("", state, dataDir)
	if len(r.List()) != 0 {
		t.Fatalf("损坏状态应回退为空列表, got %+v", r.List())
	}
}

func TestStaticAndSafePath(t *testing.T) {
	base := t.TempDir()
	p := Static(base)
	dir, release := p.Hold()
	if dir != base {
		t.Fatalf("Hold dir = %q", dir)
	}
	release()
	if p.Current() != base {
		t.Fatalf("Current = %q", p.Current())
	}
	got, err := SafePath(base, "sub/file.txt")
	if err != nil {
		t.Fatalf("SafePath: %v", err)
	}
	if rel, ok := WorkspaceRel(base, got); !ok || rel != filepath.Join("sub", "file.txt") {
		t.Errorf("WorkspaceRel = %q, %v", rel, ok)
	}
	if _, err := SafePath(base, "../escape.txt"); err == nil {
		t.Errorf("越界路径应被拒绝")
	}
}
