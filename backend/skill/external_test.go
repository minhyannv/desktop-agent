package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// extFixture 准备一个用户技能目录与一个外部技能目录，返回已注册外部技能的 catalog。
func extFixture(t *testing.T) (*SkillCatalog, string) {
	t.Helper()
	skillsDir := t.TempDir()
	c := NewSkillCatalog(skillsDir)
	if err := c.WriteSkill("", validSkillMD("mine", "用户技能", "user body")); err != nil {
		t.Fatalf("准备用户技能失败: %v", err)
	}

	extDir := filepath.Join(t.TempDir(), "hello")
	if err := os.MkdirAll(filepath.Join(extDir, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "references", "info.txt"), []byte("ref content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.SetExternalSkills(map[string][]ExternalSkill{
		"plugin:demo": {{
			Name: "hello",
			Dir:  extDir,
			Skill: Skill{
				Frontmatter:  Frontmatter{Name: "hello", Description: "插件技能"},
				Content:      "raw markdown",
				Instructions: "do the plugin thing",
			},
		}},
	}); err != nil {
		t.Fatalf("SetExternalSkills: %v", err)
	}
	return c, extDir
}

// 外部（插件）技能直接使用自身名称出现在 XML、列表与加载入口；
// 资源读取落在插件技能目录内。
func TestExternalSkillLookupAndXML(t *testing.T) {
	c, extDir := extFixture(t)

	xml := c.ListXML()
	if !strings.Contains(xml, "<name>\nhello\n</name>") {
		t.Errorf("XML 应使用技能自身名称: %s", xml)
	}
	if !strings.Contains(xml, "插件技能") || !strings.Contains(xml, "<name>\nmine\n</name>") {
		t.Errorf("XML 应同时包含插件技能描述与用户技能: %s", xml)
	}

	fm, body, err := c.LoadSkill("hello")
	if err != nil {
		t.Fatalf("LoadSkill(hello) 失败: %v", err)
	}
	if fm.Name != "hello" || fm.Description != "插件技能" || body != "do the plugin thing" {
		t.Errorf("LoadSkill 返回不符: fm=%+v body=%q", fm, body)
	}

	got, err := c.LoadResource("hello", "references/info.txt")
	if err != nil {
		t.Fatalf("LoadResource 外部技能失败: %v", err)
	}
	if string(got) != "ref content" {
		t.Errorf("资源内容 = %q", got)
	}
	if _, err := c.LoadResource("hello", "../escape"); err == nil {
		t.Error("越界资源路径应被拒绝")
	}
	if got, ok := c.Get("hello"); !ok || got.Content != "raw markdown" {
		t.Errorf("Get 外部技能内容不符: %+v ok=%v", got, ok)
	}
	if _, err := os.Stat(extDir); err != nil {
		t.Fatalf("外部技能目录丢失: %v", err)
	}
}

// 外部技能在 UI 快照中标注来源且只读；用户技能保持为空来源。
func TestExternalSkillEntriesReadOnly(t *testing.T) {
	c, _ := extFixture(t)
	entries := c.Entries()
	byName := map[string]SkillEntry{}
	for _, e := range entries {
		byName[e.Name] = e
	}
	ext, ok := byName["hello"]
	if !ok {
		t.Fatalf("Entries 缺少外部技能: %+v", entries)
	}
	if ext.Source != "plugin:demo" || !ext.ReadOnly || !ext.Enabled || ext.Description != "插件技能" {
		t.Errorf("外部技能条目不符: %+v", ext)
	}
	mine, ok := byName["mine"]
	if !ok {
		t.Fatalf("Entries 缺少用户技能: %+v", entries)
	}
	if mine.Source != "" || mine.ReadOnly {
		t.Errorf("用户技能标记不符: %+v", mine)
	}
}

