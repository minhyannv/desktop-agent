package skill

import (
	"archive/zip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"desktop-agent/backend/fileutil"
)

// makeZip 在临时路径构造一个 zip 文件：files 为「路径 → 内容」。
func makeZip(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for name, content := range files {
		entry, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// 解压落盘即按 0600、0700，数据文件权限不依赖启动后的补收紧。
func TestExtractZipFileWritesPrivateFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 无 POSIX 权限位")
	}
	zipPath := makeZip(t, map[string]string{"SKILL.md": "x"})
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	dest := filepath.Join(t.TempDir(), "nested", "SKILL.md")
	remaining := uint64(importMaxTotalSize)
	if err := extractZipFile(r.File[0], dest, &remaining); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != fileutil.FilePerm {
		t.Errorf("解压文件权限 = %o, want %o", got, fileutil.FilePerm)
	}
	dinfo, err := os.Stat(filepath.Dir(dest))
	if err != nil {
		t.Fatal(err)
	}
	if got := dinfo.Mode().Perm(); got != fileutil.DirPerm {
		t.Errorf("解压目录权限 = %o, want %o", got, fileutil.DirPerm)
	}
}

// 解压总量按实际写入字节计算，不能只看 zip 自报的 UncompressedSize64。
func TestExtractZipFileEnforcesActualBudget(t *testing.T) {
	zipPath := makeZip(t, map[string]string{
		"SKILL.md": strings.Repeat("x", 128),
	})
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if len(r.File) != 1 {
		t.Fatalf("zip 条目数=%d", len(r.File))
	}

	remaining := uint64(16) // 远小于真实内容 128B。
	dest := filepath.Join(t.TempDir(), "SKILL.md")
	if err := extractZipFile(r.File[0], dest, &remaining); err == nil {
		t.Fatal("实际解压超出剩余额度时应报错")
	}
}

// 布局一：包根含单个技能目录（<name>/SKILL.md + 资源）。
func TestImportSkillZipNestedLayout(t *testing.T) {
	skillsDir := t.TempDir()
	c := NewSkillCatalog(skillsDir)

	zipPath := makeZip(t, map[string]string{
		"demo/SKILL.md":            validSkillMD("demo", "演示技能", "指令"),
		"demo/references/guide.md": "指南内容",
		"demo/assets/tpl.txt":      "模板",
	})
	name, err := c.ImportSkillZip(zipPath)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if name != "demo" {
		t.Errorf("导入名=%q, want demo", name)
	}
	if _, err := os.Stat(filepath.Join(skillsDir, "demo", "SKILL.md")); err != nil {
		t.Error("SKILL.md 未落位")
	}
	data, err := os.ReadFile(filepath.Join(skillsDir, "demo", "references", "guide.md"))
	if err != nil || string(data) != "指南内容" {
		t.Errorf("资源文件未解压: %v %q", err, data)
	}
	if s, ok := c.Get("demo"); !ok || s.Description != "演示技能" {
		t.Errorf("导入后注册表不符: %+v", s)
	}
	// 资源可经 LoadResource 读取。
	if _, err := c.LoadResource("demo", "references/guide.md"); err != nil {
		t.Errorf("LoadResource 失败: %v", err)
	}
}

// 布局二：包根直接是 SKILL.md（目录名取 frontmatter.name）。
func TestImportSkillZipRootLayout(t *testing.T) {
	skillsDir := t.TempDir()
	c := NewSkillCatalog(skillsDir)

	zipPath := makeZip(t, map[string]string{
		"SKILL.md": validSkillMD("plain-skill", "根布局技能", "指令"),
	})
	name, err := c.ImportSkillZip(zipPath)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if name != "plain-skill" {
		t.Errorf("导入名=%q", name)
	}
	if _, ok := c.Get("plain-skill"); !ok {
		t.Error("导入后应可查")
	}
}

