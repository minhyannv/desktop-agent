// Package changes 实现工作区文件变更的审阅记录与回滚。
// 所有可变状态都封装在 Tracker 内，通过互斥锁串行化，
// 元数据与备份文件均经 fileutil 原子写入（目录 0700 / 文件 0600）。
package changes

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
)

const (
	// maxRecords 是保留的变更记录上限，超出后淘汰最旧的记录及其备份。
	maxRecords = 200
	// maxDiffComputeLines 是计算行级 diff 时单侧最多处理的行数，避免大文件超长耗时。
	maxDiffComputeLines = 400
	// maxDiffPreviewLines 是 Diff 预览的最大行数。
	maxDiffPreviewLines = 200
	// maxDiffPreviewBytes 是 Diff 预览的最大字节数。
	maxDiffPreviewBytes = 16 * 1024
	// contextLines 是统一 diff 中变更片段两侧保留的上下文行数。
	contextLines = 3
)

// Change 描述一次工作区文件变更。
type Change struct {
	ID           string `json:"id"`
	Path         string `json:"path"`     // 工作区相对路径（统一使用 / 分隔）
	AbsPath      string `json:"abs_path"` // 变更文件的绝对路径
	Op           string `json:"op"`       // "write" 或 "edit"
	Time         int64  `json:"time"`     // 记录时间（Unix 毫秒）
	BeforeExists bool   `json:"before_exists"`
	BeforeSize   int    `json:"before_size"`
	AfterSize    int    `json:"after_size"`
	AfterHash    string `json:"after_hash,omitempty"` // 变更后内容 SHA-256，回滚前校验文件未被再次修改
	Diff         string `json:"diff"`                 // 统一 diff 文本预览（约 200 行 / 16KB 截断）
}

// metadata 是 .changes.json 的持久化结构。
type metadata struct {
	Version int      `json:"version"`
	Changes []Change `json:"changes"`
}

// Tracker 管理工作区变更记录及其回滚备份。
// 并发安全：所有导出方法都在 mu 保护下读写状态与文件。
type Tracker struct {
	log        *slog.Logger
	dataDir    string
	metaPath   string
	backupsDir string

	mu            sync.Mutex
	records       []Change        // 最新在前
	diffPersisted map[string]bool // id → diff 已落盘为独立文件（旧记录内联 diff 迁移前为 false）
	seq           uint64          // 进程内递增序列，保证 ID 唯一
}

// NewTracker 创建变更追踪器。dataDir 下维护 .changes.json 与 .change-backups/<id>。
// 元数据损坏时将其重命名为 .corrupt 并记录 warn，随后以空记录继续。
func NewTracker(dataDir string, loggers ...*slog.Logger) *Tracker {
	t := &Tracker{
		log:           logkit.Or(loggers...),
		dataDir:       dataDir,
		metaPath:      filepath.Join(dataDir, ".changes.json"),
		backupsDir:    filepath.Join(dataDir, ".change-backups"),
		diffPersisted: make(map[string]bool),
	}
	if err := fileutil.MkdirAll(dataDir); err != nil {
		t.warn("changes: 创建数据目录失败", "err", err)
	}
	if err := fileutil.MkdirAll(t.backupsDir); err != nil {
		t.warn("changes: 创建备份目录失败", "err", err)
	}
	t.load()
	return t
}

func (t *Tracker) warn(msg string, args ...any) {
	t.log.Warn(msg, args...)
}

