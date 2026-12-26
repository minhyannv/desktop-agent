package frontend

import (
	"errors"
	"strings"
	"testing"
	"time"

	"desktop-agent/backend"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components/chat"
)

// 历史抽屉：每张会话卡片显示标题、相对时间、当前徽标与图标操作；
// 顶栏含搜索入口，点击标题可切换会话。
func TestHistoryDrawerShowsSessionCardsAndActions(t *testing.T) {
	app, fake := newTestApp("chat")
	now := time.Now().Unix()
	fake.sessions = []backend.SessionMeta{
		{ID: "s1", Title: "当前会话标题", UpdatedAt: now},
		{ID: "s2", Title: "另一个会话", UpdatedAt: now},
		{ID: "s3", Title: "", UpdatedAt: now},
	}
	app.session.sessions = fake.sessions
	app.session.sessionID = "s1"
	app.session.historyExpanded = true
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(contentTheme(c))
		app.view(c)
	}, 900, 700)
	for _, want := range []string{"历史对话", "当前会话标题", "另一个会话", "未命名会话", "当前", "⋯", "搜索会话", "关闭"} {
		expectLabel(t, tt, want, true)
	}
	for _, gone := range []string{"导出会话", "重命名", "删除该会话"} {
		expectLabel(t, tt, gone, false) // 低频操作收进「⋯」菜单，卡片行不再常驻
	}
	// 搜索过滤：命中项保留，未命中项消失（模拟输入框变化触发搜索）。
	app.session.search = "另一个"
	app.ensureSessionSearch("另一个")
	tt = ui.NewTester(func(c *ui.Context) {
		c.SetTheme(contentTheme(c))
		app.view(c)
	}, 900, 700)
	expectLabel(t, tt, "另一个会话", true)
	expectLabel(t, tt, "当前会话标题", false)
	// 点击当前会话标题：直接收起抽屉（清空搜索后重建视图）。
	app.session.search = ""
	app.ensureSessionSearch("")
	tt = ui.NewTester(func(c *ui.Context) {
		c.SetTheme(contentTheme(c))
		app.view(c)
	}, 900, 700)
	if err := tt.Click("当前会话标题"); err != nil {
		t.Fatalf("点击当前会话标题: %v", err)
	}
	if app.session.historyExpanded {
		t.Error("点击当前会话应收起抽屉")
	}
}

// 历史抽屉的操作入口：重命名打开浮层，删除经确认框二次确认，切换非当前会话收起抽屉。
func TestHistoryDrawerActionsWire(t *testing.T) {
	app, fake := newTestApp("chat")
	now := time.Now().Unix()
	fake.sessions = []backend.SessionMeta{
		{ID: "s1", Title: "当前会话", UpdatedAt: now},
		{ID: "s2", Title: "另一个会话", UpdatedAt: now},
	}
	app.session.sessions = fake.sessions
	app.session.sessionID = "s1"
	app.session.historyExpanded = true
	view := func(c *ui.Context) {
		c.SetTheme(contentTheme(c))
		app.view(c)
	}

	tt := ui.NewTester(view, 900, 700)
	if err := tt.Click("⋯"); err != nil {
		t.Fatalf("打开会话操作菜单: %v", err)
	}
	for _, item := range []string{"导出会话", "重命名", "删除会话"} {
		found := false
		for _, got := range tt.Menu() {
			if got == item {
				found = true
			}
		}
		if !found {
			t.Errorf("会话菜单缺少 %q，实际菜单=%v", item, tt.Menu())
		}
	}
	if err := tt.ChooseMenuItem("重命名"); err != nil {
		t.Fatalf("点击重命名: %v", err)
	}
	if !app.session.renameOpen || app.session.renameID != "s1" {
		t.Errorf("重命名浮层 = open:%v id:%q, want open s1", app.session.renameOpen, app.session.renameID)
	}
	app.session.renameOpen = false

	tt = ui.NewTester(view, 900, 700)
	if err := tt.Click("⋯"); err != nil {
		t.Fatalf("打开会话操作菜单: %v", err)
	}
	if err := tt.ChooseMenuItem("删除会话"); err != nil {
		t.Fatalf("点击删除: %v", err)
	}
	if !app.confirm.open {
		t.Error("删除应弹出确认框")
	}
	app.confirm.open = false
	app.confirm.pending = nil

	tt = ui.NewTester(view, 900, 700)
	if err := tt.Click("另一个会话"); err != nil {
		t.Fatalf("切换会话: %v", err)
	}
	if app.session.historyExpanded {
		t.Error("切换到其他会话应收起抽屉")
	}
}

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

func TestWriteSessionExportShowsChosenPathOrError(t *testing.T) {
	app, fake := newTestApp("chat")
	app.writeSessionExport("s1", "/tmp/我的会话.md")
	if !app.notice.noticeOK || app.notice.notice != "会话已导出：/tmp/我的会话.md" {
		t.Errorf("成功回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
	if fake.exportSessionID != "s1" || fake.exportSessionPath != "/tmp/我的会话.md" {
		t.Errorf("导出参数 = (%q, %q)", fake.exportSessionID, fake.exportSessionPath)
	}
	fake.exportSessionErr = errors.New("该会话没有可导出的回合")
	app.writeSessionExport("s1", "/tmp/我的会话.md")
	if app.notice.noticeOK || !strings.Contains(app.notice.notice, "该会话没有可导出的回合") {
		t.Errorf("失败回执 = %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

func TestSessionExportFileNameSanitizesTitle(t *testing.T) {
	name := sessionExportFileName(`  标题/含:非法*字符?  `)
	if !strings.HasPrefix(name, "会话-标题_含_非法_字符_-") || !strings.HasSuffix(name, ".md") {
		t.Errorf("默认文件名 = %q，应以清理后的标题开头并以 .md 结尾", name)
	}
	if strings.ContainsAny(name, `\/:*?"<>|`) {
		t.Errorf("默认文件名含非法字符: %q", name)
	}
	if got := sessionExportFileName(""); !strings.HasPrefix(got, "会话-未命名会话-") {
		t.Errorf("空标题默认文件名 = %q", got)
	}
	if path := sessionExportDefaultPath("标题"); !strings.HasSuffix(path, ".md") {
		t.Errorf("默认保存路径 = %q", path)
	}
}

func TestCopyTextEmptyShowsFailureWithoutClipboard(t *testing.T) {
	app, _ := newTestApp("chat")
	app.copyText("   ", "已复制回复")
	if app.notice.noticeOK || app.notice.notice == "" {
		t.Errorf("空内容复制应失败并提示: %q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 页头回合数只统计真实回合，不把系统提示行（压缩说明等）算作回合。
func TestSessionHeaderCountsOnlyTurns(t *testing.T) {
	app, _ := newTestApp("chat")
	app.entries = append(app.entries, convEntry{system: "系统提示"})
	app.appendTurn("第一回合", chat.Completed)
	app.entries = append(app.entries, convEntry{system: "压缩提示"})
	app.appendTurn("第二回合", chat.Completed)

	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(contentTheme(c))
		app.view(c)
	}, 1000, 700)
	expectLabel(t, tt, "2 个回合", true)
	if tt.HasText("4 个回合") {
		t.Error("系统提示行不应计入回合数")
	}
}
