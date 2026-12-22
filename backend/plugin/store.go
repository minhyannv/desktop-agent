package plugin

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"desktop-agent/backend/fileutil"
)

// 安装限制：防 zip 炸弹与异常大目录；插件以本地缓存副本落盘后再加载。
const (
	maxPluginFiles     = 2000
	maxPluginFileSize  = 10 << 20 // 单文件 10MB
	maxPluginTotalSize = 50 << 20 // 总量 50MB
)

// copyDirTree 把 src 目录复制到 dst（跳过不存在的目标由调用方先创建临时目录）。
// 只接受普通文件与目录：符号链接、junction、设备文件一律拒绝，避免把插件目录外内容带入缓存。
// 文件落盘走 fileutil.AtomicWrite：普通文件 0600，保留可执行位（0700），目录 0700。
func copyDirTree(src, dst string) error {
	files := 0
	var total int64
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dst, rel)
		// Lstat 语义：拒绝一切链接（WalkDir 的 Type 对符号链接给出 ModeSymlink，但 Windows junction 需再看）。
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("插件包含链接 %q，已拒绝", filepath.ToSlash(rel))
		}
		if info.IsDir() {
			return fileutil.MkdirAll(target)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("插件包含非常规文件 %q，已拒绝", filepath.ToSlash(rel))
		}
		files++
		if files > maxPluginFiles {
			return fmt.Errorf("插件文件数超过上限 %d", maxPluginFiles)
		}
		if info.Size() > maxPluginFileSize {
			return fmt.Errorf("文件 %q 超过单文件上限 %dMB", filepath.ToSlash(rel), maxPluginFileSize>>20)
		}
		total += info.Size()
		if total > maxPluginTotalSize {
			return fmt.Errorf("插件体积超过上限 %dMB", maxPluginTotalSize>>20)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("读取 %q 失败: %w", filepath.ToSlash(rel), err)
		}
		perm := fileutil.FilePerm
		if info.Mode()&0o111 != 0 {
			perm = 0o700
		}
		if err := fileutil.AtomicWrite(target, data, perm); err != nil {
			return fmt.Errorf("写入 %q 失败: %w", filepath.ToSlash(rel), err)
		}
		return nil
	})
}

// pathContains 报告 parent 是否等于 child 或为 child 的祖先目录（纯词法、基于绝对路径）。
// 用于拒绝本地安装/市场来源包含应用数据写入目标，避免复制时递归自我复制。
func pathContains(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// zipEntry 是通过路径与体积预检的 zip 条目，name 为清洗后的 slash 路径。
type zipEntry struct {
	name string
	file *zip.File
}

// extractZipTo 把插件 zip 解压到空目录 dst。
// 布局支持包根直接是插件目录，或包内唯一顶层目录包裹插件根；其余一律报错。
func extractZipTo(zipPath, dst string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开压缩包失败: %w", err)
	}
	defer r.Close()

	var entries []zipEntry
	var declaredTotal uint64
	for _, f := range r.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		clean := cleanZipPath(f.Name)
		if clean == "" {
			return fmt.Errorf("压缩包含非法路径: %q", f.Name)
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("压缩包包含链接 %q，已拒绝", f.Name)
		}
		if len(entries) >= maxPluginFiles {
			return fmt.Errorf("压缩包文件数超过上限 %d", maxPluginFiles)
		}
		if f.UncompressedSize64 > maxPluginFileSize {
			return fmt.Errorf("文件 %q 超过单文件上限 %dMB", f.Name, maxPluginFileSize>>20)
		}
		declaredTotal += f.UncompressedSize64
		if declaredTotal > maxPluginTotalSize {
			return fmt.Errorf("解压总量超过上限 %dMB", maxPluginTotalSize>>20)
		}
		entries = append(entries, zipEntry{name: clean, file: f})
	}
	if len(entries) == 0 {
		return fmt.Errorf("压缩包为空")
	}
	base, err := detectPluginBase(entries)
	if err != nil {
		return err
	}
	remaining := int64(maxPluginTotalSize)
	for _, e := range entries {
		rel := strings.TrimPrefix(e.name, base)
		if rel == "" {
			continue
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if err := extractZipFile(e.file, target, &remaining); err != nil {
			return fmt.Errorf("解压 %q 失败: %w", e.name, err)
		}
	}
	return nil
}

// detectPluginBase 找出 zip 内插件根前缀："" 表示包根，或 "<top>/"。
func detectPluginBase(entries []zipEntry) (string, error) {
	hasManifest := func(prefix string) bool {
		for _, rel := range []string{manifestPortable, manifestClaude, manifestCodex} {
			want := prefix + rel
			for _, e := range entries {
				if e.name == want {
					return true
				}
			}
		}
		return false
	}
	if hasManifest("") {
		return "", nil
	}
	top := ""
	for _, e := range entries {
		slash := strings.Index(e.name, "/")
		if slash <= 0 {
			return "", fmt.Errorf("压缩包内没有插件 manifest（plugin.json / .claude-plugin/plugin.json / .codex-plugin/plugin.json）")
		}
		seg := e.name[:slash]
		if top == "" {
			top = seg
		} else if top != seg {
			return "", fmt.Errorf("压缩包含多个顶层目录或散落文件，只支持单个插件")
		}
	}
	if top != "" && hasManifest(top+"/") {
		return top + "/", nil
	}
	return "", fmt.Errorf("压缩包内没有插件 manifest（plugin.json / .claude-plugin/plugin.json / .codex-plugin/plugin.json）")
}

// cleanZipPath 校验并清洗 zip 条目路径：拒绝绝对路径、盘符、反斜杠逃逸与 ".."。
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

// extractZipFile 解压单个条目，按实际写入字节累计总量（不信任 zip 头自报体积）。
// 目标文件 0600，保留可执行位时 0700。
func extractZipFile(f *zip.File, dest string, remaining *int64) error {
	if err := fileutil.MkdirAll(filepath.Dir(dest)); err != nil {
		return err
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()

	allowed := int64(maxPluginFileSize)
	if *remaining < allowed {
		allowed = *remaining
	}
	if allowed < 0 {
		allowed = 0
	}
	data, err := io.ReadAll(io.LimitReader(src, allowed+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > allowed {
		return errors.New("超过单文件或总量上限")
	}
	*remaining -= int64(len(data))

	perm := fileutil.FilePerm
	if f.Mode()&0o111 != 0 {
		perm = 0o700
	}
	return fileutil.AtomicWrite(dest, data, perm)
}