// load 读取元数据；损坏时保留原文件（重命名为 .corrupt）并降级为空记录。
func (t *Tracker) load() {
	data, err := os.ReadFile(t.metaPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			t.warn("changes: 读取元数据失败，降级为空记录", "err", err)
		}
		return
	}
	var meta metadata
	if err := json.Unmarshal(data, &meta); err != nil {
		t.warn("changes: 元数据损坏，重命名为 .corrupt 并降级为空记录", "err", err)
		corrupt := t.metaPath + ".corrupt"
		if _, statErr := os.Stat(corrupt); statErr == nil {
			corrupt = fmt.Sprintf("%s.corrupt.%d", t.metaPath, time.Now().UnixNano())
		}
		if renameErr := os.Rename(t.metaPath, corrupt); renameErr != nil {
			t.warn("changes: 重命名损坏元数据失败", "err", renameErr)
		}
		return
	}
	valid := make([]Change, 0, len(meta.Changes))
	for i := range meta.Changes {
		rec := meta.Changes[i]
		if !validChangeID(rec.ID) {
			t.warn("changes: 跳过 ID 非法的变更记录", "id", rec.ID)
			continue
		}
		if data, err := os.ReadFile(t.diffPath(rec.ID)); err == nil {
			rec.Diff = string(data)
			t.diffPersisted[rec.ID] = true
		} else if !errors.Is(err, os.ErrNotExist) {
			t.warn("changes: 读取 diff 文件失败", "id", rec.ID, "err", err)
		} else if rec.Diff == "" {
			t.diffPersisted[rec.ID] = true
		} else {
			// 旧版本记录内联了 Diff：迁移到独立文件，避免下次保存元数据时丢失。
			if werr := fileutil.WriteFile(t.diffPath(rec.ID), []byte(rec.Diff)); werr == nil {
				t.diffPersisted[rec.ID] = true
			} else {
				t.warn("changes: 迁移旧 diff 失败", "id", rec.ID, "err", werr)
			}
		}
		valid = append(valid, rec)
	}
	t.mu.Lock()
	t.records = valid
	t.mu.Unlock()
}

// saveLocked 将当前记录原子写入元数据文件。调用方须持有 t.mu。
// diff 预览较大，单独存于 .change-backups/<id>.diff，元数据只保留轻量字段，
// 避免每次文件变更都重写全部 diff 造成大量 IO。
func (t *Tracker) saveLocked() error {
	light := make([]Change, len(t.records))
	copy(light, t.records)
	for i := range light {
		if light[i].Diff == "" {
			continue
		}
		if !t.diffPersisted[light[i].ID] {
			if werr := fileutil.WriteFile(t.diffPath(light[i].ID), []byte(light[i].Diff)); werr != nil {
				t.warn("changes: 保存 diff 失败，保留元数据内联 diff", "id", light[i].ID, "err", werr)
				continue
			}
			t.diffPersisted[light[i].ID] = true
		}
		light[i].Diff = ""
	}
	meta := metadata{Version: 1, Changes: light}
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return fileutil.WriteFile(t.metaPath, data)
}

// validChangeID 限制记录 ID 是安全单一路径段，防止损坏/篡改的元数据
// 经 diffPath/backupPath 读写或删除数据目录之外的文件。
func validChangeID(id string) bool {
	if id == "" || id == "." || id == ".." || len(id) > 128 {
		return false
	}
	if filepath.IsAbs(id) || filepath.VolumeName(id) != "" || strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, 0) {
		return false
	}
	return filepath.Base(id) == id
}

func (t *Tracker) backupPath(id string) string {
	return filepath.Join(t.backupsDir, id)
}

func (t *Tracker) diffPath(id string) string {
	return filepath.Join(t.backupsDir, id+".diff")
}

// contentHash 返回内容的 SHA-256 十六进制摘要，用于回滚前检测文件是否被再次修改。
func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// matchesAfter 判断当前文件内容是否仍等于记录中的变更后内容。
// 旧版本记录缺少 AfterHash 时退化为大小比对。
func matchesAfter(rec Change, data []byte) bool {
	if rec.AfterHash != "" {
		return contentHash(data) == rec.AfterHash
	}
	return len(data) == rec.AfterSize
}

