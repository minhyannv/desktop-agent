package skill

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
)

// embeddedFile 是一份待落盘的内置技能文件：path 为技能目录内的斜杠相对路径。
type embeddedFile struct {
	path string
	data []byte
}

// embeddedSkill 是一份通过 go:embed 打包进来的内置技能。
type embeddedSkill struct {
	name  string
	files []embeddedFile
}

// MaterializeBuiltin 把嵌入的内置技能落盘到由应用独占管理的目录 dstDir。
// fsys 的根目录下每个含 SKILL.md 的子目录是一个技能；先整体校验全部技能，
// 再逐个「写临时目录 → 替换目标目录」，最后清理 dstDir 中已下线的旧技能目录。
// 任一内置技能不合规或写入失败即返回错误，由调用方决定降级（不影响用户技能）。
func MaterializeBuiltin(fsys fs.FS, dstDir string) error {
	skills, err := readEmbeddedSkills(fsys)
	if err != nil {
		return err
	}
	if err := fileutil.MkdirAll(dstDir); err != nil {
		return err
	}
	keep := make(map[string]bool, len(skills))
	for _, sk := range skills {
		keep[sk.name] = true
		if err := writeEmbeddedSkill(dstDir, sk); err != nil {
			return err
		}
	}
	// 清理已下线的旧内置技能目录（隐藏目录可能是残留临时目录，不动）。
	entries, err := os.ReadDir(dstDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || keep[name] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dstDir, name)); err != nil {
			return errcode.Errorf(errcode.ErrFailedToCleanOldBuiltInSkill, name, err)
		}
	}
	return nil
}

// readEmbeddedSkills 读取并校验嵌入文件系统里的全部内置技能。
func readEmbeddedSkills(fsys fs.FS) ([]embeddedSkill, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToReadBuiltInSkills, err)
	}
	var skills []embeddedSkill
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		name := e.Name()
		var files []embeddedFile
		err := fs.WalkDir(fsys, name, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			data, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			files = append(files, embeddedFile{path: strings.TrimPrefix(p, name+"/"), data: data})
			return nil
		})
		if err != nil {
			return nil, errcode.Errorf(errcode.ErrFailedToReadBuiltInSkill, name, err)
		}
		var md []byte
		for _, f := range files {
			if f.path == "SKILL.md" {
				md = f.data
				break
			}
		}
		if md == nil {
			return nil, errcode.Errorf(errcode.ErrBuiltInSkillIsMissingSkillMd, name)
		}
		fm, _, err := ParseSKILLMD(md)
		if err != nil {
			return nil, errcode.Errorf(errcode.ErrBuiltInSkillHasAnInvalidSkillMd, name, err)
		}
		if fm.Name != name {
			return nil, errcode.Errorf(errcode.ErrBuiltInSkillDirectoryDoesNotMatchFrontmatterName, name, fm.Name)
		}
		skills = append(skills, embeddedSkill{name: name, files: files})
	}
	return skills, nil
}

// writeEmbeddedSkill 把单个内置技能原子替换到 dstDir/<name>：先写临时目录再重命名，
// 失败时清理临时目录，不留下半写的技能目录。
func writeEmbeddedSkill(dstDir string, sk embeddedSkill) error {
	tmp, err := os.MkdirTemp(dstDir, ".tmp-"+sk.name+"-")
	if err != nil {
		return err
	}
	// 重命名成功后临时路径已不存在，RemoveAll 会返回错误，直接忽略。
	defer func() { _ = os.RemoveAll(tmp) }()
	for _, f := range sk.files {
		target := filepath.Join(tmp, filepath.FromSlash(f.path))
		if err := fileutil.MkdirAll(filepath.Dir(target)); err != nil {
			return err
		}
		if err := fileutil.WriteFile(target, f.data); err != nil {
			return err
		}
	}
	target := filepath.Join(dstDir, sk.name)
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		return errcode.Errorf(errcode.ErrFailedToReplaceBuiltInSkill, sk.name, err)
	}
	return nil
}
