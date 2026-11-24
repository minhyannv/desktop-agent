package tools

// 工作区文件写入约定：原子替换（同目录临时文件 → fsync → rename），
// 崩溃/强杀时要么旧文件完整、要么新文件完整，无半截中间态。
// 目标已存在时保留原权限，新建用默认权限。

import (
	"os"

	"desktop-agent/backend/fileutil"
)

// writeFileAtomic 原子写入工作区文件：
// 原子写核心（临时文件+rename）复用 fileutil.AtomicWrite，
// 权限策略由本包决定：目标已存在时保留既有 FileMode，否则用 defPerm。
func writeFileAtomic(path string, data []byte, defPerm os.FileMode) error {
	perm := defPerm
	if st, err := os.Stat(path); err == nil {
		perm = st.Mode().Perm() // 覆盖写不改变既有文件的权限
	}
	return fileutil.AtomicWrite(path, data, perm)
}