// Record 记录一次文件变更。beforeExists=false 表示新建文件（无需备份）。
// 失败只记录 warn，不 panic。
func (t *Tracker) Record(absPath, relPath, op string, before []byte, beforeExists bool, after []byte) {
	if op != "edit" {
		op = "write"
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	now := time.Now()
	t.seq++
	id := fmt.Sprintf("%d-%d", now.UnixNano(), t.seq)

	change := Change{
		ID:           id,
		Path:         filepath.ToSlash(relPath),
		AbsPath:      absPath,
		Op:           op,
		Time:         now.UnixMilli(),
		BeforeExists: beforeExists,
		BeforeSize:   len(before),
		AfterSize:    len(after),
		AfterHash:    contentHash(after),
		Diff:         buildDiff(filepath.ToSlash(relPath), before, after, beforeExists),
	}

	if beforeExists {
		if err := fileutil.WriteFile(t.backupPath(id), before); err != nil {
			t.warn("changes: 保存备份失败", "id", id, "err", err)
			return
		}
	}
	if change.Diff != "" {
		if err := fileutil.WriteFile(t.diffPath(id), []byte(change.Diff)); err != nil {
			t.warn("changes: 保存 diff 失败", "id", id, "err", err)
		} else {
			t.diffPersisted[id] = true
		}
	} else {
		t.diffPersisted[id] = true
	}

	// 最新在前。
	t.records = append([]Change{change}, t.records...)
	for len(t.records) > maxRecords {
		oldest := t.records[len(t.records)-1]
		t.records = t.records[:len(t.records)-1]
		if err := os.Remove(t.backupPath(oldest.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.warn("changes: 删除淘汰备份失败", "id", oldest.ID, "err", err)
		}
		if err := os.Remove(t.diffPath(oldest.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.warn("changes: 删除淘汰 diff 失败", "id", oldest.ID, "err", err)
		}
		delete(t.diffPersisted, oldest.ID)
	}

	if err := t.saveLocked(); err != nil {
		t.warn("changes: 写入元数据失败", "err", err)
	}
}

// List 返回最新在前的变更记录副本。
func (t *Tracker) List() []Change {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Change, len(t.records))
	copy(out, t.records)
	return out
}

// Get 按 ID 查询变更记录。
func (t *Tracker) Get(id string) (Change, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, rec := range t.records {
		if rec.ID == id {
			return rec, true
		}
	}
	return Change{}, false
}

// Rollback 将指定记录的文件恢复到变更前状态。
// 只允许回滚记录中的路径，不接受外部传入的路径。
func (t *Tracker) Rollback(id string) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	idx := -1
	var rec Change
	for i, r := range t.records {
		if r.ID == id {
			idx, rec = i, r
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("变更记录不存在: %s", id)
	}
	if rec.AbsPath == "" || !filepath.IsAbs(rec.AbsPath) {
		return fmt.Errorf("变更记录的路径无效: %q", rec.AbsPath)
	}

	current, err := os.ReadFile(rec.AbsPath)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("读取目标文件失败: %w", err)
	}
	if exists && !matchesAfter(rec, current) {
		return fmt.Errorf("文件在变更后已被修改，无法回滚: %s", rec.Path)
	}

	if rec.BeforeExists {
		before, err := os.ReadFile(t.backupPath(id))
		if err != nil {
			return fmt.Errorf("读取回滚备份失败: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(rec.AbsPath), 0o755); err != nil {
			return fmt.Errorf("创建目标目录失败: %w", err)
		}
		if err := fileutil.AtomicWrite(rec.AbsPath, before, 0o644); err != nil {
			return fmt.Errorf("恢复文件失败: %w", err)
		}
	} else if exists {
		if err := os.Remove(rec.AbsPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("删除新建文件失败: %w", err)
		}
	}

	// 移除记录与备份，并落盘。
	t.records = append(t.records[:idx], t.records[idx+1:]...)
	saveErr := t.saveLocked()
	if err := os.Remove(t.backupPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.warn("changes: 删除回滚备份失败", "id", id, "err", err)
	}
	if err := os.Remove(t.diffPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.warn("changes: 删除回滚 diff 失败", "id", id, "err", err)
	}
	delete(t.diffPersisted, id)
	if saveErr != nil {
		t.warn("changes: 回滚后写入元数据失败", "err", saveErr)
		return fmt.Errorf("保存变更记录失败: %w", saveErr)
	}
	return nil
}

// Clear 清空所有变更记录与备份。
func (t *Tracker) Clear() {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.records = []Change{}
	t.diffPersisted = make(map[string]bool)
	if err := os.RemoveAll(t.backupsDir); err != nil {
		t.warn("changes: 清理备份目录失败", "err", err)
	}
	if err := fileutil.MkdirAll(t.backupsDir); err != nil {
		t.warn("changes: 重建备份目录失败", "err", err)
	}
	if err := t.saveLocked(); err != nil {
		t.warn("changes: 清空后写入元数据失败", "err", err)
	}
}

// buildDiff 生成统一 diff 文本预览，限制计算规模并截断输出。
func buildDiff(relPath string, before, after []byte, beforeExists bool) string {
	if string(before) == string(after) {
		return ""
	}
	a := splitLines(before)
	b := splitLines(after)

	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix &&
		a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	oldCore := a[prefix : len(a)-suffix]
	newCore := b[prefix : len(b)-suffix]

	truncated := false
	if len(oldCore) > maxDiffComputeLines {
		oldCore = oldCore[:maxDiffComputeLines]
		truncated = true
	}
	if len(newCore) > maxDiffComputeLines {
		newCore = newCore[:maxDiffComputeLines]
		truncated = true
	}

	ops := diffOps(oldCore, newCore)

	ctxBefore := contextLines
	if prefix < ctxBefore {
		ctxBefore = prefix
	}
	ctxAfter := contextLines
	if suffix < ctxAfter {
		ctxAfter = suffix
	}
	oldStart := prefix - ctxBefore + 1
	if oldStart < 1 {
		oldStart = 1
	}
	newStart := oldStart
	oldCount := ctxBefore + len(oldCore) + ctxAfter
	newCount := ctxBefore + len(newCore) + ctxAfter

	var sb strings.Builder
	if beforeExists {
		sb.WriteString("--- a/")
		sb.WriteString(relPath)
		sb.WriteString("\n")
	} else {
		sb.WriteString("--- /dev/null\n")
	}
	sb.WriteString("+++ b/")
	sb.WriteString(relPath)
	sb.WriteString("\n")
	fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)

	for i := prefix - ctxBefore; i < prefix; i++ {
		sb.WriteString(" ")
		sb.WriteString(a[i])
		sb.WriteString("\n")
	}
	for _, op := range ops {
		sb.WriteByte(op.kind)
		sb.WriteString(op.line)
		sb.WriteString("\n")
	}
	for i := len(a) - suffix; i < len(a)-suffix+ctxAfter; i++ {
		sb.WriteString(" ")
		sb.WriteString(a[i])
		sb.WriteString("\n")
	}
	if truncated {
		sb.WriteString("... (差异过大，已截断)\n")
	}
	return truncateDiff(sb.String())
}

type diffOp struct {
	kind byte
	line string
}

// diffOps 使用简单行级 LCS 生成编辑脚本。输入规模已由 maxDiffComputeLines 限制。
func diffOps(oldLines, newLines []string) []diffOp {
	m, n := len(oldLines), len(newLines)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	ops := make([]diffOp, 0, m+n)
	i, j := 0, 0
	for i < m && j < n {
		if oldLines[i] == newLines[j] {
			ops = append(ops, diffOp{' ', oldLines[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			ops = append(ops, diffOp{'-', oldLines[i]})
			i++
		} else {
			ops = append(ops, diffOp{'+', newLines[j]})
			j++
		}
	}
	for ; i < m; i++ {
		ops = append(ops, diffOp{'-', oldLines[i]})
	}
	for ; j < n; j++ {
		ops = append(ops, diffOp{'+', newLines[j]})
	}
	return ops
}

func splitLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if strings.HasSuffix(text, "\n") {
		text = text[:len(text)-1]
	}
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// truncateDiff 将 diff 预览限制到约 maxDiffPreviewLines 行 / maxDiffPreviewBytes 字节。
func truncateDiff(s string) string {
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	var sb strings.Builder
	count := 0
	cut := false
	for _, line := range lines {
		if count >= maxDiffPreviewLines || sb.Len()+len(line)+1 > maxDiffPreviewBytes {
			cut = true
			break
		}
		if count > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(line)
		count++
	}
	out := sb.String()
	if !cut {
		return out
	}
	const note = "\n... (diff 已截断)"
	if len(out)+len(note) > maxDiffPreviewBytes {
		limit := maxDiffPreviewBytes - len(note)
		if limit < 0 {
			limit = 0
		}
		if limit > len(out) {
			limit = len(out)
		}
		out = out[:limit]
		// 去掉被截断的半个 UTF-8 字符。
		for len(out) > 0 && !utf8.ValidString(out) {
			out = out[:len(out)-1]
		}
	}
	return out + note
}
