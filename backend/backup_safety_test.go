package backend

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"desktop-agent/backend/fileutil"
)

func writeTestBackupZip(t *testing.T, files map[string][]byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "b.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	manifest, _ := json.Marshal(map[string]any{"version": 1, "app": "desktop-agent"})
	w, _ := zw.Create("manifest.json")
	_, _ = w.Write(manifest)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

// 损坏的 scheduled_tasks.json 必须在写任何文件前被拒绝：原 cron 文件字节不变、内存不降级、config 不改。
func TestImportBackupRejectsCorruptCronWithoutDamagingExistingJobs(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	jobsPath := filepath.Join(sys.dataDir, ".scheduled_tasks.json")
	orig := []byte(`[{"id":"keep-1","kind":"recurring","cron":"0 * * * *","prompt":"keep","state":"active"}]`)
	if err := fileutil.WriteFile(jobsPath, orig); err != nil {
		t.Fatal(err)
	}
	if err := sys.cron.Reload(); err != nil {
		t.Fatal(err)
	}
	badZip := writeTestBackupZip(t, map[string][]byte{
		"config.json":          []byte(`{"timezone":"Asia/Shanghai"}`),
		"scheduled_tasks.json": []byte(`{not-valid-json`),
	})

	_, err := sys.ImportBackup(badZip)
	if err == nil {
		t.Fatal("含损坏定时任务的备份应报错")
	}
	after, readErr := os.ReadFile(jobsPath)
	if readErr != nil || string(after) != string(orig) {
		t.Fatalf("导入失败后原定时任务文件必须原样保留: got=%q err=%v", after, readErr)
	}
	if degraded, _ := sys.cron.LoadDegraded(); degraded {
		t.Fatal("导入失败不得让 cron 进入降级状态")
	}
	if sys.cfg.TimezoneInfo() == "Asia/Shanghai" {
		t.Fatal("cron 预校验失败时 config.json 也不应已被导入")
	}
}