// 拒绝场景：目录名与 frontmatter name 不一致、无 SKILL.md、
// 多顶层目录、frontmatter 不合规、目标已存在。
func TestImportSkillZipRejections(t *testing.T) {
	c := NewSkillCatalog(t.TempDir())

	// 目录名与 name 不一致
	zipPath := makeZip(t, map[string]string{"dir/SKILL.md": validSkillMD("other", "d", "b")})
	if _, err := c.ImportSkillZip(zipPath); err == nil {
		t.Error("目录名与 name 不一致应报错")
	}

	// 无 SKILL.md。
	zipPath = makeZip(t, map[string]string{"dir/readme.txt": "x"})
	if _, err := c.ImportSkillZip(zipPath); err == nil {
		t.Error("缺 SKILL.md 应报错")
	}

	// 多顶层目录
	zipPath = makeZip(t, map[string]string{
		"a/SKILL.md": validSkillMD("a", "d", "b"),
		"b/SKILL.md": validSkillMD("b", "d", "b"),
	})
	if _, err := c.ImportSkillZip(zipPath); err == nil {
		t.Error("多技能包应报错")
	}

	// frontmatter 不合规
	zipPath = makeZip(t, map[string]string{"bad/SKILL.md": "---\nname: Bad\ndescription: d\n---\n\nb"})
	if _, err := c.ImportSkillZip(zipPath); err == nil {
		t.Error("不合规 frontmatter 应报错")
	}

	// 目标已存在：不覆盖
	_ = c.WriteSkill("", validSkillMD("exists", "d", "原内容"))
	zipPath = makeZip(t, map[string]string{"exists/SKILL.md": validSkillMD("exists", "d", "覆盖内容")})
	if _, err := c.ImportSkillZip(zipPath); err == nil {
		t.Error("同名技能已存在应报错")
	}
	if s, _ := c.Get("exists"); s.Instructions != "原内容" {
		t.Error("冲突导入覆盖了既有技能")
	}
}

// zip-slip：条目路径含 ../ 逃逸或绝对路径时拒绝导入。
func TestImportSkillZipZipSlip(t *testing.T) {
	skillsDir := t.TempDir()
	c := NewSkillCatalog(skillsDir)

	// 手工构造恶意 zip：路径含 ../
	path := filepath.Join(t.TempDir(), "evil.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	entry, _ := w.Create("../escaped.txt")
	_, _ = entry.Write([]byte("evil"))
	_ = w.Close()
	_ = f.Close()

	if _, err := c.ImportSkillZip(path); err == nil {
		t.Error("zip-slip 应被拦截")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(skillsDir), "escaped.txt")); err == nil {
		t.Error("文件逃逸到了目标目录之外")
	}
}

// 坏包（非 zip 文件）报错且不影响注册表。
func TestImportSkillZipNotAZip(t *testing.T) {
	dir := t.TempDir()
	c := NewSkillCatalog(dir)
	fake := filepath.Join(dir, "fake.zip")
	if err := os.WriteFile(fake, []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ImportSkillZip(fake); err == nil {
		t.Error("非 zip 文件应报错")
	}
	if got := len(c.Entries()); got != 0 {
		t.Errorf("注册表应不受影响，实际 %d 项", got)
	}
}

// cleanZipPath 的清洗规则。
func TestCleanZipPath(t *testing.T) {
	valid := map[string]string{
		"SKILL.md":             "SKILL.md",
		"dir/SKILL.md":         "dir/SKILL.md",
		"dir/sub/file.txt":     "dir/sub/file.txt",
		"./dir/file.txt":       "dir/file.txt",
		"C:\\dir\\file.txt":    "",         // 盘符拒绝
		"/abs/path.txt":        "",         // 绝对路径拒绝
		"../escape.txt":        "",         // 逃逸拒绝
		"dir/../../escape.txt": "",         // 深层逃逸拒绝
		"a..b.txt":             "a..b.txt", // 文件名中的 .. 不是逃逸段
	}
	for in, want := range valid {
		if got := cleanZipPath(in); got != want {
			t.Errorf("cleanZipPath(%q)=%q, want %q", in, got, want)
		}
	}
	// 反斜杠统一为斜杠后按正斜杠规则处理。
	if got := cleanZipPath(`dir\file.txt`); got != "dir/file.txt" {
		t.Errorf("反斜杠路径=%q", got)
	}
	if got := cleanZipPath(`..\escape.txt`); got != "" {
		t.Errorf("反斜杠逃逸应拒绝, got %q", got)
	}
}
