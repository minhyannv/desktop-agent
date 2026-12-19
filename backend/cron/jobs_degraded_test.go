package cron

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 备份失败时降级原因必须点明「原文未备份」，避免用户误以为现场已保住。
func TestCorruptJobsBackupFailureReported(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".scheduled_tasks.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocker := path + ".corrupt"
	if err := os.MkdirAll(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocker, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := NewCronScheduler(dir)
	ok, reason := cs.LoadDegraded()
	if !ok {
		t.Fatal("损坏文件应置降级标志")
	}
	if !strings.Contains(reason, "备份失败") {
		t.Errorf("备份失败应写入降级原因，实际: %q", reason)
	}
	if _, err := cs.Schedule(recurringSpec("0 * * * *", "新任务")); err == nil {
		t.Fatal("降级时新增任务仍应被拒绝")
	}
}

// 任务文件损坏时按「0 个任务」运行，但下一次保存不得覆盖原文件。
func TestCorruptJobsFileRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".scheduled_tasks.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := NewCronScheduler(dir)
	if ok, _ := cs.LoadDegraded(); !ok {
		t.Fatal("损坏文件应置降级标志")
	}
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Errorf("应保留损坏现场备份: %v", err)
	}
	if _, err := cs.Schedule(recurringSpec("0 * * * *", "新任务")); err == nil {
		t.Fatal("降级时新增任务应返回错误，避免 UI 误报「已创建」但重启后丢失")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "{broken" {
		t.Errorf("原文件被默认值覆盖: %q, %v", data, err)
	}
	// 用户修复文件后可显式恢复，之后写盘恢复可用。
	if err := os.WriteFile(path, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cs.RecoverJobs(); err != nil {
		t.Fatalf("修复后应可恢复: %v", err)
	}
	if ok, _ := cs.LoadDegraded(); ok {
		t.Error("恢复后应解除降级")
	}
	if _, err := cs.Schedule(recurringSpec("0 * * * *", "新任务")); err != nil {
		t.Fatalf("恢复后应可新增任务: %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil || string(data) == "{broken" {
		t.Errorf("恢复后新任务应落盘: %q, %v", data, err)
	}
	if ok, _ := cs.LoadDegraded(); ok {
		t.Error("恢复后应解除降级")
	}
}
