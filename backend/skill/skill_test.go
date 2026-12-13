package skill

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// validSkillMD 返回一份合规的完整 SKILL.md 内容。
func validSkillMD(name, desc, body string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s", name, desc, body)
}

// 新建技能：目录名取 frontmatter.name，SKILL.md 原样落盘，注册表可查。
func TestWriteSkillCreatesFileAndRegistry(t *testing.T) {
	dir := t.TempDir()
	c := NewSkillCatalog(dir)

	content := validSkillMD("pdf-summary", "总结 PDF 文档", "正文内容")
	if err := c.WriteSkill("", content); err != nil {
		t.Fatalf("WriteSkill 失败: %v", err)
	}
	skPath := filepath.Join(dir, "pdf-summary", "SKILL.md")
	if _, err := os.Stat(skPath); err != nil {
		t.Fatalf("SKILL.md 未写出到 %s: %v", skPath, err)
	}

	s, ok := c.Get("pdf-summary")
	if !ok {
		t.Fatal("写入后 Get 找不到技能")
	}
	if s.Name != "pdf-summary" || s.Description != "总结 PDF 文档" || s.Instructions != "正文内容" {
		t.Errorf("读回字段不符: %+v", s)
	}
	// 写盘时规范化尾换行，注册表内容为磁盘实际内容。
	if s.Content != content+"\n" {
		t.Errorf("Content 应为写盘后的完整内容: %q", s.Content)
	}
}

// 内容不含合规 frontmatter 时拒绝写入（用户手填完整内容，后端校验兜底）。
func TestWriteSkillRejectsInvalidContent(t *testing.T) {
	c := NewSkillCatalog(t.TempDir())
	cases := []struct {
		name    string
		content string
	}{
		{"无 frontmatter", "只有正文"},
		{"name 缺失", "---\ndescription: d\n---\n\nb"},
		{"name 含大写", "---\nname: BadName\ndescription: d\n---\n\nb"},
		{"name 含中文", "---\nname: 技能\ndescription: d\n---\n\nb"},
		{"name 连字符开头", "---\nname: -bad\ndescription: d\n---\n\nb"},
		{"name 连续连字符", "---\nname: a--b\ndescription: d\n---\n\nb"},
		{"description 缺失", "---\nname: ok\ndescription:\n---\n\nb"},
		{"未知字段", "---\nname: ok\ndescription: d\nunknown: x\n---\n\nb"},
		{"缺少闭合分隔", "---\nname: ok\ndescription: d\n\nb"},
	}
	for _, tc := range cases {
		if err := c.WriteSkill("", tc.content); err == nil {
			t.Errorf("%s: 应校验失败但写入成功", tc.name)
		}
	}
	if got := len(c.Entries()); got != 0 {
		t.Errorf("校验失败后注册表应为空，实际 %d 项", got)
	}
}

// 编辑改名：新名落盘、旧目录删除，撞上既有技能报错且不覆盖。
func TestWriteSkillRenameAndConflict(t *testing.T) {
	dir := t.TempDir()
	c := NewSkillCatalog(dir)
	if err := c.WriteSkill("", validSkillMD("old", "d", "b")); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteSkill("", validSkillMD("taken", "d", "b")); err != nil {
		t.Fatal(err)
	}

	// 改名：old → renamed。
	if err := c.WriteSkill("old", validSkillMD("renamed", "d", "b2")); err != nil {
		t.Fatalf("改名失败: %v", err)
	}
	if _, ok := c.Get("renamed"); !ok {
		t.Error("新名应可查")
	}
	if _, ok := c.Get("old"); ok {
		t.Error("旧名应消失")
	}
	if _, err := os.Stat(filepath.Join(dir, "old")); err == nil {
		t.Error("旧目录应被删除")
	}

	// 改名撞上 taken：报错，taken 内容不被覆盖。
	err := c.WriteSkill("renamed", validSkillMD("taken", "d", "evil"))
	if err == nil || !strings.Contains(err.Error(), "taken") {
		t.Fatalf("撞名应报错, got %v", err)
	}
	s, _ := c.Get("taken")
	if s.Instructions == "evil" {
		t.Error("撞名时既有技能被覆盖")
	}

	// 编辑不改名：覆盖自身。
	if err := c.WriteSkill("renamed", validSkillMD("renamed", "d", "b3")); err != nil {
		t.Fatalf("同名覆盖失败: %v", err)
	}
	if s, _ := c.Get("renamed"); s.Instructions != "b3" {
		t.Errorf("覆盖后正文应为 b3, got %q", s.Instructions)
	}
}

