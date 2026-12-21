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
			Name: "demo:hello",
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

// 外部（插件）技能以 插件名:技能名 别名出现在 XML、列表与加载入口；
// 资源读取落在插件技能目录内。
func TestExternalSkillLookupAndXML(t *testing.T) {
	c, extDir := extFixture(t)

	xml := c.ListXML()
	if !strings.Contains(xml, "<name>\ndemo:hello\n</name>") {
		t.Errorf("XML 应使用命名空间别名: %s", xml)
	}
	if !strings.Contains(xml, "插件技能") || !strings.Contains(xml, "<name>\nmine\n</name>") {
		t.Errorf("XML 应同时包含插件技能描述与用户技能: %s", xml)
	}

	fm, body, err := c.LoadSkill("demo:hello")
	if err != nil {
		t.Fatalf("LoadSkill(别名) 失败: %v", err)
	}
	if fm.Name != "demo:hello" || fm.Description != "插件技能" || body != "do the plugin thing" {
		t.Errorf("LoadSkill 返回不符: fm=%+v body=%q", fm, body)
	}

	got, err := c.LoadResource("demo:hello", "references/info.txt")
	if err != nil {
		t.Fatalf("LoadResource 外部技能失败: %v", err)
	}
	if string(got) != "ref content" {
		t.Errorf("资源内容 = %q", got)
	}
	if _, err := c.LoadResource("demo:hello", "../escape"); err == nil {
		t.Error("越界资源路径应被拒绝")
	}
	if got, ok := c.Get("demo:hello"); !ok || got.Content != "raw markdown" {
		t.Errorf("Get 外部技能内容不符: %+v ok=%v", got, ok)
	}
	// 外部技能目录本身仅作资源根，确认 fixture 路径确实被使用。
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
	ext, ok := byName["demo:hello"]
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

// 外部技能不可编辑/删除/覆盖；重新注册时冲突整体失败并保留原集合。
func TestExternalSkillWriteProtectionAndCollision(t *testing.T) {
	c, _ := extFixture(t)

	if err := c.WriteSkill("demo:hello", validSkillMD("changed", "d", "b")); err == nil || !strings.Contains(err.Error(), "不可编辑") {
		t.Errorf("编辑外部技能应被拒绝，err=%v", err)
	}
	if err := c.DeleteSkill("demo:hello"); err == nil || !strings.Contains(err.Error(), "不可删除") {
		t.Errorf("删除外部技能应被拒绝，err=%v", err)
	}

	// 新集合与用户技能同名：整体失败，原有外部技能不被清空。
	err := c.SetExternalSkills(map[string][]ExternalSkill{
		"plugin:other": {{
			Name:  "mine",
			Dir:   t.TempDir(),
			Skill: Skill{Frontmatter: Frontmatter{Name: "mine", Description: "冲突"}},
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "与现有技能重名") {
		t.Errorf("与用户技能重名应整体失败，err=%v", err)
	}
	if _, ok := c.Get("demo:hello"); !ok {
		t.Error("冲突失败后应保留原有外部技能")
	}

	// 集合内别名重复：同样整体失败。
	if err := c.SetExternalSkills(map[string][]ExternalSkill{
		"plugin:a": {{Name: "dup", Dir: t.TempDir(), Skill: Skill{Frontmatter: Frontmatter{Name: "x", Description: "d"}}}},
		"plugin:b": {{Name: "dup", Dir: t.TempDir(), Skill: Skill{Frontmatter: Frontmatter{Name: "y", Description: "d"}}}},
	}); err == nil || !strings.Contains(err.Error(), "重名") {
		t.Errorf("重复别名应失败，err=%v", err)
	}
	if _, ok := c.Get("demo:hello"); !ok {
		t.Error("重复别名失败后应保留原有外部技能")
	}

	// 清空后外部技能消失，用户技能不受影响。
	c.ClearExternalSkills()
	if _, ok := c.Get("demo:hello"); ok {
		t.Error("ClearExternalSkills 后不应还能查到外部技能")
	}
	if _, ok := c.Get("mine"); !ok {
		t.Error("清空外部技能不应影响用户技能")
	}
}

// 外部技能受启用判定回调约束（nil 回调时全部启用）。
func TestExternalSkillEnabledFn(t *testing.T) {
	c, _ := extFixture(t)
	c.SetEnabledFn(func(name string) bool { return name != "demo:hello" })
	if _, _, err := c.LoadSkill("demo:hello"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Errorf("被禁用的外部技能不可加载，err=%v", err)
	}
	if strings.Contains(c.ListXML(), "demo:hello") {
		t.Error("被禁用的外部技能不应出现在 XML 中")
	}
	for _, e := range c.Entries() {
		if e.Name == "demo:hello" && e.Enabled {
			t.Error("被禁用的外部技能 Enabled 应为 false")
		}
	}
}

// IsExternal 区分外部与用户技能；ListXMLFiltered 仅过滤外部技能，
// 用户技能不受 allowExternal 影响（nil 表示全部允许）。
func TestExternalSkillFilteredXMLAndIsExternal(t *testing.T) {
	c, _ := extFixture(t)
	if !c.IsExternal("demo:hello") {
		t.Error("demo:hello 应为外部技能")
	}
	if c.IsExternal("mine") {
		t.Error("用户技能不应标记为外部")
	}
	if c.IsExternal("missing") {
		t.Error("不存在的技能不应标记为外部")
	}

	all := c.ListXMLFiltered(nil)
	if !strings.Contains(all, "demo:hello") || !strings.Contains(all, "mine") {
		t.Errorf("nil 过滤器应包含全部技能: %s", all)
	}
	filtered := c.ListXMLFiltered(func(name string) bool { return false })
	if strings.Contains(filtered, "demo:hello") {
		t.Errorf("不允许的外部技能不应出现: %s", filtered)
	}
	if !strings.Contains(filtered, "<name>\nmine\n</name>") {
		t.Errorf("用户技能不应被过滤: %s", filtered)
	}
	onlyDemo := c.ListXMLFiltered(func(name string) bool { return name == "demo:hello" })
	if !strings.Contains(onlyDemo, "demo:hello") || !strings.Contains(onlyDemo, "mine") {
		t.Errorf("允许 demo:hello 时应包含外部与用户技能: %s", onlyDemo)
	}

	// 过滤与禁用叠加：被禁用的外部技能即使允许也不出现。
	c.SetEnabledFn(func(name string) bool { return name != "demo:hello" })
	if got := c.ListXMLFiltered(func(string) bool { return true }); strings.Contains(got, "demo:hello") {
		t.Errorf("禁用技能不应出现（即使过滤允许）: %s", got)
	}
}
