package frontend

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components/chat"

	"desktop-agent/backend"
)

// 输入区模型选择器兜底：当前生效模型已不在配置列表时，标签标注「未配置」。
func TestModelPickerMarksMissingActiveModel(t *testing.T) {
	app, _ := newTestApp("chat")
	app.model.models = []backend.ModelEntry{{Name: "m1"}}
	app.model.defaultModel = "m1"
	app.model.activeModel = "gone"
	tt := ui.NewTester(app.view, 1000, 800)
	expectLabel(t, tt, "本会话：gone（未配置）", true)
}

// 从有模型覆盖的会话切到无覆盖会话后，选择器必须回落到默认模型：
// 残留上一个会话的覆盖模型会让界面显示与后端实际请求用的模型不一致。
func TestSessionSwitchClearsStaleModelOverride(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1"}, {Name: "m2"}}
	fake.sessions = []backend.SessionMeta{
		{ID: "s1", WorkspaceID: "ws-1", WorkDir: "/work/default"},
		{ID: "s2", WorkspaceID: "ws-1", WorkDir: "/work/default"},
		{ID: "s3", WorkspaceID: "ws-1", WorkDir: "/work/default"},
	}
	fake.sessionModels = map[string]string{"s1": "m2", "s3": "m2"}
	app.refreshSessions()
	app.openSessionByID("s1")
	if app.model.activeModel != "m2" {
		t.Fatalf("有覆盖的会话应显示 m2，got %q", app.model.activeModel)
	}

	// 切到没有覆盖的会话
	app.openSessionByID("s2")
	if app.model.activeModel != "m1" {
		t.Errorf("切到无覆盖会话后应回落到默认模型 m1，got %q", app.model.activeModel)
	}

	// 切到有覆盖的会话再切走
	app.openSessionByID("s3")
	if app.model.activeModel != "m2" {
		t.Fatalf("s3 应显示 m2，got %q", app.model.activeModel)
	}
	app.openSessionByID("s2")
	if app.model.activeModel != "m1" {
		t.Errorf("切回无覆盖会话后也应回落到默认模型 m1，got %q", app.model.activeModel)
	}
}

// importRecordingBackend 记录 ImportBackup 调用次数。
type importRecordingBackend struct {
	Backend
	calls int
}

func (b *importRecordingBackend) ImportBackup(string) (*backend.BackupImportSummary, error) {
	b.calls++
	return &backend.BackupImportSummary{}, nil
}

// 导入备份是破坏性覆盖操作：必须经二次确认才执行，取消不调用后端。
func TestImportBackupRequiresConfirmation(t *testing.T) {
	app, _ := newTestApp("settings")
	rec := &importRecordingBackend{Backend: app.backend}
	app.backend = rec

	app.confirmImportBackup("/tmp/backup.zip")
	if !app.confirm.open || app.confirm.pending == nil {
		t.Fatal("选中备份文件后应先弹二次确认")
	}
	if !strings.Contains(app.confirm.pending.body, "覆盖") {
		t.Errorf("确认文案应说明会覆盖当前数据，got %q", app.confirm.pending.body)
	}
	if rec.calls != 0 {
		t.Fatalf("确认前不得执行导入，calls=%d", rec.calls)
	}
	app.resolveConfirm(false)
	if rec.calls != 0 || app.confirm.open {
		t.Errorf("取消确认后不得导入: calls=%d open=%v", rec.calls, app.confirm.open)
	}

	app.confirmImportBackup("/tmp/backup.zip")
	app.resolveConfirm(true)
	if rec.calls != 1 {
		t.Errorf("确认后应执行一次导入，calls=%d", rec.calls)
	}
}

