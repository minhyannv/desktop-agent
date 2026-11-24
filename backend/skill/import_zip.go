package skill

// import_zip.go：从 zip 压缩包导入技能。
// 支持两种布局：包根含单个技能目录（<name>/SKILL.md），
// 或包根直接是 SKILL.md（目录名取 frontmatter.name）。
// 安全：拦 zip-slip 路径逃逸、限制文件数与解压总量（防 zip 炸弹）。

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// 导入限制：防 zip 炸弹与异常大文件。
const (
	importMaxFileCount = 500      // 单包最多文件数
	importMaxFileSize  = 10 << 20 // 单文件上限 10MB
	importMaxTotalSize = 50 << 20 // 解压总量上限 50MB
)

// ImportSkillZip 从 zip 文件导入一个技能到 skills/ 目录，返回技能名。
// 目标目录已存在时报错（不覆盖）；zip 布局非法或 frontmatter 不合规报错。
// 解包先落临时目录、校验通过后原子挪入技能目录。
func (c *SkillCatalog) ImportSkillZip(zipPath string) (string, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("打开压缩包失败: %w", err)
	}
	defer r.Close()

	// 收集安全校验后的条目（zip 路径统一为 slash 风格）
	type entry struct {
		name string // 清洗后的相对路径
		file *zip.File
	}
	var entries []entry
	var totalSize uint64
	for _, f := range r.File {
		if strings.HasSuffix(f.Name, "/") {
			continue // 目录条目跳过
		}
		clean := cleanZipPath(f.Name)
		if clean == "" {
			return "", fmt.Errorf("压缩包含非法路径: %q", f.Name)
		}
		if len(entries) >= importMaxFileCount {
			return "", fmt.Errorf("压缩包文件数超过上限 %d", importMaxFileCount)
		}
		if uint64(f.UncompressedSize64) > importMaxFileSize {
			return "", fmt.Errorf("文件 %q 超过单文件上限 %dMB", f.Name, importMaxFileSize>>20)
		}
		totalSize += f.UncompressedSize64
		if totalSize > importMaxTotalSize {
			return "", fmt.Errorf("解压总量超过上限 %dMB", importMaxTotalSize>>20)
		}
		entries = append(entries, entry{name: clean, file: f})
	}
	if len(entries) == 0 {
		return "", fmt.Errorf("压缩包为空")
	}

	// 判定布局：包根 SKILL.md，或唯一顶层目录下 SKILL.md
	var base string // zip 内技能根前缀（"" 或 "<dir>/"）
	hasRootSkill := false
	for _, e := range entries {
		if e.name == "SKILL.md" {
			hasRootSkill = true
			break
		}
	}
	if !hasRootSkill {
		first := entries[0].name
		slash := strings.Index(first, "/")
		if slash < 0 {
			return "", fmt.Errorf("压缩包内没有 SKILL.md")
		}
		top := first[:slash]
		for _, e := range entries {
			if e.name != top+"/SKILL.md" && !strings.HasPrefix(e.name, top+"/") {
				return "", fmt.Errorf("压缩包含多个顶层目录或散落文件，只支持导入单个技能")
			}
		}
		base = top + "/"
	}

	// 解到临时目录。totalSize 只是元数据预检，真正限额在解压时按实际写入字节重新统计：
	// zip 头里的 UncompressedSize64 完全由打包方提供，不能作为安全边界。
	remaining := uint64(importMaxTotalSize)
	tmp, err := os.MkdirTemp("", "skill-import-*")
	if err != nil {
		return "", fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmp)

	for _, e := range entries {
		rel := strings.TrimPrefix(e.name, base)
		if rel == "" {
			continue
		}
		dest := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := extractZipFile(e.file, dest, &remaining); err != nil {
			return "", fmt.Errorf("解压 %q 失败: %w", e.name, err)
		}
	}

	// 校验 SKILL.md：严格 frontmatter，name 兼作目录名
	data, err := os.ReadFile(filepath.Join(tmp, "SKILL.md"))
	if err != nil {
		return "", fmt.Errorf("压缩包内没有 SKILL.md")
	}
	fm, _, err := ParseSKILLMD(data)
	if err != nil {
		return "", fmt.Errorf("SKILL.md 校验失败: %w", err)
	}
	skillName := fm.Name
	if base != "" && skillName != strings.TrimSuffix(base, "/") {
		return "", fmt.Errorf("SKILL.md 的 name（%s）与压缩包目录名（%s）不一致",
			skillName, strings.TrimSuffix(base, "/"))
	}

	// 落位：目标已存在报错；rename 原子挪入
	c.mu.Lock()
	defer c.mu.Unlock()
	target := filepath.Join(c.skillsDir, skillName)
	if _, err := os.Stat(target); err == nil {
		return "", fmt.Errorf("已存在同名技能：%s", skillName)
	}
	if err := os.MkdirAll(c.skillsDir, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", fmt.Errorf("移动技能目录失败: %w", err)
	}
	c.scan()
	return skillName, nil
}

// cleanZipPath 校验并清洗 zip 条目路径：拒绝绝对路径、盘符与含 ".."
// 逃逸段的路径（zip-slip）。非法返回空串。
func cleanZipPath(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if path.IsAbs(name) || strings.Contains(name, ":") {
		return ""
	}
	cleaned := path.Clean(name)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}

// extractZipFile 解压单个 zip 条目到目标路径。
// 单文件与整包总量都按实际写入字节计算，remaining 由调用方跨条目累计；
// zip 自报的 UncompressedSize64 只用于提前拒绝，不能作为安全边界。
func extractZipFile(f *zip.File, dest string, remaining *uint64) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()

	// 本次允许写入的上限 = min(单文件上限, 整包剩余额度)。
	allowed := uint64(importMaxFileSize)
	if *remaining < allowed {
		allowed = *remaining
	}
	// 多读 1 字节用于判定「超限」，不会真正落盘（n > allowed 直接报错）。
	n, err := io.Copy(out, io.LimitReader(src, int64(allowed)+1))
	if err != nil {
		return err
	}
	if uint64(n) > allowed {
		return fmt.Errorf("超过单文件或总量上限")
	}
	*remaining -= uint64(n)
	return nil
}
