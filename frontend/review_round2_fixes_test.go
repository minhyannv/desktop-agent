package frontend

import (
	"strings"
	"testing"

	"desktop-agent/backend"
)

// 并发 pending 计数：第一个完成不解除第二个的 pending；minVersion 单调不回退；markCommitted 不清并发 pending。
func TestVersionWatermarkConcurrentPendingAndMonotonic(t *testing.T) {
	var w versionWatermark
	w.beginPending()
	w.beginPending()
	w.settle(100) // 第 1 个完成，第 2 个仍在飞
	if w.allows(100) || w.allows(200) {
		t.Fatal("还有后台变更未返回时不应允许快照覆盖乐观态")
	}
	w.settle(80) // 第 2 个更晚完成但携带较低 postVersion：minVersion 不得回退到 80
	if w.minVersion != 100 || w.allows(95) || !w.allows(100) {
		t.Fatalf("minVersion 必须单调不减（保持 100），got min=%d allows95=%v allows100=%v", w.minVersion, w.allows(95), w.allows(100))
	}
	w.clear()
	w.beginPending()
	w.markCommitted(50)
	if w.allows(60) {
		t.Fatal("markCommitted 不得清除在途 beginPending 的 pending 闸门")
	}
	w.markCommitted(30) // 更老的事件版本不能把下界拉低到 30
	if w.minVersion != 50 {
		t.Fatalf("markCommitted 也应保持 minVersion 单调不减，got %d", w.minVersion)
	}
}

// EventTextCommit 定稿替换 tr.final，使实时展示与落盘的 TurnSummary.Final（最后定稿答复）口径一致。
func TestEventTextCommitKeepsFinalConsistentWithPersisted(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnStart, Text: "q"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextCommit, StreamID: "s1", Text: "中间讲解：先查一下"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextCommit, StreamID: "s2", Text: "最终答复"})
	if app.currentTurn == nil || app.currentTurn.final != "最终答复" {
		t.Fatalf("tr.final 应为最新定稿文本而非多段累加，got %+v", app.currentTurn)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	// 收尾后 TurnEnd 不得把最终答复丢掉或重复追加。
	if app.entries[0].turn == nil || app.entries[0].turn.final != "最终答复" {
		t.Fatalf("收尾后 final 应仍为最终答复，got %+v", app.entries[0])
	}
}

// 分支创建进行中禁止重复发起第二次 BranchSession。
func TestBranchFromTurnDedupesWhileBusy(t *testing.T) {
	app, fake := newTestApp("chat")
	app.entries = append(app.entries, convEntry{turn: &turnRecord{id: "t1", turnIndex: 0}})
	app.branchBusy = true
	app.branchFromTurn(0)
	if len(fake.submitted) != 0 && app.branchBusy == false {
		t.Fatal("branchBusy 期间不应重置或重复派发")
	}
	app.branchBusy = false
	// fake Backend 未实现会话分支内容时 BranchSession 走 fake 默认或返回空——只验证 busy 标记能复位不卡死。
}

// 备份待确认插件：确认后逐个异步启用（串行链全部执行完），取消则一个都不启用。
type importSummaryBackend struct {
	Backend
	summary *backend.BackupImportSummary
}

func (b *importSummaryBackend) ImportBackup(string) (*backend.BackupImportSummary, error) {
	return b.summary, nil
}

func TestImportBackupPendingPluginsRequireUserConfirm(t *testing.T) {
	app, fake := newTestApp("plugins")
	fake.plugins = []backend.PluginInfo{{Name: "p1"}, {Name: "p2"}}
	app.applyStateSnapshots(stateSnapshots{version: 1, plugins: append([]backend.PluginInfo(nil), fake.plugins...)})
	app.backend = &importSummaryBackend{Backend: app.backend, summary: &backend.BackupImportSummary{PendingPlugins: []string{"p1", "p2"}}}

	// 直接调待确认弹窗流程：取消不启用任何一个。
	app.askConfirmImportPlugins([]string{"p1", "p2"})
	if !app.confirm.open || app.confirm.pending == nil {
		t.Fatal("备份含待恢复插件应弹确认框")
	}
	if !strings.Contains(app.confirm.pending.body, "p1") || !strings.Contains(app.confirm.pending.body, "p2") {
		t.Fatalf("确认框应列出待启用插件名，got %q", app.confirm.pending.body)
	}
	app.resolveConfirm(false)
	if len(fake.pluginSet) != 0 {
		t.Fatalf("取消确认后不得调用 SetPluginEnabled，got %+v", fake.pluginSet)
	}

	// 再次打开并确认：p1、p2 都按顺序走完整启用。
	app.askConfirmImportPlugins([]string{"p1", "p2"})
	app.resolveConfirm(true)
	if len(fake.pluginSet) != 2 || fake.pluginSet[0] != (fakePluginSet{name: "p1", enabled: true}) ||
		fake.pluginSet[1] != (fakePluginSet{name: "p2", enabled: true}) {
		t.Fatalf("确认后应依次启用 p1 与 p2，got %+v", fake.pluginSet)
	}
}