// 带附件提交失败时透出后端给出的具体原因，保留草稿与附件并回滚 Waiting 回合卡。
func TestAttachmentSubmitFailureSurfacesReason(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.submitFilesErr = errors.New("图片 big.png 超过 10 MB")
	app.draft = "看这张图"
	app.pendingFiles = []string{"/tmp/big.png"}
	app.send()

	if len(fake.submitted) != 0 {
		t.Errorf("失败不应记录提交: %v", fake.submitted)
	}
	if !strings.Contains(app.notice.notice, "超过 10 MB") || app.notice.noticeOK {
		t.Errorf("应展示后端给出的具体原因（非通用文案），notice=%q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
	if app.draft != "看这张图" || len(app.pendingFiles) != 1 || app.pendingFiles[0] != "/tmp/big.png" {
		t.Errorf("失败应保留草稿与附件: draft=%q files=%v", app.draft, app.pendingFiles)
	}
	if len(app.chat.entries) != 0 || app.chat.currentTurn != nil {
		t.Errorf("失败应回滚 Waiting 回合卡: entries=%d current=%v", len(app.chat.entries), app.chat.currentTurn)
	}
}

// 带附件提交遇引擎忙：回滚回合卡并提示原因，草稿与附件保留。
func TestAttachmentSubmitBusyRollsBack(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.submitBusy = true
	app.draft = "图"
	app.pendingFiles = []string{"/tmp/a.png"}
	app.send()
	if len(fake.submitted) != 0 || len(app.chat.entries) != 0 || app.chat.currentTurn != nil {
		t.Errorf("忙时不应提交或留下回合卡: submitted=%v entries=%d", fake.submitted, len(app.chat.entries))
	}
	if !strings.Contains(app.notice.notice, "上一回合尚未结束") || app.draft != "图" || len(app.pendingFiles) != 1 {
		t.Errorf("忙时应提示原因并保留草稿/附件: notice=%q draft=%q files=%v", app.notice.notice, app.draft, app.pendingFiles)
	}
}

// 带附件提交成功：清空草稿与附件，回合卡带附件路径。
func TestAttachmentSubmitSuccess(t *testing.T) {
	app, fake := newTestApp("chat")
	app.draft = "看图"
	app.pendingFiles = []string{"/tmp/ok.png"}
	app.send()
	if len(fake.submitted) != 1 || !strings.Contains(fake.submitted[0], "/tmp/ok.png") {
		t.Fatalf("submitted = %v", fake.submitted)
	}
	if app.draft != "" || len(app.pendingFiles) != 0 {
		t.Errorf("成功后应清空草稿与附件: draft=%q files=%v", app.draft, app.pendingFiles)
	}
	if len(app.chat.entries) != 1 || app.chat.entries[0].turn == nil || app.chat.entries[0].turn.status != chat.Waiting ||
		len(app.chat.entries[0].turn.files) != 1 || app.chat.entries[0].turn.files[0] != "/tmp/ok.png" {
		t.Fatalf("应留下带附件的 Waiting 回合卡: %+v", app.chat.entries)
	}
	if app.submitting {
		t.Error("完成后 submitting 应复位")
	}
}

// 带附件后台提交期间切换会话：已成功提交的内容不得在旧会话里以「未发送草稿」残留。
func TestAttachmentSubmitAfterSessionSwitchClearsOldDraft(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessions = []backend.SessionMeta{
		{ID: "s-old", WorkspaceID: "ws-1", WorkDir: "/work/default"},
		{ID: "s-new", WorkspaceID: "ws-1", WorkDir: "/work/default"},
	}
	app.refreshSessions()
	app.openSessionByID("s-old")
	app.draft = "看图"
	app.pendingFiles = []string{"/tmp/a.png"}
	tr := app.appendTurn("看图", chat.Waiting)

	// 模拟后台读图期间用户切到新会话：旧草稿被暂存进 drafts["s-old"]。
	app.openSessionByID("s-new")
	if app.draft != "" || len(app.pendingFiles) != 0 {
		t.Fatalf("切到新会话后输入区应清空: draft=%q files=%v", app.draft, app.pendingFiles)
	}
	app.submitting = true
	app.finishAttachmentSubmit("s-old", "看图", []string{"/tmp/a.png"}, tr, nil)
	if app.submitting {
		t.Error("完成后 submitting 应复位")
	}
	if _, ok := app.session.drafts["s-old"]; ok {
		t.Fatalf("已成功提交的旧会话草稿不应残留: %+v", app.session.drafts)
	}

	// 切回旧会话：不应恢复出已发送的文字与附件。
	app.openSessionByID("s-old")
	if app.draft != "" || len(app.pendingFiles) != 0 {
		t.Errorf("切回旧会话不应恢复已发送草稿: draft=%q files=%v", app.draft, app.pendingFiles)
	}
}

// 带附件提交仍在后台读图时再次发送：不能误走「插入当前回合」拦截并报后端错误。
func TestSendWhileSubmittingDoesNotSteer(t *testing.T) {
	app, fake := newTestApp("chat")
	app.submitting = true
	app.appendTurn("上一条带图", chat.Waiting)
	app.draft = "再来一条"
	app.send()
	if len(fake.steerCalls) != 0 || len(fake.submitted) != 0 {
		t.Errorf("读图期间不应调用 Steer/Submit: steer=%v submitted=%v", fake.steerCalls, fake.submitted)
	}
	if app.draft != "再来一条" || app.notice.noticeOK {
		t.Errorf("应保留草稿并提示稍候: draft=%q notice=%q ok=%v", app.draft, app.notice.notice, app.notice.noticeOK)
	}
}