// 改名入口只接受注册表中存在的 srcName，杜绝经由该参数删除任意目录。
func TestWriteSkillRejectsUnregisteredSourceName(t *testing.T) {
	root := t.TempDir()
	skillsDir := filepath.Join(root, "skills")
	c := NewSkillCatalog(skillsDir)
	if err := c.WriteSkill("", validSkillMD("keep", "d", "b")); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(root, "victim")
	if err := os.MkdirAll(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, "data.txt"), []byte("do not delete"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 未注册的 srcName（哪怕是相对路径逃逸）必须被拒绝。
	err := c.WriteSkill("../victim", validSkillMD("renamed", "d", "b2"))
	if err == nil {
		t.Fatal("未注册技能名应报错")
	}
	if _, err := os.Stat(filepath.Join(victim, "data.txt")); err != nil {
		t.Fatalf("victim 目录不应被删除: %v", err)
	}
	if _, ok := c.Get("keep"); !ok {
		t.Error("合法技能不应受影响")
	}
}

// 扫描严格模式：name 与目录名不一致、frontmatter 不合规的目录跳过。
func TestScanSkipsInvalidSkills(t *testing.T) {
	dir := t.TempDir()
	write := func(sub, content string) {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, sub, "SKILL.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("good", validSkillMD("good", "d", "b"))
	write("mismatch", validSkillMD("other-name", "d", "b"))                 // name ≠ 目录名 → 跳过
	write("nofront", "只有正文")                                                // 无 frontmatter → 跳过
	write("badname", validSkillMD("BadName", "d", "b"))                     // name 不合规 → 跳过
	if err := os.MkdirAll(filepath.Join(dir, "empty"), 0o755); err != nil { // 无 SKILL.md → 跳过
		t.Fatal(err)
	}

	c := NewSkillCatalog(dir)
	if got := len(c.Entries()); got != 1 {
		t.Fatalf("应只收录 1 个合规技能，实际 %d", got)
	}
	if _, ok := c.Get("good"); !ok {
		t.Error("合规技能应可查")
	}
}

// 删除后注册表与磁盘目录同步消失，删除不存在的技能返回错误。
func TestDeleteSkill(t *testing.T) {
	dir := t.TempDir()
	c := NewSkillCatalog(dir)
	_ = c.WriteSkill("", validSkillMD("temp-skill", "d", "b"))
	if err := c.DeleteSkill("temp-skill"); err != nil {
		t.Fatalf("DeleteSkill 失败: %v", err)
	}
	if _, ok := c.Get("temp-skill"); ok {
		t.Error("删除后 Get 仍能找到技能")
	}
	if _, err := os.Stat(filepath.Join(dir, "temp-skill")); err == nil {
		t.Error("删除后目录仍存在")
	}
	if err := c.DeleteSkill("不存在"); err == nil {
		t.Error("删除不存在技能应返回错误")
	}
}

// LoadSkill 返回 frontmatter 与指令正文，不存在与禁用都返回错误。
func TestLoadSkill(t *testing.T) {
	c := NewSkillCatalog(t.TempDir())
	_ = c.WriteSkill("", validSkillMD("demo", "演示技能", "指令正文"))

	fm, instructions, err := c.LoadSkill("demo")
	if err != nil {
		t.Fatalf("LoadSkill 失败: %v", err)
	}
	if fm.Name != "demo" || fm.Description != "演示技能" {
		t.Errorf("frontmatter 不符: %+v", fm)
	}
	if instructions != "指令正文" {
		t.Errorf("Instructions=%q", instructions)
	}
	if _, _, err := c.LoadSkill("ghost"); err == nil {
		t.Error("加载不存在的技能应报错")
	}

	c.SetEnabledFn(func(name string) bool { return name != "demo" })
	if _, _, err := c.LoadSkill("demo"); err == nil {
		t.Error("加载禁用技能应报错")
	}
}

// LoadResource 只放行 references/、assets/、scripts/ 三个子目录，防穿越。
func TestLoadResource(t *testing.T) {
	dir := t.TempDir()
	c := NewSkillCatalog(dir)
	_ = c.WriteSkill("", validSkillMD("demo", "d", "b"))
	// 直接在技能目录下放资源与一个「敏感」文件。
	skillDir := filepath.Join(dir, "demo")
	_ = os.MkdirAll(filepath.Join(skillDir, "references"), 0o755)
	_ = os.WriteFile(filepath.Join(skillDir, "references", "guide.md"), []byte("指南"), 0o644)
	_ = os.WriteFile(filepath.Join(skillDir, "SKILL.md.bak"), []byte("备份"), 0o644)

	data, err := c.LoadResource("demo", "references/guide.md")
	if err != nil || string(data) != "指南" {
		t.Fatalf("读取合法资源失败: %v %q", err, data)
	}
	for _, p := range []string{"SKILL.md", "../demo/SKILL.md", "SKILL.md.bak", "references/../../demo/SKILL.md"} {
		if _, err := c.LoadResource("demo", p); err == nil {
			t.Errorf("路径 %q 应被拒绝", p)
		}
	}
	if _, err := c.LoadResource("ghost", "references/guide.md"); err == nil {
		t.Error("不存在技能应报错")
	}
}

// dirLinkers 返回测试覆盖的目录链接创建方式，符号链接以及 Windows 的 junction。
// 两者在 Go 里都报告为符号链接类型，但解析行为不同（EvalSymlinks 穿过 junction 会报错），需分别验证。
// 创建不了对应链接的子测试跳过。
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

// 技能目录内的链接可以把白名单子目录指到技能目录外，词法前缀检查放行，
// 必须由物理路径校验拦住（第三方技能包带一个链接即可读取主机文件）。
func TestLoadResourceRejectsLinkEscape(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("主机秘密"), 0o600); err != nil {
		t.Fatal(err)
	}
	for linkType, makeLink := range dirLinkers() {
		t.Run(linkType, func(t *testing.T) {
			dir := t.TempDir()
			c := NewSkillCatalog(dir)
			_ = c.WriteSkill("", validSkillMD("demo", "d", "b"))
			skillDir := filepath.Join(dir, "demo")
			res := filepath.Join(skillDir, "references")
			if err := os.MkdirAll(res, 0o755); err != nil {
				t.Fatal(err)
			}

			// 目录链接：references/outdir → 技能目录外。
			makeLink(t, filepath.Join(res, "outdir"), outside)
			if data, err := c.LoadResource("demo", "references/outdir/secret.txt"); err == nil {
				t.Errorf("经目录链接读取技能目录外的文件应被拒绝，实际读到 %q", data)
			}

			// 技能目录内的正常资源不受影响。
			if err := os.WriteFile(filepath.Join(res, "guide.md"), []byte("指南"), 0o644); err != nil {
				t.Fatal(err)
			}
			if data, err := c.LoadResource("demo", "references/guide.md"); err != nil || string(data) != "指南" {
				t.Errorf("技能目录内的正常资源应可读取: %v %q", err, data)
			}
		})
	}
}

// 文件链接：references/evil.md → 技能目录外的文件（符号链接需要相应权限，没有则跳过）。
func TestLoadResourceRejectsFileLinkEscape(t *testing.T) {
	dir := t.TempDir()
	c := NewSkillCatalog(dir)
	_ = c.WriteSkill("", validSkillMD("demo", "d", "b"))
	res := filepath.Join(dir, "demo", "references")
	if err := os.MkdirAll(res, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("主机秘密"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(res, "evil.md")); err != nil {
		t.Skipf("当前环境无法创建符号链接：%v", err)
	}
	if data, err := c.LoadResource("demo", "references/evil.md"); err == nil {
		t.Errorf("经文件链接读取技能目录外的文件应被拒绝，实际读到 %q", data)
	}
}

// 资源文件不得超过 maxResourceSize（内容整体进内存与模型上下文），目录路径不得当作资源读取。
func TestLoadResourceSizeLimit(t *testing.T) {
	dir := t.TempDir()
	c := NewSkillCatalog(dir)
	_ = c.WriteSkill("", validSkillMD("demo", "d", "b"))
	res := filepath.Join(dir, "demo", "references")
	if err := os.MkdirAll(res, 0o755); err != nil {
		t.Fatal(err)
	}

	// 稀疏文件：只设长度不写内容，瞬时构造出超限文件。
	big := filepath.Join(res, "big.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxResourceSize + 1); err != nil {
		f.Close()
		t.Skipf("当前文件系统不支持稀疏文件：%v", err)
	}
	f.Close()
	if data, err := c.LoadResource("demo", "references/big.bin"); err == nil {
		t.Errorf("超限资源应被拒绝，实际读到 %d 字节", len(data))
	}

	if _, err := c.LoadResource("demo", "references"); err == nil {
		t.Error("目录不应被当作资源读取")
	}
	if _, err := c.LoadResource("demo", "references/missing.md"); err == nil {
		t.Error("不存在的资源应报错")
	}
}

// ListResources 列出三个白名单目录下的全部文件（相对技能目录）。
func TestListResources(t *testing.T) {
	dir := t.TempDir()
	c := NewSkillCatalog(dir)
	_ = c.WriteSkill("", validSkillMD("demo", "d", "b"))
	skillDir := filepath.Join(dir, "demo")
	for _, p := range []string{"references/a.md", "assets/tpl.txt", "scripts/run.sh"} {
		full := filepath.Join(skillDir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res, err := c.ListResources("demo")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"assets/tpl.txt", "references/a.md", "scripts/run.sh"}
	if len(res) != len(want) {
		t.Fatalf("资源数=%d, want %d: %v", len(res), len(want), res)
	}
	for i := range want {
		if res[i] != want[i] {
			t.Errorf("res[%d]=%q, want %q", i, res[i], want[i])
		}
	}
}

// ListXML 输出 available_skills XML，禁用技能不出现，无技能返回空。
func TestListXML(t *testing.T) {
	c := NewSkillCatalog(t.TempDir())
	if c.ListXML() != "" {
		t.Error("无技能时应返回空串")
	}
	_ = c.WriteSkill("", validSkillMD("a", "描述<A>", "b"))
	xml := c.ListXML()
	if !strings.Contains(xml, "<available_skills>") || !strings.Contains(xml, "描述&lt;A&gt;") {
		t.Errorf("XML 不符: %q", xml)
	}
	c.SetEnabledFn(func(string) bool { return false })
	if c.ListXML() != "" {
		t.Error("全部禁用时应返回空串")
	}
}

// 并发读写注册表（-race 下验证 RWMutex 保护，不触发 map 并发读写 fatal）。
func TestSkillCatalogConcurrentAccess(t *testing.T) {
	c := NewSkillCatalog(t.TempDir())
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := c.WriteSkill("", validSkillMD(fmt.Sprintf("s%d", i), "d", "b")); err != nil {
				t.Errorf("并发 WriteSkill 失败: %v", err)
			}
		}(i)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.ListXML()
			_, _ = c.Get("s0")
			_, _, _ = c.LoadSkill("s0")
			_ = c.Entries()
			_, _ = c.ListResources("s0")
		}()
	}
	wg.Wait()
	if got := len(c.Entries()); got != 4 {
		t.Errorf("并发写后技能数=%d, want 4", got)
	}
}
