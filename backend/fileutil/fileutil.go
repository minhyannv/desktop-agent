// Package fileutil 是 ~/.desktop-agent/ 下应用数据文件的统一写入约定。
//
// 这些数据包含 API Key、完整对话、工具输出、记忆与定时任务结果，属于敏感内容：
//   - 目录一律 0700，文件一律 0600（旧版本用 0755/0644，同机其他用户可读）；
//   - 一律「同目录临时文件 → fsync → rename」原子替换，进程中途崩溃不会
//     留下截断的半份数据，也不会出现读到写一半的窗口（崩溃残留的临时文件
//     由启动时的 CleanTempFiles 清扫）；
//   - 用户工作区里的源码文件不属于应用数据，仍由文件工具按原权限写，
//     不要走这里（否则会把项目文件改成 0600 或用 tmp 名干扰构建）。
package fileutil

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	// DirPerm 是应用数据目录权限。
	DirPerm os.FileMode = 0o700
	// FilePerm 是应用数据文件权限（含 API Key 的 config.json 也用它）。
	FilePerm os.FileMode = 0o600
)

// MkdirAll 创建应用数据目录。os.MkdirAll 对已存在目录不修改权限，
// 所以额外 Chmod 一次，把旧版本遗留的 0755 目录收紧到 0700。
// 已存在的中间目录由启动时的 TightenTree 统一收紧（MkdirAll 不知
// 数据根在哪，无法逐级上溯）。
// Windows 不支持 POSIX 权限位，Chmod 失败可忽略。
func MkdirAll(dir string) error {
	if err := os.MkdirAll(dir, DirPerm); err != nil {
		return err
	}
	_ = os.Chmod(dir, DirPerm)
	return nil
}

// TightenTree 递归收紧数据根目录：目录 → 0700、普通文件 → 0600。
// 旧版本用 0755/0644 落盘：MkdirAll 只收紧最终目录，已存在的中间
// 目录保持旧权限，同机其他用户仍可列目录、读文件；启动时对数据根
// 一次递归收紧补齐全部层级。Windows 不支持 POSIX 权限位，失败静默忽略。
func TightenTree(root string) {
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // 单个条目失败（权限/占用）不中断整体收紧
		}
		switch {
		case d.IsDir():
			_ = os.Chmod(p, DirPerm)
		case d.Type().IsRegular():
			_ = os.Chmod(p, FilePerm)
		}
		return nil
	})
	_ = os.Chmod(root, DirPerm)
}

// WriteFile 原子写入应用数据文件，权限固定 0600。
// 临时文件与目标文件同目录，保证 rename 落在同一文件系统上。
func WriteFile(path string, data []byte) error {
	if err := MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	return AtomicWrite(path, data, FilePerm)
}

// AtomicWrite 原子写入：同目录临时文件（保证 rename 不跨文件系统）→
// 按 perm 设权限 → 写入 → fsync → close → 原子替换目标。
// 父目录须已存在（MkdirAll 由调用方按需处理）。
// 是 WriteFile 与工作区文件工具原子写入的共享核心，权限策略由调用方传入。
// 注意：defer 清理只覆盖函数正常返回；os.Exit / 崩溃 / 断电跳过 defer，
// 残留的临时文件由启动时的 CleanTempFiles 统一清扫（目标文件本身因 rename
// 语义总是完整的旧值或新值，残留只是垃圾不损数据）。
func AtomicWrite(path string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }() // rename 成功后已不存在

	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// CleanTempFiles 递归删除数据根下的残留临时文件：AtomicWrite 在 os.Exit /
// 崩溃时跳过 defer 清理留下的 ".<name>.tmp-*"。
// 按命名约定识别（前导 "." 且含 ".tmp-"，与 CreateTemp 的 pattern 对应），
// 只删普通文件；调用时机为启动早期（写入者尚未创建），清扫与进行中的写入无竞态。
// 工作区里的源码文件不走 AtomicWrite（见包注释），不在清扫范围。
func CleanTempFiles(root string) {
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") && strings.Contains(name, ".tmp-") {
			_ = os.Remove(p)
		}
		return nil
	})
}

// WriteString 是 WriteFile 的字符串便捷入口。
func WriteString(path, content string) error {
	return WriteFile(path, []byte(content))
}
