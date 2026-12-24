package fileutil

import (
	"errors"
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

// MkdirAll 创建应用数据目录，权限固定 0700。
// Windows 不支持 POSIX 权限位。
func MkdirAll(dir string) error {
	return os.MkdirAll(dir, DirPerm)
}

// WriteFile 原子写入应用数据文件，权限固定 0600。
// 临时文件与目标文件同目录，保证 rename 落在同一文件系统上。
func WriteFile(path string, data []byte) error {
	if err := MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	return AtomicWrite(path, data, FilePerm)
}

// AppendFile 在应用数据文件末尾追加内容（不存在时创建，权限 0600，写完 fsync）。
// 用于会话事件日志的逐条追加：写入或同步失败时回滚到追加前长度，避免留下半条记录。
func AppendFile(path string, data []byte) error {
	if err := MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	_, statErr := os.Stat(path)
	existed := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, FilePerm)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	oldSize := info.Size()
	rollback := func() {
		_ = f.Truncate(oldSize)
		_ = f.Sync()
	}
	fail := func(werr error) error {
		rollback()
		_ = f.Close()
		if !existed {
			_ = os.Remove(path)
		}
		return werr
	}
	if err := f.Chmod(FilePerm); err != nil {
		return fail(err)
	}
	for len(data) > 0 {
		n, werr := f.Write(data)
		if werr != nil {
			return fail(werr)
		}
		data = data[n:]
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	if !existed {
		syncDir(filepath.Dir(path))
	}
	return nil
}

// AtomicWrite 原子写入：同目录临时文件（初始 0600）→ 写入 → fsync → 按 perm 设权 → close → rename 替换目标 → 同步父目录。
// 临时文件与目标是同目录，rename 不跨文件系统；父目录须已存在，权限策略由调用方传入。
// 设权放在内容写完并 fsync 之后：调用方传 0644 时，写半成品期间其他用户也读不到内容。
// 注意：defer 清理只覆盖正常返回，os.Exit、崩溃、断电会跳过 defer，
// 残留临时文件由启动时的 CleanTempFiles 统一清扫，目标文件因 rename 始终是完整的旧值或新值。
func AtomicWrite(path string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }() // rename 成功后已不存在。

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

// syncDir 尽力同步父目录元数据，保证 rename 结果在断电后仍可见。
// Windows 不支持对目录 fsync，忽略错误。
func syncDir(dir string) {
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	defer f.Close()
	_ = f.Sync()
}

// CleanTempFiles 递归删除数据根下 AtomicWrite 在 os.Exit、崩溃时跳过 defer 清理残留的 ".<name>.tmp-*" 文件。
// 按命名约定识别（前导 "." 且含 ".tmp-"），只删普通文件。
// 调用时机为启动早期（写入者尚未创建），清扫与进行中的写入无竞态。
// 工作区里的源码文件不走 AtomicWrite，不在清扫范围。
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
