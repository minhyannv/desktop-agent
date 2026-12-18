// Package instructions 管理两级自定义指令：全局用户指令（数据目录下的
// instructions.md）与项目指令（当前工作区根目录的 AGENTS.md）。
// 两级指令都限定大小上限，超限明确报错而不静默截断；项目指令按工作区
// 安全路径解析并拒绝符号链接逃逸，外部修改按 mtime + size 检查刷新。
package instructions

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"

	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/workspace"
)

const (
	// GlobalFilename 是全局用户指令文件名（位于数据根目录）。
	GlobalFilename = "instructions.md"
	// ProjectFilename 是项目指令文件名（位于当前工作区根目录）。
	ProjectFilename = "AGENTS.md"
	// MaxBytes 是单个指令文件的大小上限（8KB）。
	MaxBytes = 8 * 1024
	// maxReadBytes 是读取上限：超过上限的文件返回明确错误，避免把超大文件读进内存。
	maxReadBytes = 1 << 20
)

// Info 描述当前工作区项目指令（AGENTS.md）的读取状态，供设置页展示。
type Info struct {
	Path      string // 预期路径（工作区根目录/AGENTS.md；未选择工作区时为空）
	Exists    bool   // 文件是否存在
	Chars     int    // 字符数（rune 计数）
	SizeBytes int    // 字节数
	Error     string // 读取/校验错误（超限、链接逃逸等），空表示正常
}

// GlobalPath 返回全局用户指令文件路径。
func GlobalPath(dataDir string) string {
	return filepath.Join(dataDir, GlobalFilename)
}

// ProjectPath 返回工作区根目录下的项目指令预期路径（展示用，不解析符号链接）。
func ProjectPath(workDir string) string {
	if workDir == "" {
		return ""
	}
	return filepath.Join(workDir, ProjectFilename)
}

// ReadGlobal 读取全局用户指令：文件不存在返回空与 nil；超过 8KB 上限时
// 仍返回完整内容供设置页编辑，同时返回明确错误（调用方不应注入系统提示）。
func ReadGlobal(dataDir string) (string, error) {
	path := GlobalPath(dataDir)
	data, _, exists, err := loadFile(path)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", nil
	}
	content := string(data)
	if len(data) > MaxBytes {
		return content, fmt.Errorf("全局指令 %s 超过 %d 字节上限（当前 %d 字节），未注入系统提示", path, MaxBytes, len(data))
	}
	return content, nil
}

// WriteGlobal 原子写入全局用户指令（fileutil：目录 0700 / 文件 0600）。
// 超过 8KB 上限返回错误且不落盘，避免静默截断用户内容。
func WriteGlobal(dataDir, content string) error {
	if len(content) > MaxBytes {
		return fmt.Errorf("全局指令超过 %d 字节上限（当前 %d 字节）", MaxBytes, len(content))
	}
	return fileutil.WriteFile(GlobalPath(dataDir), []byte(content))
}

// ReadProject 读取当前工作区根目录的项目指令（只读）。
// 经 workspace.SafePath 解析并拒绝符号链接逃逸；超过上限时保留内容与状态，
// 但 Info.Error 非空，调用方不得把内容注入系统提示。
func ReadProject(workDir string) (string, Info) {
	info := Info{Path: ProjectPath(workDir)}
	if workDir == "" {
		return "", info
	}
	safe, err := workspace.SafePath(workDir, ProjectFilename)
	if err != nil {
		info.Error = fmt.Sprintf("拒绝读取项目指令：%v", err)
		return "", info
	}
	return readProjectAt(safe, info)
}

// readProjectAt 从已通过工作区安全校验的真实路径读取项目指令。
func readProjectAt(safe string, info Info) (string, Info) {
	data, _, exists, err := loadFile(safe)
	if err != nil {
		info.Error = err.Error()
		return "", info
	}
	if !exists {
		return "", info
	}
	info.Exists = true
	info.SizeBytes = len(data)
	info.Chars = utf8.RuneCount(data)
	content := string(data)
	if len(data) > MaxBytes {
		info.Error = fmt.Sprintf("项目指令 %s 超过 %d 字节上限（当前 %d 字节），未注入系统提示",
			info.Path, MaxBytes, len(data))
	}
	return content, info
}

// loadFile 从同一文件句柄读取并校验上限，避免 Stat 与读取之间的路径替换。
// 文件不存在返回 exists=false、nil 错误。
func loadFile(path string) (data []byte, size int64, exists bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, false, nil
		}
		return nil, 0, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, true, err
	}
	if st.IsDir() {
		return nil, st.Size(), true, fmt.Errorf("%s 是目录，不是指令文件", path)
	}
	data, err = io.ReadAll(io.LimitReader(f, maxReadBytes+1))
	if err != nil {
		return nil, st.Size(), true, err
	}
	if len(data) > maxReadBytes {
		return nil, st.Size(), true, fmt.Errorf("%s 超过 %d 字节读取上限", path, maxReadBytes)
	}
	return data, st.Size(), true, nil
}

// ProjectCache 缓存当前工作区项目指令的读取结果：
// 每次调用先经安全路径解析并 Stat，仅当工作区/路径/mtime/size 变化时才重新读取。
type ProjectCache struct {
	mu      sync.Mutex
	workDir string
	path    string
	modTime time.Time
	size    int64
	content string
	info    Info
	cached  bool
}

// Load 返回 workDir 下项目指令的内容与状态；缓存命中时避免重复读取文件内容。
// 返回的 Info.Error 非空时，调用方不得注入 content。
func (c *ProjectCache) Load(workDir string) (string, Info) {
	c.mu.Lock()
	defer c.mu.Unlock()

	info := Info{Path: ProjectPath(workDir)}
	if workDir == "" {
		c.store("", time.Time{}, 0, "", info)
		return "", info
	}
	safe, err := workspace.SafePath(workDir, ProjectFilename)
	if err != nil {
		info.Error = fmt.Sprintf("拒绝读取项目指令：%v", err)
		c.store(workDir, time.Time{}, 0, "", info)
		return "", info
	}
	st, err := os.Stat(safe)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			info.Error = err.Error()
		}
		c.store(workDir, time.Time{}, 0, "", info)
		return "", info
	}
	if c.cached && c.workDir == workDir && c.path == info.Path &&
		c.size == st.Size() && c.modTime.Equal(st.ModTime()) {
		return c.content, c.info
	}
	content, readInfo := readProjectAt(safe, info)
	c.store(workDir, st.ModTime(), st.Size(), content, readInfo)
	return content, readInfo
}

// store 写入缓存（调用方已持有 c.mu）。
func (c *ProjectCache) store(workDir string, modTime time.Time, size int64, content string, info Info) {
	c.workDir = workDir
	c.path = info.Path
	c.modTime = modTime
	c.size = size
	c.content = content
	c.info = info
	c.cached = true
}
