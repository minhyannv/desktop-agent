package skill

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// builtinTestFS 构造一份嵌入内置技能文件系统：一个合规技能 alpha，带资源子目录。
func builtinTestFS() fstest.MapFS {
	return fstest.MapFS{
		"alpha/SKILL.md":            {Data: []byte(validSkillMD("alpha", "内置技能", "builtin body"))},
		"alpha/agents/grader.md":    {Data: []byte("grader")},
		"alpha/references/guide.md": {Data: []byte("guide")},
	}
}

// builtinFixture 落盘内置技能并挂载到 catalog，返回 catalog。
func builtinFixture(t *testing.T) *SkillCatalog {
	t.Helper()
	c := NewSkillCatalog(t.TempDir())
	dst := filepath.Join(t.TempDir(), "builtin-skills")
	if err := MaterializeBuiltin(builtinTestFS(), dst); err != nil {
		t.Fatalf("MaterializeBuiltin: %v", err)
	}
	if err := c.SetBuiltinDir(dst); err != nil {
		t.Fatalf("SetBuiltinDir: %v", err)
	}
	return c
}

// MaterializeBuiltin 正确落盘嵌套文件、更新内容并清理已下线的旧技能目录。
func TestMaterializeBuiltinWritesUpdatesAndCleans(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "builtin-skills")
	// 预置一个已下线的旧内置技能目录与一个隐藏目录（隐藏目录不应被清理）。
	if err := os.MkdirAll(filepath.Join(dst, "old"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "old", "SKILL.md"), []byte(validSkillMD("old", "旧", "旧")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dst, ".keep"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := MaterializeBuiltin(builtinTestFS(), dst); err != nil {
		t.Fatalf("MaterializeBuiltin: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "alpha", "agents", "grader.md")); err != nil || string(data) != "grader" {
		t.Fatalf("嵌套资源落盘不符: %v %q", err, data)
	}
	if _, err := os.Stat(filepath.Join(dst, "old")); !os.IsNotExist(err) {
		t.Errorf("旧内置技能目录应被清理: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, ".keep")); err != nil {
		t.Errorf("隐藏目录不应被清理: %v", err)
	}

	// 升级：内容变更后再次落盘，文件内容应更新。
	updated := builtinTestFS()
	updated["alpha/SKILL.md"] = &fstest.MapFile{Data: []byte(validSkillMD("alpha", "内置技能v2", "body v2"))}
	if err := MaterializeBuiltin(updated, dst); err != nil {
		t.Fatalf("再次 MaterializeBuiltin: %v", err)
	}
	fm, body, err := ParseSKILLMD(mustRead(t, filepath.Join(dst, "alpha", "SKILL.md")))
	if err != nil || fm.Description != "内置技能v2" || body != "body v2" {
		t.Errorf("更新后内容不符: %+v body=%q err=%v", fm, body, err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return data
}

// 不合规的内置技能打包错误应直接报错，且不落盘半成品。
func TestMaterializeBuiltinRejectsInvalidSkills(t *testing.T) {
	cases := map[string]fstest.MapFS{
		"缺少 SKILL.md": {
			"alpha/agents/grader.md": {Data: []byte("x")},
		},
		"frontmatter 不合规": {
			"alpha/SKILL.md": {Data: []byte("# 没有 frontmatter")},
		},
		"名字与目录不一致": {
			"alpha/SKILL.md": {Data: []byte(validSkillMD("beta", "d", "b"))},
		},
	}
	for name, fsys := range cases {
		t.Run(name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "builtin-skills")
			if err := MaterializeBuiltin(fsys, dst); err == nil {
				t.Fatal("不合规内置技能应报错")
			}
			if _, err := os.Stat(dst); !os.IsNotExist(err) {
				t.Errorf("校验失败时不应创建目标目录: err=%v", err)
			}
		})
	}
}

// 内置技能只读:读取成功,目录不存在时清空,禁用开关生效。
func TestBuiltinSkillLookupAndList(t *testing.T) {
	c := builtinFixture(t)

	entries := c.Entries()
	if len(entries) != 1 {
		t.Fatalf("Entries = %+v", entries)
	}
	e := entries[0]
	if e.Name != "alpha" || e.Source != "builtin" || !e.ReadOnly || !e.Enabled || e.Description != "内置技能" {
		t.Errorf("内置技能条目不符: %+v", e)
	}
	if c.IsExternal("alpha") {
		t.Error("内置技能不应被当作插件技能")
	}
	if xml := c.ListXML(); !strings.Contains(xml, "<name>\nalpha\n</name>") || !strings.Contains(xml, "内置技能") {
		t.Errorf("XML 应包含内置技能: %s", xml)
	}
	// ListXMLFiltered 只过滤外部（插件）技能，内置技能与用户技能始终可见。
	if xml := c.ListXMLFiltered(func(string) bool { return false }); !strings.Contains(xml, "<name>\nalpha\n</name>") {
		t.Errorf("内置技能不应受外部技能过滤限制: %s", xml)
	}

	fm, body, err := c.LoadSkill("alpha")
	if err != nil || fm.Name != "alpha" || body != "builtin body" {
		t.Fatalf("LoadSkill 内置技能失败: fm=%+v body=%q err=%v", fm, body, err)
	}
	got, err := c.LoadResource("alpha", "agents/grader.md")
	if err != nil || string(got) != "grader" {
		t.Fatalf("LoadResource 内置技能资源失败: %v %q", err, got)
	}
	if _, err := c.LoadResource("alpha", "SKILL.md"); err == nil {
		t.Error("根目录文件不应作为资源读取")
	}

	// 禁用后不出现在 XML，也无法加载。
	c.SetEnabledFn(func(name string) bool { return name != "alpha" })
	if _, _, err := c.LoadSkill("alpha"); err == nil {
		t.Error("禁用内置技能应无法加载")
	}
	if xml := c.ListXML(); strings.Contains(xml, "alpha") {
		t.Errorf("禁用内置技能不应出现在 XML: %s", xml)
	}
	if entries := c.Entries(); len(entries) != 1 || entries[0].Enabled {
		t.Errorf("禁用后条目应标记 Enabled=false: %+v", entries)
	}
}

// 内置技能不可编辑/删除；用户同名技能允许遮蔽内置技能，删掉用户技能后内置技能重新生效。
func TestBuiltinSkillReadOnlyAndUserShadowing(t *testing.T) {
	c := builtinFixture(t)

	if err := c.WriteSkill("alpha", validSkillMD("alpha", "改内置", "modified")); err == nil {
		t.Error("编辑内置技能应被拒绝")
	}
	if err := c.DeleteSkill("alpha"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Errorf("删除内置技能应返回只读错误而非不存在: %v", err)
	}

	if err := c.WriteSkill("", validSkillMD("alpha", "用户同名", "user body")); err != nil {
		t.Fatalf("用户同名技能应允许创建并遮蔽内置技能: %v", err)
	}
	if fm, body, err := c.LoadSkill("alpha"); err != nil || fm.Description != "用户同名" || body != "user body" {
		t.Fatalf("同名时应优先用户技能: fm=%+v body=%q err=%v", fm, body, err)
	}
	entries := c.Entries()
	if len(entries) != 1 || entries[0].Source != "" || entries[0].ReadOnly {
		t.Errorf("同名条目应只列用户技能: %+v", entries)
	}
	// 遮蔽期间编辑用户技能正常生效。
	if err := c.WriteSkill("alpha", validSkillMD("alpha", "用户同名v2", "user body v2")); err != nil {
		t.Fatalf("编辑被遮蔽位置的用户技能失败: %v", err)
	}
	if fm, _, _ := c.LoadSkill("alpha"); fm == nil || fm.Description != "用户同名v2" {
		t.Errorf("用户技能编辑未生效: %+v", fm)
	}
	// 删除用户技能后内置技能重新可见。
	if err := c.DeleteSkill("alpha"); err != nil {
		t.Fatalf("删除用户技能失败: %v", err)
	}
	if fm, body, err := c.LoadSkill("alpha"); err != nil || fm.Description != "内置技能" || body != "builtin body" {
		t.Fatalf("删除用户技能后应恢复内置技能: fm=%+v body=%q err=%v", fm, body, err)
	}
}

// 插件技能与内置技能重名时注册不失败，内置技能保持优先生效。
func TestExternalSkillCollidingWithBuiltinKeepsBuiltin(t *testing.T) {
	c := builtinFixture(t)
	if err := c.SetExternalSkills(map[string][]ExternalSkill{
		"plugin:demo": {{
			Name: "alpha",
			Dir:  t.TempDir(),
			Skill: Skill{
				Frontmatter:  Frontmatter{Name: "alpha", Description: "插件技能"},
				Instructions: "x",
			},
		}},
	}); err != nil {
		t.Fatalf("注册同名插件技能不应失败: %v", err)
	}
	if fm, _, err := c.LoadSkill("alpha"); err != nil || fm.Description != "内置技能" {
		t.Fatalf("内置技能应保持优先: fm=%+v err=%v", fm, err)
	}
	if c.IsExternal("alpha") {
		t.Error("被内置技能遮蔽的 alpha 不应标记为外部")
	}
	if entries := c.Entries(); len(entries) != 1 || entries[0].Source != "builtin" {
		t.Errorf("同名时应只列内置技能: %+v", entries)
	}
}

// 内置技能落盘目录不存在时 SetBuiltinDir 清空内置技能集合。
func TestSetBuiltinDirMissingDirClears(t *testing.T) {
	c := builtinFixture(t)
	if err := c.SetBuiltinDir(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatalf("SetBuiltinDir: %v", err)
	}
	if entries := c.Entries(); len(entries) != 0 {
		t.Errorf("目录不存在时应清空内置技能: %+v", entries)
	}
}