// 外部技能不可编辑/删除；用户技能同名遮蔽插件技能；多个插件重名时按 owner 后写覆盖。
func TestExternalSkillPrecedenceAndProtection(t *testing.T) {
	c, _ := extFixture(t)

	if err := c.WriteSkill("hello", validSkillMD("changed", "d", "b")); err == nil || !strings.Contains(err.Error(), "不可编辑") {
		t.Errorf("编辑外部技能应被拒绝，err=%v", err)
	}
	if err := c.DeleteSkill("hello"); err == nil || !strings.Contains(err.Error(), "不可删除") {
		t.Errorf("删除外部技能应被拒绝，err=%v", err)
	}

	// 用户技能与插件技能同名：允许创建，用户技能生效；删除用户技能后插件技能恢复。
	if err := c.WriteSkill("", validSkillMD("hello", "用户覆盖", "user hello")); err != nil {
		t.Fatalf("创建同名用户技能应成功: %v", err)
	}
	if fm, body, _ := c.LoadSkill("hello"); fm == nil || fm.Description != "用户覆盖" || body != "user hello" {
		t.Fatalf("用户技能应优先: fm=%+v body=%q", fm, body)
	}
	if c.IsExternal("hello") {
		t.Error("被用户技能遮蔽后不应标记为外部技能")
	}
	if err := c.DeleteSkill("hello"); err != nil {
		t.Fatalf("删除用户技能失败: %v", err)
	}
	if fm, _, _ := c.LoadSkill("hello"); fm == nil || fm.Description != "插件技能" {
		t.Fatalf("删除用户技能后应恢复插件技能: %+v", fm)
	}

	// 外部技能与用户技能重名：注册不报错，用户技能仍优先。
	if err := c.SetExternalSkills(map[string][]ExternalSkill{
		"plugin:demo": {{
			Name:  "mine",
			Dir:   t.TempDir(),
			Skill: Skill{Frontmatter: Frontmatter{Name: "mine", Description: "插件冲突"}},
		}},
	}); err != nil {
		t.Fatalf("与用户技能同名的外部技能注册不应失败: %v", err)
	}
	if fm, _, _ := c.LoadSkill("mine"); fm == nil || fm.Description != "用户技能" {
		t.Fatalf("用户技能应保持优先: %+v", fm)
	}
	if c.IsExternal("mine") {
		t.Error("被用户技能遮蔽的 mine 不应标记为外部")
	}

	// 多个插件提供同名技能：后写（owner 字典序靠后）覆盖先写，并标记为外部。
	if err := c.SetExternalSkills(map[string][]ExternalSkill{
		"plugin:a": {{Name: "dup", Dir: t.TempDir(), Skill: Skill{Frontmatter: Frontmatter{Name: "dup", Description: "a"}}}},
		"plugin:b": {{Name: "dup", Dir: t.TempDir(), Skill: Skill{Frontmatter: Frontmatter{Name: "dup", Description: "b"}}}},
	}); err != nil {
		t.Fatalf("SetExternalSkills: %v", err)
	}
	if fm, _, _ := c.LoadSkill("dup"); fm == nil || fm.Description != "b" {
		t.Fatalf("后写插件应覆盖先写: %+v", fm)
	}
	for _, e := range c.Entries() {
		if e.Name == "dup" && (e.Source != "plugin:b" || !e.ReadOnly) {
			t.Fatalf("重名插件技能应只列生效条目: %+v", e)
		}
	}

	// 清空后外部技能消失，用户技能不受影响。
	c.ClearExternalSkills()
	if _, ok := c.Get("dup"); ok {
		t.Error("ClearExternalSkills 后不应还能查到外部技能")
	}
	if _, ok := c.Get("mine"); !ok {
		t.Error("清空外部技能不应影响用户技能")
	}
}

// 外部技能受启用判定回调约束（nil 回调时全部启用）。
func TestExternalSkillEnabledFn(t *testing.T) {
	c, _ := extFixture(t)
	c.SetEnabledFn(func(name string) bool { return name != "hello" })
	if _, _, err := c.LoadSkill("hello"); err == nil {
		t.Errorf("被禁用的外部技能不可加载，err=%v", err)
	} else if !strings.Contains(err.Error(), "禁用") && !strings.Contains(err.Error(), "disabled") {
		t.Errorf("被禁用技能错误应说明原因，err=%v", err)
	}
	if strings.Contains(c.ListXML(), "hello") {
		t.Error("被禁用的外部技能不应出现在 XML 中")
	}
	for _, e := range c.Entries() {
		if e.Name == "hello" && e.Enabled {
			t.Error("被禁用的外部技能 Enabled 应为 false")
		}
	}
}

// IsExternal 区分外部与用户技能；ListXMLFiltered 仅过滤外部技能，
// 用户技能不受 allowExternal 影响（nil 表示全部允许）。
func TestExternalSkillFilteredXMLAndIsExternal(t *testing.T) {
	c, _ := extFixture(t)
	if !c.IsExternal("hello") {
		t.Error("hello 应为外部技能")
	}
	if c.IsExternal("mine") {
		t.Error("用户技能不应标记为外部")
	}
	if c.IsExternal("missing") {
		t.Error("不存在的技能不应标记为外部")
	}

	all := c.ListXMLFiltered(nil)
	if !strings.Contains(all, "hello") || !strings.Contains(all, "mine") {
		t.Errorf("nil 过滤器应包含全部技能: %s", all)
	}
	filtered := c.ListXMLFiltered(func(name string) bool { return false })
	if strings.Contains(filtered, "<name>\nhello\n</name>") {
		t.Errorf("不允许的外部技能不应出现: %s", filtered)
	}
	if !strings.Contains(filtered, "<name>\nmine\n</name>") {
		t.Errorf("用户技能不应被过滤: %s", filtered)
	}
	onlyHello := c.ListXMLFiltered(func(name string) bool { return name == "hello" })
	if !strings.Contains(onlyHello, "<name>\nhello\n</name>") || !strings.Contains(onlyHello, "<name>\nmine\n</name>") {
		t.Errorf("允许 hello 时应包含外部与用户技能: %s", onlyHello)
	}

	// 过滤与禁用叠加：被禁用的外部技能即使允许也不出现。
	c.SetEnabledFn(func(name string) bool { return name != "hello" })
	if got := c.ListXMLFiltered(func(string) bool { return true }); strings.Contains(got, "hello") {
		t.Errorf("禁用技能不应出现（即使过滤允许）: %s", got)
	}
}
