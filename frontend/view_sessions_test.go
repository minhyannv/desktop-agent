package frontend

import (
	"errors"
	"strings"
	"testing"

	"desktop-agent/backend"
)

func TestFilterSessionMetasByTitle(t *testing.T) {
	metas := []backend.SessionMeta{
		{ID: "a", Title: "修复登录 Bug"},
		{ID: "b", Title: "重构 UI"},
		{ID: "c", Title: ""}, // 展示为「未命名会话」
	}
	if got := filterSessionMetas(metas, "  "); len(got) != 3 {
		t.Errorf("空查询应返回全部: %+v", got)
	}
	if got := filterSessionMetas(metas, "bug"); len(got) != 1 || got[0].ID != "a" {
		t.Errorf("应忽略大小写匹配: %+v", got)
	}
	if got := filterSessionMetas(metas, "未命名"); len(got) != 1 || got[0].ID != "c" {
		t.Errorf("无标题会话应按展示名匹配: %+v", got)
	}
	if got := filterSessionMetas(metas, "不存在"); len(got) != 0 {
		t.Errorf("无匹配应返回空: %+v", got)
	}
}

func TestSaveSessionRenameValidatesAndRefreshes(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = []backend.SessionMeta{{ID: "s1", Title: "旧标题"}}
	app.session.renameOpen = true
	app.session.renameID = "s1"
	app.session.renameTitle = "   "
	app.saveSessionRename()
	if !app.session.renameOpen {
		t.Error("空标题失败时应保持浮层打开")
	}
	if app.notice.noticeOK || app.notice.notice == "" {
		t.Errorf("空标题应给出失败提示: ok=%v notice=%q", app.notice.noticeOK, app.notice.notice)
	}

	app.session.renameTitle = "  新标题  "
	app.saveSessionRename()
	if app.session.renameOpen {
		t.Error("重命名成功应关闭浮层")
	}
	if len(fake.sessions) != 1 || fake.sessions[0].Title != "新标题" {
		t.Errorf("应提交去空白后的标题: %+v", fake.sessions)
	}
	if len(app.session.sessions) != 1 || app.session.sessions[0].Title != "新标题" {
		t.Errorf("成功后应刷新会话列表: %+v", app.session.sessions)
	}

	// 会话不存在（例如已被删除）时失败并保留浮层。
	app.session.renameOpen = true
	app.session.renameID = "missing"
	app.session.renameTitle = "新标题"
	app.saveSessionRename()
	if !app.session.renameOpen || app.notice.noticeOK {
		t.Errorf("不存在的会话应失败并保持浮层: open=%v ok=%v", app.session.renameOpen, app.notice.noticeOK)
	}
}

func TestExportSessionShowsPathOrError(t *testing.T) {
	app, fake := newTestApp("chat")
	app.exportSession()
	if !app.notice.noticeOK || app.notice.notice != "会话已导出：exports/session.md" {
		t.Errorf("成功回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
	fake.exportSessionErr = errors.New("当前会话没有可导出的回合")
	app.exportSession()
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "当前会话没有可导出的回合") {
		t.Errorf("失败回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

func TestCopyTextEmptyShowsFailureWithoutClipboard(t *testing.T) {
	app, _ := newTestApp("chat")
	app.copyText("   ", "已复制回复")
	if app.notice.noticeOK || app.notice.notice == "" {
		t.Errorf("空内容复制应失败并提示: %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}
