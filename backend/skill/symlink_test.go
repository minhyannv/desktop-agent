package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const symlinkTestSkill = "---\nname: %s\ndescription: test\n---\n\nbody\n"

func TestSkillSymlinkRejected(t *testing.T) {
	root := t.TempDir()
	skillsDir := filepath.Join(root, "skills")
	if err := os.MkdirAll(filepath.Join(skillsDir, "evil"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.md")
	content := strings.Replace(symlinkTestSkill, "%s", "evil", 1)
	if err := os.WriteFile(outside, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(skillsDir, "evil", "SKILL.md")); err != nil {
		t.Skipf("无法创建符号链接: %v", err)
	}
	c := NewSkillCatalog(skillsDir)
	if _, ok := c.Get("evil"); ok {
		t.Error("SKILL.md 为符号链接的技能不应被加载")
	}

	// 写入目标目录为符号链接：必须拒绝，不能把 SKILL.md 写到链接指向的外部目录。
	outsideDir := filepath.Join(root, "outside-dir")
	if err := os.MkdirAll(outsideDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(skillsDir, "linked")); err != nil {
		t.Skipf("无法创建目录符号链接: %v", err)
	}
	writeBody := strings.Replace(symlinkTestSkill, "%s", "linked", 1)
	if err := c.WriteSkill("", writeBody); err == nil {
		t.Error("写入经过符号链接的技能目录应被拒绝")
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "SKILL.md")); !os.IsNotExist(err) {
		t.Errorf("不应向链接目录外写入 SKILL.md: %v", err)
	}
}
