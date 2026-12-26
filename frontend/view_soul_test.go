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

// 人格页前端提示不含外部品牌字样；内容为空时编辑框内以参考模板作灰色占位提示，
// 但不写入草稿，保留「留空保存清除人格」语义，也不出现多余的填入按钮或独立模板框。
func TestSoulViewEmptyOffersTemplateWithoutBrandName(t *testing.T) {
	app, fake := newTestApp("soul")
	fake.soulContent = ""
	app.applySoulSnapshot(app.fetchStateSnapshots("soul"))

	tt := ui.NewTester(app.view, 1000, 800)
	for _, text := range tt.Texts() {
		if strings.Contains(strings.ToLower(text), "openclaw") {
			t.Fatalf("人格页提示不应出现品牌字样: %q", text)
		}
	}
	var foundPlaceholder bool
	for _, info := range tt.AccessAll() {
		for _, text := range []string{info.Name, info.Value, info.Description, info.Placeholder} {
			if strings.Contains(strings.ToLower(text), "openclaw") {
				t.Fatalf("人格页提示不应出现品牌字样: %+v", info)
			}
		}
		if info.Role == ui.RoleTextField && info.Placeholder == soulTemplate && info.Value == "" {
			// 模板只作占位提示，可编辑草稿框此时为空。
			foundPlaceholder = true
		}
		if info.Value == soulTemplate {
			t.Fatalf("模板不应作为独立只读框渲染: %+v", info)
		}
	}
	if !foundPlaceholder {
		t.Fatal("内容为空时应以参考模板作占位提示")
	}
	expectLabel(t, tt, "填入模板", false)
	if app.soul.draft != "" {
		t.Errorf("展示模板不应改动草稿: %q", app.soul.draft)
	}
	// 草稿与已保存内容都为空时无改动，保存按钮禁用，不会误把模板正文写入。
	for _, info := range tt.AccessAll() {
		if info.Name == "保存人格" && !info.Disabled {
			t.Error("无改动时保存按钮应禁用")
		}
	}
	if len(fake.soulWrites) != 0 {
		t.Errorf("展示模板不应触发写入, got %v", fake.soulWrites)
	}
}

// 已有内容后清空草稿并保存：写入空串清除人格，且空草稿态展示灰色模板。
func TestSoulClearByEmptySave(t *testing.T) {
	app, fake := newTestApp("soul")
	fake.soulContent = "旧设定"
	app.applySoulSnapshot(app.fetchStateSnapshots("soul"))
	app.soul.draft = ""
	tt := ui.NewTester(app.view, 1000, 800)
	if err := tt.Click("保存人格"); err != nil {
		t.Fatalf("点击保存人格: %v", err)
	}
	if len(fake.soulWrites) != 1 || fake.soulWrites[0] != "" {
		t.Errorf("清空保存应写入空串, got %v", fake.soulWrites)
	}
}

// 已有非空人格时不展示参考模板占位。
func TestSoulViewNonEmptyHidesTemplate(t *testing.T) {
	app, fake := newTestApp("soul")
	fake.soulContent = "已有语气设定"
	app.applySoulSnapshot(app.fetchStateSnapshots("soul"))
	tt := ui.NewTester(app.view, 1000, 800)
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && (info.Placeholder == soulTemplate || info.Value == soulTemplate) {
			t.Fatal("已有内容时不应再展示参考模板")
		}
	}
}
