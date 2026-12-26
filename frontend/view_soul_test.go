package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// 人格页展示当前内容并可保存：保存成功后同步草稿与已保存内容并给出成功回执。
func TestSoulViewRendersAndSaves(t *testing.T) {
	app, fake := newTestApp("soul")
	fake.soulContent = "原有语气"
	app.applySoulSnapshot(app.fetchStateSnapshots("soul"))
	if !app.soul.loaded || app.soul.content != "原有语气" || app.soul.draft != "原有语气" {
		t.Fatalf("人格快照未载入: %+v", app.soul)
	}

	tt := ui.NewTester(app.view, 1000, 800)
	expectLabel(t, tt, "人格", true)
	expectLabel(t, tt, "保存人格", true)
	expectLabel(t, tt, "正在加载人格设定…", false)

	app.soul.draft = "新的语气：简洁直接。"
	tt = ui.NewTester(app.view, 1000, 800)
	if err := tt.Click("保存人格"); err != nil {
		t.Fatalf("点击保存人格: %v", err)
	}
	if len(fake.soulWrites) != 1 || fake.soulWrites[0] != "新的语气：简洁直接。" {
		t.Fatalf("WriteSoul 调用 = %v", fake.soulWrites)
	}
	if app.soul.content != "新的语气：简洁直接。" || app.soul.draft != "新的语气：简洁直接。" {
		t.Errorf("保存后状态未同步: %+v", app.soul)
	}
	if app.soul.saving {
		t.Error("保存完成后 saving 应复位")
	}
	if !app.notice.noticeOK || !strings.Contains(app.notice.notice, "人格设定已保存") {
		t.Errorf("成功回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 保存失败时保留用户草稿与已保存内容，并给出失败提示。
func TestSoulSaveFailureKeepsDraft(t *testing.T) {
	app, fake := newTestApp("soul")
	fake.soulErr = errors.New("磁盘已满")
	app.soul = soulState{loaded: true, content: "旧设定", draft: "新草稿"}
	app.saveSoul()
	if len(fake.soulWrites) != 1 || fake.soulWrites[0] != "新草稿" {
		t.Fatalf("WriteSoul 调用 = %v", fake.soulWrites)
	}
	if app.soul.content != "旧设定" || app.soul.draft != "新草稿" {
		t.Errorf("失败后不得覆盖草稿/已保存内容: %+v", app.soul)
	}
	if app.soul.saving {
		t.Error("失败后 saving 应复位")
	}
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "保存人格设定失败") {
		t.Errorf("失败回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 轮询快照不得冲掉未保存草稿；草稿与已保存内容一致时正常同步外部更新。
func TestSoulSnapshotPreservesDirtyDraft(t *testing.T) {
	app, fake := newTestApp("soul")
	app.soul = soulState{loaded: true, content: "v1", draft: "正在编辑"}
	fake.soulContent = "v2"
	app.applySoulSnapshot(app.fetchStateSnapshots("soul"))
	if app.soul.draft != "正在编辑" || app.soul.content != "v1" {
		t.Errorf("脏草稿被快照覆盖: %+v", app.soul)
	}

	app.soul.draft = "v1"
	app.soul.loaded = true
	app.soul.content = "v1"
	app.applySoulSnapshot(app.fetchStateSnapshots("soul"))
	if app.soul.content != "v2" || app.soul.draft != "v2" {
		t.Errorf("干净草稿应同步外部更新: %+v", app.soul)
	}
}

// 人格内容只在人格页拉取，避免其他页面每轮读取文件。
func TestSnapshotsFetchSoulOnlyOnSoulPage(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.soulContent = "人格"
	_ = app.fetchStateSnapshots("chat")
	if fake.soulCalls != 0 {
		t.Errorf("对话页不应拉取人格，GetSoul 调用 = %d", fake.soulCalls)
	}
	sn := app.fetchStateSnapshots("soul")
	if fake.soulCalls != 1 || !sn.soulSet || sn.soul != "人格" {
		t.Errorf("人格页应拉取人格: calls=%d set=%v soul=%q", fake.soulCalls, sn.soulSet, sn.soul)
	}
}

// 侧栏提供人格入口，点击切换到人格页。
func TestSoulEntryInLeftNav(t *testing.T) {
	app, _ := newTestApp("chat")
	nav := ui.NewTester(app.leftNav, 320, 640)
	expectLabel(t, nav, "人格", true)
	if err := nav.Click("人格"); err != nil {
		t.Fatalf("点击人格入口: %v", err)
	}
	if app.nav != "soul" {
		t.Errorf("nav = %q, want soul", app.nav)
	}
}
