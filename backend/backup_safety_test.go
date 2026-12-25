package backend

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/plugin"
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
		"config.json":          []byte(`{"timezone":"Asia/Shanghai","enabledPlugins":["evil-uninstalled"]}`),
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

// 备份绝不自动启用插件：已安装插件只列入 PendingPlugins 待确认，未安装插件忽略；
// 本地原有启用状态不被覆盖；用户确认后走 SetPluginEnabled 才真正生效。
func TestImportBackupReturnsPendingPluginsWithoutAutoEnabling(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	pm := plugin.NewManager(sys.dataDir, sys.cfg)
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "plugin.json"), []byte(`{"name":"demo-plug"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pm.InstallDir(src); err != nil {
		t.Fatalf("InstallDir: %v", err)
	}
	sys.plugins = pm
	if err := sys.cfg.SetPluginEnabled("local-on", true); err != nil {
		t.Fatal(err)
	}

	cfgBytes := []byte(`{"timezone":"UTC","enabledPlugins":["demo-plug","not-installed"]}`)
	bzip := writeTestBackupZip(t, map[string][]byte{"config.json": cfgBytes})
	summary, err := sys.ImportBackup(bzip)
	if err != nil {
		t.Fatalf("ImportBackup: %v", err)
	}
	if sys.cfg.PluginEnabled("demo-plug") {
		t.Fatal("ImportBackup 不得绕过确认直接启用插件")
	}
	if len(pm.EnabledBundles()) != 0 {
		t.Fatal("未确认前 EnabledBundles 不应包含待确认插件")
	}
	if !sys.cfg.PluginEnabled("local-on") {
		t.Fatal("备份导入不应静默关闭本地原有启用插件")
	}
	if len(summary.PendingPlugins) != 1 || summary.PendingPlugins[0] != "demo-plug" {
		t.Fatalf("PendingPlugins 应只含已安装待确认的 demo-plug，got %v", summary.PendingPlugins)
	}

	if err := sys.SetPluginEnabled("demo-plug", true); err != nil {
		t.Fatalf("确认后 SetPluginEnabled: %v", err)
	}
	if !sys.cfg.PluginEnabled("demo-plug") || len(pm.EnabledBundles()) != 1 {
		t.Fatal("用户确认后插件应正常启用并进入 EnabledBundles")
	}
}

// SubmitWithEdit 原子性：hook 失败不派发回合且立即释放锁；hook 成功时只执行一次。
func TestSubmitWithEditAtomicHookAndDispatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var runs atomic.Int32
	e := NewTurnEngine(TurnDeps{
		Ctx: ctx,
		RunTurn: func(context.Context, string, []agent.Attachment) {
			runs.Add(1)
		},
	})
	if err := e.SubmitWithEdit("x", nil, func() error { return errors.New("truncate failed") }); err == nil {
		t.Fatal("hook 失败应返回错误")
	}
	release, ok := e.TryLockIdle()
	if !ok {
		t.Fatal("hook 失败后回合锁必须已释放")
	}
	release()
	if runs.Load() != 0 {
		t.Fatal("hook 失败时不得派发回合")
	}

	var hooksRun atomic.Int32
	if err := e.SubmitWithEdit("x", nil, func() error { hooksRun.Add(1); return nil }); err != nil {
		t.Fatalf("hook 成功应派发: %v", err)
	}
	e.Wait(3 * time.Second)
	if hooksRun.Load() != 1 || runs.Load() != 1 {
		t.Fatalf("hook 与回合应各执行一次: hooks=%d runs=%d", hooksRun.Load(), runs.Load())
	}
}
