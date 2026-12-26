package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// 记忆页展示当前内容并可保存：保存成功后同步草稿与已保存内容并给出成功回执。
func TestMemoryViewRendersAndSaves(t *testing.T) {
	app, fake := newTestApp("memory")
	fake.memoryContent = "- 偏好：原有约定"
	app.applyMemorySnapshot(app.fetchStateSnapshots("memory"))
	if !app.memory.loaded || app.memory.content != "- 偏好：原有约定" || app.memory.draft != "- 偏好：原有约定" {
		t.Fatalf("记忆快照未载入: %+v", app.memory)
	}

	tt := ui.NewTester(app.view, 1000, 800)
	expectLabel(t, tt, "记忆", true)
	expectLabel(t, tt, "保存记忆", true)
	expectLabel(t, tt, "正在加载记忆设定…", false)

	app.memory.draft = "- 偏好：新的约定"
	tt = ui.NewTester(app.view, 1000, 800)
	if err := tt.Click("保存记忆"); err != nil {
		t.Fatalf("点击保存记忆: %v", err)
	}
	if len(fake.memoryWrites) != 1 || fake.memoryWrites[0] != "- 偏好：新的约定" {
		t.Fatalf("WriteMemory 调用 = %v", fake.memoryWrites)
	}
	if app.memory.content != "- 偏好：新的约定" || app.memory.draft != "- 偏好：新的约定" {
		t.Errorf("保存后状态未同步: %+v", app.memory)
	}
	if app.memory.saving {
		t.Error("保存完成后 saving 应复位")
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "记忆设定已保存") {
		t.Errorf("成功回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 保存失败时保留用户草稿与已保存内容，并给出失败提示。
func TestMemorySaveFailureKeepsDraft(t *testing.T) {
	app, fake := newTestApp("memory")
	fake.memoryErr = errors.New("磁盘已满")
	app.memory = memoryState{loaded: true, content: "- 旧内容", draft: "- 新草稿"}
	app.saveMemory()
	if len(fake.memoryWrites) != 1 || fake.memoryWrites[0] != "- 新草稿" {
		t.Fatalf("WriteMemory 调用 = %v", fake.memoryWrites)
	}
	if app.memory.content != "- 旧内容" || app.memory.draft != "- 新草稿" {
		t.Errorf("失败后不得覆盖草稿/已保存内容: %+v", app.memory)
	}
	if app.memory.saving {
		t.Error("失败后 saving 应复位")
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "保存记忆设定失败") {
		t.Errorf("失败回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 轮询快照不得冲掉未保存草稿；草稿与已保存内容一致时正常同步外部更新。
func TestMemorySnapshotPreservesDirtyDraft(t *testing.T) {
	app, fake := newTestApp("memory")
	app.memory = memoryState{loaded: true, content: "v1", draft: "正在编辑"}
	fake.memoryContent = "v2"
	app.applyMemorySnapshot(app.fetchStateSnapshots("memory"))
	if app.memory.draft != "正在编辑" || app.memory.content != "v1" {
		t.Errorf("脏草稿被快照覆盖: %+v", app.memory)
	}

	app.memory.draft = "v1"
	app.memory.loaded = true
	app.memory.content = "v1"
	app.applyMemorySnapshot(app.fetchStateSnapshots("memory"))
	if app.memory.content != "v2" || app.memory.draft != "v2" {
		t.Errorf("干净草稿应同步外部更新: %+v", app.memory)
	}
}

// 记忆内容只在记忆页拉取，避免其他页面每轮读取文件。
func TestSnapshotsFetchMemoryOnlyOnMemoryPage(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.memoryContent = "- 偏好"
	_ = app.fetchStateSnapshots("chat")
	if fake.memoryCalls != 0 {
		t.Errorf("对话页不应拉取记忆，GetMemory 调用 = %d", fake.memoryCalls)
	}
	sn := app.fetchStateSnapshots("memory")
	if fake.memoryCalls != 1 || !sn.memorySet || sn.memory != "- 偏好" {
		t.Errorf("记忆页应拉取记忆: calls=%d set=%v memory=%q", fake.memoryCalls, sn.memorySet, sn.memory)
	}
}

// 记忆总开关关闭时记忆页展示停用提示。
func TestMemoryViewShowsDisabledBanner(t *testing.T) {
	app, fake := newTestApp("memory")
	fake.memoryContent = "- 偏好：正文"
	app.applyMemorySnapshot(app.fetchStateSnapshots("memory"))
	app.snapshots.memoryEnabled = false

	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "记忆功能已关闭", true)
	expectLabel(t, tt, "自动注入与记忆读写工具均已停用；可在「设置 → 安全与隐私」中重新启用。", true)
}

// 记忆为空时正文框以灰色多行参考写法作占位提示，但不写入草稿、不额外占一块模板框。
func TestMemoryViewEmptyShowsPlaceholder(t *testing.T) {
	app, _ := newTestApp("memory")
	fake := app.backend.(*fakeBackend)
	fake.memoryContent = ""
	app.applyMemorySnapshot(app.fetchStateSnapshots("memory"))

	tt := ui.NewTester(app.view, 1000, 800)
	expectLabel(t, tt, "记忆", true)
	var found bool
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && info.Placeholder == memoryBodyPlaceholder && info.Value == "" {
			found = true
		}
	}
	if !found {
		t.Fatal("记忆为空时正文框应以参考写法作占位提示")
	}
	if app.memory.draft != "" {
		t.Errorf("占位提示不应写入草稿: %q", app.memory.draft)
	}
	// 无改动时保存按钮禁用，不会误把占位存成设定。
	for _, info := range tt.AccessAll() {
		if info.Name == "保存记忆" && !info.Disabled {
			t.Error("无改动时保存按钮应禁用")
		}
	}
	if len(fake.memoryWrites) != 0 {
		t.Errorf("展示占位不应触发写入, got %v", fake.memoryWrites)
	}
}

// 已有内容后清空草稿并保存：写入空串清除记忆，且空草稿态展示灰色占位。
func TestMemoryClearByEmptySave(t *testing.T) {
	app, fake := newTestApp("memory")
	fake.memoryContent = "- 旧设定"
	app.applyMemorySnapshot(app.fetchStateSnapshots("memory"))
	app.memory.draft = ""
	tt := ui.NewTester(app.view, 1000, 800)
	if err := tt.Click("保存记忆"); err != nil {
		t.Fatalf("点击保存记忆: %v", err)
	}
	if len(fake.memoryWrites) != 1 || fake.memoryWrites[0] != "" {
		t.Errorf("清空保存应写入空串, got %v", fake.memoryWrites)
	}
}

// 已有非空记忆时不展示参考写法占位。
func TestMemoryViewNonEmptyHidesPlaceholder(t *testing.T) {
	app, fake := newTestApp("memory")
	fake.memoryContent = "- 已有约定"
	app.applyMemorySnapshot(app.fetchStateSnapshots("memory"))
	tt := ui.NewTester(app.view, 1000, 800)
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && info.Placeholder == memoryBodyPlaceholder {
			t.Fatal("已有内容时不应再展示参考写法占位")
		}
	}
}
