package backend

import (
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/skill"
)

// 嵌入的内置技能应能通过严格校验落盘并挂载：skill-creator 已随包提供，资源子目录可读取。
func TestInstallBuiltinSkillsEmbedsSkillCreator(t *testing.T) {
	dataDir := t.TempDir()
	builtinDir := filepath.Join(dataDir, "builtin-skills")
	if err := installBuiltinSkills(builtinDir); err != nil {
		t.Fatalf("installBuiltinSkills: %v", err)
	}
	catalog := skill.NewSkillCatalog(filepath.Join(dataDir, "skills"))
	if err := catalog.SetBuiltinDir(builtinDir); err != nil {
		t.Fatalf("SetBuiltinDir: %v", err)
	}

	fm, instructions, err := catalog.LoadSkill("skill-creator")
	if err != nil {
		t.Fatalf("加载内置 skill-creator 失败: %v", err)
	}
	if fm.Name != "skill-creator" || !strings.Contains(instructions, "# Skill Creator") {
		t.Errorf("skill-creator 内容不符: fm=%+v body=%q", fm, instructions[:min(len(instructions), 80)])
	}
	// 内置技能自带 agents/、eval-viewer/ 等子目录资源，不受旧三白名单限制。
	for _, p := range []string{
		"references/schemas.md",
		"agents/grader.md",
		"scripts/aggregate_benchmark.py",
		"eval-viewer/generate_review.py",
	} {
		if data, err := catalog.LoadResource("skill-creator", p); err != nil || len(data) == 0 {
			t.Errorf("读取内置技能资源 %s 失败: %v", p, err)
		}
	}
	entries := catalog.Entries()
	found := false
	for _, e := range entries {
		if e.Name == "skill-creator" {
			found = true
			if e.Source != "builtin" || !e.ReadOnly {
				t.Errorf("内置技能条目应为只读: %+v", e)
			}
		}
	}
	if !found {
		t.Errorf("技能列表缺少 skill-creator: %+v", entries)
	}
}
