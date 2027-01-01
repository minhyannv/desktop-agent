package plugin

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/workspace"
)

// SkillRef 是插件 bundle 内一个通过校验的技能。
type SkillRef struct {
	Name  string
	Dir   string
	Skill skill.Skill
}

// Bundle 是加载完成的技能插件包。
type Bundle struct {
	Name        string
	Version     string
	Description string
	Dir         string
	Skills      []SkillRef
	Warnings    []string
}

// LoadBundle 读取插件目录，只识别技能。
// 技能布局支持两种：插件根目录直接放 SKILL.md（单技能），或 skills/<技能名>/SKILL.md。
// 其余 Claude Code 插件能力字段（hooks、MCP、commands、agents、userConfig）一律忽略。
func LoadBundle(dir, fallbackName string) (*Bundle, error) {
	if err := ValidName(fallbackName); err != nil {
		return nil, errcode.Errorf(errcode.ErrInvalidPluginName3, err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, errcode.Errorf(errcode.ErrPluginDirectoryDoesNotExist, err)
	}
	if !info.IsDir() {
		return nil, errcode.Errorf(errcode.ErrPluginPathIsNotADirectory, dir)
	}
	manifest, err := ReadManifest(dir)
	if err != nil {
		return nil, err
	}
	b := &Bundle{
		Name:        fallbackName,
		Version:     strings.TrimSpace(manifest.Version),
		Description: strings.TrimSpace(manifest.Description),
		Dir:         dir,
		Skills:      []SkillRef{},
		Warnings:    []string{},
	}

	rootSkill := filepath.Join(dir, "SKILL.md")
	if st, err := os.Lstat(rootSkill); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return nil, errcode.Errorf(errcode.ErrSkillMdMustNotBeALinkOrNonRegularFile)
		}
		s, err := readPluginSkill(dir, "")
		if err != nil {
			return nil, err
		}
		b.Skills = append(b.Skills, SkillRef{Name: s.Frontmatter.Name, Dir: dir, Skill: s})
		return b, nil
	} else if !os.IsNotExist(err) {
		return nil, errcode.Errorf(errcode.ErrFailedToReadSkillMd, err)
	}

	skillsRoot := filepath.Join(dir, "skills")
	st, err := os.Lstat(skillsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			b.Warnings = append(b.Warnings, "插件未包含技能（需要 skills/<技能名>/SKILL.md）")
			return b, nil
		}
		return nil, errcode.Errorf(errcode.ErrFailedToReadSkillsDirectory, err)
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil, errcode.Errorf(errcode.ErrSkillsDirectoryMustNotBeALinkOrNonDirectory)
	}
	entries, err := os.ReadDir(skillsRoot)
	if err != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToReadSkillsDirectory, err)
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		skillDir := filepath.Join(skillsRoot, e.Name())
		if _, err := os.Stat(filepath.Join(skillDir, "SKILL.md")); err != nil {
			continue
		}
		s, err := readPluginSkill(skillDir, e.Name())
		if err != nil {
			b.Warnings = append(b.Warnings, fmt.Sprintf("技能 %s 已跳过：%v", e.Name(), err))
			continue
		}
		b.Skills = append(b.Skills, SkillRef{Name: s.Frontmatter.Name, Dir: skillDir, Skill: s})
	}
	sort.Slice(b.Skills, func(i, j int) bool { return b.Skills[i].Name < b.Skills[j].Name })
	if len(b.Skills) == 0 && len(b.Warnings) == 0 {
		b.Warnings = append(b.Warnings, "插件未包含有效技能（需要 skills/<技能名>/SKILL.md）")
	}
	return b, nil
}

// readPluginSkill 校验并读取一个技能目录；expectedName 非空时要求 frontmatter.name 与目录名一致。
func readPluginSkill(dir, expectedName string) (skill.Skill, error) {
	if st, err := os.Lstat(dir); err != nil {
		return skill.Skill{}, err
	} else if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return skill.Skill{}, errcode.New(errcode.ErrSkillsDirectoryMustNotBeALinkOrANonDirectory)
	}
	mdPath := filepath.Join(dir, "SKILL.md")
	st, err := os.Lstat(mdPath)
	if err != nil {
		return skill.Skill{}, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return skill.Skill{}, errcode.New(errcode.ErrSkillMdMustNotBeALinkOrNonRegularFile)
	}
	if workspace.HasLinkComponent(dir, mdPath) {
		return skill.Skill{}, errcode.New(errcode.ErrSkillMdMustNotGoThroughALink)
	}
	raw, err := os.ReadFile(mdPath)
	if err != nil {
		return skill.Skill{}, err
	}
	fm, instructions, err := skill.ParseSKILLMD(raw)
	if err != nil {
		return skill.Skill{}, err
	}
	if err := ValidName(fm.Name); err != nil {
		return skill.Skill{}, errcode.Errorf(errcode.ErrInvalidSkillName, err)
	}
	if expectedName != "" && fm.Name != expectedName {
		return skill.Skill{}, errcode.Errorf(errcode.ErrSkillMdNameDoesNotMatchDirectoryName, fm.Name, expectedName)
	}
	return skill.Skill{
		Frontmatter:  *fm,
		Content:      string(raw),
		Instructions: instructions,
	}, nil
}
