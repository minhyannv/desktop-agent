package frontend

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components/chat"

	"desktop-agent/backend"
)

// fakeBackend 是 Backend 端口的测试替身：记录关键调用，未覆盖的方法返回零值或固定值。
type fakeBackend struct {
	submitted     []string
	steerCalls    []string
	steerErr      error
	pausedJobs    map[string]bool // PauseCronJob 调用记录（jobID → paused）
	sessionID     string          // 后端当前会话 ID（会话同步测试用）
	history       []backend.TurnSummary
	lastAssistant string
	cfg           backend.ConfigInfo
	cfgReadOnly   bool // 模拟写盘失败
	recent        []string
	switchCalls   []string
	switchErr     error
	jobs          []backend.CronJob
	cronRunsCalls int
	todos         []backend.Todo
	createdSpec   backend.JobSpec
	updatedSpec   backend.JobSpec
	updatedJob    backend.CronJob           // UpdateCronJob 最近一次调用快照
	submitBusy    bool                      // true = 模拟引擎忙（Submit 返回 false）
	smtpSet       []backend.SMTPConfig      // SetSMTP 调用记录
	smtpTestErr   error                     // TestSMTP 返回值（模拟发送失败）
	smtpTestCalls int                       // TestSMTP 调用次数
	webSearchSet  []backend.WebSearchConfig // SetWebSearch 调用记录
	timezoneSet   []string                  // SetTimezone 调用记录
	userInstrSet  []string                  // SetUserInstructions 调用记录

	tools          []backend.ToolInfo       // 内置工具快照（开关指针稳定性测试用）
	saveModelsErr  error                    // SaveModels 固定错误（写盘失败测试用）
	existingSkills map[string]backend.Skill // GetSkill 背景数据（技能改名测试用）
	skillCalls     []string                 // WriteSkill/DeleteSkill 调用顺序
	writeSkillErr  error                    // WriteSkill 固定错误

	perm      backend.PermissionSettings // 工具审批配置快照
	permCalls [][2]string                // SetPermissionMode 调用记录（target, mode）
	permErr   error                      // SetPermissionMode 固定错误（写盘失败测试用）

	mcpConfigs      map[string]backend.MCPServerConfig // GetMCPServerConfig 背景数据
	mcpSaves        []fakeMCPSave                      // AddMCPServer 调用记录
	mcpDisconnected []string                           // DisconnectMCPServer 调用记录
}

// fakeMCPSave 记录一次 AddMCPServer 调用（编辑测试断言用）。
type fakeMCPSave struct {
	name string
	cfg  backend.MCPServerConfig
}

// cronJobFromSpec 把 JobSpec 映射为 fakeBackend 返回的 CronJob 快照。
func cronJobFromSpec(id string, spec backend.JobSpec) backend.CronJob {
	return backend.CronJob{
		ID:     id,
		Kind:   spec.Kind,
		Cron:   spec.Cron,
		OnceAt: spec.OnceAt,
		Prompt: spec.Prompt,
		State:  backend.CronStateActive,
	}
}

func (f *fakeBackend) Submit(input string) bool {
	if f.submitBusy {
		return false
	}
	f.submitted = append(f.submitted, input)
	return true
}
func (f *fakeBackend) Steer(input string) error {
	f.steerCalls = append(f.steerCalls, input)
	return f.steerErr
}
func (f *fakeBackend) LastAssistantText() string           { return f.lastAssistant }
func (f *fakeBackend) ContextUsage() backend.ContextUsage  { return backend.ContextUsage{} }
func (f *fakeBackend) ListSessions() []backend.SessionMeta { return nil }
func (f *fakeBackend) SessionID() string                   { return f.sessionID }
func (f *fakeBackend) NewSession() string                  { return "" }
func (fake *fakeBackend) SwitchSession(id string) bool     { return true }
func (fake *fakeBackend) DeleteSession(id string) bool     { return true }
func (f *fakeBackend) HistoryTurns() []backend.TurnSummary { return f.history }
func (f *fakeBackend) ListTodos() []backend.Todo           { return f.todos }
func (f *fakeBackend) ListTools() []backend.ToolInfo       { return f.tools }
func (f *fakeBackend) ListCronJobs() []backend.CronJob     { return f.jobs }
func (f *fakeBackend) CreateCronJob(spec backend.JobSpec) (backend.CronJob, error) {
	f.createdSpec = spec
	return cronJobFromSpec("new-job", spec), nil
}
func (f *fakeBackend) UpdateCronJob(id string, spec backend.JobSpec) error {
	f.updatedSpec = spec
	f.updatedJob = cronJobFromSpec(id, spec)
	return nil
}
func (f *fakeBackend) DeleteCronJob(id string) bool { return true }
func (f *fakeBackend) CronRuns(jobID string) []backend.CronRunRecord {
	f.cronRunsCalls++
	return nil
}
func (f *fakeBackend) RunCronNow(jobID string) bool { return true }
func (f *fakeBackend) CronRunning() map[string]bool { return nil }
func (f *fakeBackend) PauseCronJob(id string, paused bool) bool {
	f.pausedJobs[id] = paused
	return true
}
func (f *fakeBackend) CancelCronRun(jobID string) bool { return true }
func (f *fakeBackend) ListMCPServers() []backend.MCPServerStatus {
	return nil
}
func (f *fakeBackend) ListSkills() []backend.SkillEntry    { return nil }
func (f *fakeBackend) ListMemories() []backend.MemoryEntry { return nil }
func (f *fakeBackend) GetMemory(title string) (backend.MemoryEntry, bool) {
	return backend.MemoryEntry{}, false
}
func (f *fakeBackend) WriteMemory(title, body string) error          { return nil }
func (f *fakeBackend) DeleteMemory(title string) error               { return nil }
func (f *fakeBackend) SetOnEvent(fn func(backend.AgentEvent))        {}
func (f *fakeBackend) SetPermissionAsker(fn backend.PermissionAsker) {}
func (f *fakeBackend) SetUserAsker(fn backend.UserAsker)             {}
func (f *fakeBackend) Config() backend.ConfigInfo                    { return f.cfg }
func (f *fakeBackend) RecentWorkspaces() []string {
	return append([]string(nil), f.recent...)
}
func (f *fakeBackend) SwitchWorkspace(dir string) error {
	f.switchCalls = append(f.switchCalls, dir)
	if f.switchErr != nil {
		return f.switchErr
	}
	old := f.cfg.WorkDir
	f.cfg.WorkDir = dir
	if old != "" && old != dir {
		recent := []string{old}
		for _, d := range f.recent {
			if d != dir && d != old {
				recent = append(recent, d)
			}
		}
		f.recent = recent
	}
	return nil
}
func (f *fakeBackend) ExportLogs() string { return "logs.zip" }

// 配置 setter 与真实 config 语义一致：整体替换、校验名称唯一性、active 必须在列表内；
// cfgReadOnly 模拟落盘失败：内存不变并返回 error。
func (f *fakeBackend) SetActiveModel(name string) error {
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	for _, m := range f.cfg.Models {
		if m.Name == name {
			f.cfg.ActiveModel = name
			return nil
		}
	}
	return errors.New("模型不在配置列表中")
}
func (f *fakeBackend) SaveModels(models []backend.ModelEntry, active string) error {
	if f.saveModelsErr != nil {
		return f.saveModelsErr
	}
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	if len(models) == 0 {
		return errors.New("至少保留一个模型")
	}
	seen := make(map[string]bool, len(models))
	for _, m := range models {
		if m.Name == "" || seen[m.Name] {
			return errors.New("模型名称为空或重复")
		}
		if strings.TrimSpace(m.BaseURL) == "" {
			return errors.New("模型 " + m.Name + " 缺少 API 地址")
		}
		if strings.TrimSpace(m.APIKey) == "" {
			return errors.New("模型 " + m.Name + " 缺少 API Key")
		}
		seen[m.Name] = true
	}
	if !seen[active] {
		return errors.New("当前模型不在列表中")
	}
	f.cfg.Models = append([]backend.ModelEntry(nil), models...)
	f.cfg.ActiveModel = active
	return nil
}
func (f *fakeBackend) SetSMTP(cfg backend.SMTPConfig) error {
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	f.smtpSet = append(f.smtpSet, cfg)
	f.cfg.SMTP = cfg
	return nil
}
func (f *fakeBackend) TestSMTP(cfg backend.SMTPConfig, to string) error {
	f.smtpTestCalls++
	return f.smtpTestErr
}
func (f *fakeBackend) SetWebSearch(cfg backend.WebSearchConfig) error {
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	f.webSearchSet = append(f.webSearchSet, cfg)
	f.cfg.WebSearch = cfg
	return nil
}
func (f *fakeBackend) SetTimezone(name string) error {
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	f.timezoneSet = append(f.timezoneSet, name)
	f.cfg.Timezone = name
	return nil
}
func (f *fakeBackend) SetUserInstructions(content string) error {
	if f.cfgReadOnly {
		return errors.New("写盘失败：配置文件只读")
	}
	f.userInstrSet = append(f.userInstrSet, content)
	f.cfg.UserInstructions = content
	f.cfg.UserInstructionsError = ""
	return nil
}
func (f *fakeBackend) Cancel()                                        {}
func (f *fakeBackend) SetToolEnabled(name string, enabled bool) error { return nil }
func (f *fakeBackend) Permissions() backend.PermissionSettings        { return f.perm }
func (f *fakeBackend) SetPermissionMode(target, mode string) error {
	if f.permErr != nil {
		return f.permErr
	}
	f.permCalls = append(f.permCalls, [2]string{target, mode})
	if f.perm.Tools == nil {
		f.perm.Tools = map[string]string{}
	}
	switch target {
	case backend.PermissionTargetDefault:
		f.perm.Default = mode
	case backend.PermissionTargetOutsideWorkspace:
		f.perm.OutsideWorkspace = mode
	default:
		if mode == "" {
			delete(f.perm.Tools, target)
		} else {
			f.perm.Tools[target] = mode
		}
	}
	return nil
}
func (f *fakeBackend) SetSkillEnabled(name string, enabled bool) error     { return nil }
func (f *fakeBackend) SetSensitiveWordEnabled(enabled bool) error          { return nil }
func (f *fakeBackend) SetMCPServerEnabled(name string, enabled bool) error { return nil }
func (f *fakeBackend) SetMCPToolEnabled(server, tool string, enabled bool) error {
	return nil
}
func (f *fakeBackend) GetSkill(name string) (backend.Skill, bool) {
	s, ok := f.existingSkills[name]
	return s, ok
}
func (f *fakeBackend) WriteSkill(srcName, content string) error {
	fm, err := backend.ParseSkillMD([]byte(content))
	if err != nil {
		return err
	}
	name := fm.Name
	if _, exists := f.existingSkills[name]; exists && srcName != name {
		return fmt.Errorf("已存在同名技能：%s", name)
	}
	f.skillCalls = append(f.skillCalls, "write:"+name)
	if f.writeSkillErr != nil {
		return f.writeSkillErr
	}
	if f.existingSkills == nil {
		f.existingSkills = map[string]backend.Skill{}
	}
	f.existingSkills[name] = backend.Skill{}
	// 与真实后端一致：编辑改名时写新目录成功后删旧目录。
	if srcName != "" && srcName != name {
		f.skillCalls = append(f.skillCalls, "delete:"+srcName)
		delete(f.existingSkills, srcName)
	}
	return nil
}
func (f *fakeBackend) ImportSkillZip(zipPath string) (string, error) {
	return "", nil
}
func (f *fakeBackend) DeleteSkill(name string) error {
	f.skillCalls = append(f.skillCalls, "delete:"+name)
	delete(f.existingSkills, name)
	return nil
}
func (f *fakeBackend) ConnectMCPServer(name string) string { return "" }
func (f *fakeBackend) DisconnectMCPServer(name string) {
	f.mcpDisconnected = append(f.mcpDisconnected, name)
}
func (f *fakeBackend) GetMCPServerConfig(name string) (backend.MCPServerConfig, bool) {
	cfg, ok := f.mcpConfigs[name]
	return cfg, ok
}
func (f *fakeBackend) AddMCPServer(name, transport, url, command string, args, env []string, headers map[string]string) error {
	cfg := backend.MCPServerConfig{
		Transport: transport,
		URL:       url,
		Command:   command,
		Args:      append([]string(nil), args...),
		Env:       append([]string(nil), env...),
		Headers:   headers,
	}
	if f.mcpConfigs == nil {
		f.mcpConfigs = map[string]backend.MCPServerConfig{}
	}
	if old, ok := f.mcpConfigs[name]; ok {
		cfg.Enabled = old.Enabled
	} else {
		cfg.Enabled = true
	}
	f.mcpConfigs[name] = cfg
	f.mcpSaves = append(f.mcpSaves, fakeMCPSave{name: name, cfg: cfg})
	return nil
}
func (f *fakeBackend) RemoveMCPServer(name string) error { return nil }

// newTestApp 构造测试用 chatApp：状态初始化统一走 newChatApp
// （与生产 Run 同一构造路径，保证「全部 map 已初始化」的防御只此一处）。
func newTestApp(nav string) (*chatApp, *fakeBackend) {
	fake := &fakeBackend{
		pausedJobs: map[string]bool{},
		cfg: backend.ConfigInfo{
			Models:      []backend.ModelEntry{{Name: "m1"}},
			ActiveModel: "m1",
		},
	}
	app := newChatApp(fake)
	app.nav = nav
	app.navForPoll.Store(nav)
	app.model.models = fake.cfg.Models
	app.model.activeModel = fake.cfg.ActiveModel
	app.workspace.current = fake.cfg.WorkDir
	app.workspace.recent = append([]string(nil), fake.recent...)
	return app, fake
}

// 发送按钮必须是可点击的真实按钮：点击后提交输入、清空草稿并追加 Waiting 回合。
func TestComposerSendButtonSubmits(t *testing.T) {
	app, fake := newTestApp("chat")
	app.draft = "你好"
	tt := ui.NewTester(app.view, 800, 600)
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("点击发送按钮: %v", err)
	}
	if len(fake.submitted) != 1 || fake.submitted[0] != "你好" {
		t.Fatalf("提交内容 = %v, want [你好]", fake.submitted)
	}
	if app.draft != "" {
		t.Errorf("草稿 = %q, want 空", app.draft)
	}
	if len(app.entries) != 1 || app.entries[0].turn == nil {
		t.Fatalf("对话流 = %+v, want 1 个回合", app.entries)
	}
	tr := app.entries[0].turn
	if tr.prompt != "你好" || tr.status != chat.Waiting || !app.runningNow() {
		t.Errorf("回合状态 = prompt %q status %v running %v", tr.prompt, tr.status, app.runningNow())
	}
}

// 欢迎页建议按钮点击即发送：提交建议文案。
func TestWelcomeChipSends(t *testing.T) {
	app, fake := newTestApp("chat")
	tt := ui.NewTester(app.view, 800, 600)
	want := suggestions[0]
	if err := tt.Click(want); err != nil {
		t.Fatalf("点击建议按钮 %q: %v", want, err)
	}
	if len(fake.submitted) != 1 || fake.submitted[0] != want {
		t.Fatalf("提交内容 = %v, want [%s]", fake.submitted, want)
	}
}

// cron 事件不进对话流：EventCronFire/End 不追加任何对话流条目
// （运行结果只在定时任务面板展示）。
func TestCronEventsNotInConversation(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronFire, Tool: "job-1", Text: "检查项目进度"})
	app.handleEvent(backend.AgentEvent{
		Kind: backend.EventCronEnd, Tool: "job-1", Status: "completed", Text: "项目进度正常",
	})

	if len(app.entries) != 0 {
		t.Fatalf("对话流 = %d 项, want 0（cron 事件不进对话流）", len(app.entries))
	}
}

// 主对话回合运行中插入系统行后，liveTurn 倒序遍历仍能找到主对话回合，
// 后续工具事件不丢失归属。
func TestLiveTurnSkipsSystemEntries(t *testing.T) {
	app, _ := newTestApp("chat")
	app.entries = append(app.entries, convEntry{turn: &turnRecord{
		id: "turn-1", prompt: "查一下", status: chat.Running,
	}})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCompactStart})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "read_file", Detail: "读取结果"})

	main := app.entries[0].turn
	if len(main.tools) != 1 {
		t.Fatalf("主回合工具卡 = %d, want 1（跨过系统行后仍归属主回合）", len(main.tools))
	}
}

// 工具事件归属当前回合：ToolStart 追加 Running 活动卡，
// ToolEnd 倒序匹配同名 Running 调用并置 Completed。
func TestToolEventsUpdateLiveTurn(t *testing.T) {
	app, _ := newTestApp("chat")
	app.entries = append(app.entries, convEntry{turn: &turnRecord{
		id: "turn-1", prompt: "查一下", status: chat.Running,
	}})
	// fake 事件字段与后端 emit 对齐：ToolStart 参数在 Detail，ToolEnd 输出在 Text。
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "list_files", Detail: "列出文件"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "read_file", Detail: "读取 README"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "read_file", Detail: "读取 main.go"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "read_file", Text: "ok"})

	tr := app.entries[0].turn
	if len(tr.tools) != 3 {
		t.Fatalf("活动卡数量 = %d, want 3", len(tr.tools))
	}
	if tr.tools[0].status != chat.Running {
		t.Errorf("list_files 状态 = %v, want Running", tr.tools[0].status)
	}
	if tr.tools[1].status != chat.Running {
		t.Errorf("第一次 read_file 状态 = %v, want Running（倒序匹配应命中最后一次）", tr.tools[1].status)
	}
	if tr.tools[2].status != chat.Completed || tr.tools[2].output != "ok" {
		t.Errorf("第二次 read_file = %v %q, want Completed ok", tr.tools[2].status, tr.tools[2].output)
	}
}

// 无前置卡片的回合：EventTurnStart 找不到 liveTurn 时按事件输入创建回合卡，
// 后续工具事件归属该卡片。
func TestTurnStartCreatesCard(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnStart, Text: "继续上次的任务"})

	if len(app.entries) != 1 || app.entries[0].turn == nil {
		t.Fatalf("对话流 = %d 项，want 回合卡片", len(app.entries))
	}
	tr := app.entries[0].turn
	if tr.prompt != "继续上次的任务" || tr.status != chat.Running || !app.runningNow() {
		t.Errorf("回合卡 = %q %v running=%v", tr.prompt, tr.status, app.runningNow())
	}

	// 工具事件应归属补建的卡片。
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "read_file", Detail: "读取结果"})
	if len(tr.tools) != 1 || tr.tools[0].action != "read_file" {
		t.Fatalf("工具卡 = %+v, want 归属补建回合", tr.tools)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "read_file", Text: "done"})
	if tr.tools[0].status != chat.Completed || tr.tools[0].output != "done" {
		t.Errorf("工具完成 = %v %q, want Completed done", tr.tools[0].status, tr.tools[0].output)
	}
}

// 流式增量：同一 StreamID 连续追加；换 ID（失败重试/新轮）丢弃半截文本；
// Commit 把全文并入 final 并清空预览。
func TestStreamingDeltaAndCommit(t *testing.T) {
	app, _ := newTestApp("chat")
	app.appendTurn("问题", chat.Waiting)
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextDelta, StreamID: "s1", Text: "你好"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextDelta, StreamID: "s1", Text: "，世界"})
	tr := app.entries[0].turn
	if tr.stream != "你好，世界" {
		t.Fatalf("流式预览 = %q, want 你好，世界", tr.stream)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextDelta, StreamID: "s2", Text: "重试"})
	if tr.stream != "重试" {
		t.Errorf("换 StreamID 后预览 = %q, want 重试（失败轮半截文本应丢弃）", tr.stream)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTextCommit, StreamID: "s2", Text: "最终回复"})
	if tr.final != "最终回复" || tr.stream != "" {
		t.Errorf("定稿 = final %q preview %q", tr.final, tr.stream)
	}
}

// 用户主动停止是中性状态：不是红色失败，且 TurnEnd 仍能正常收尾。
// 同时验证取消回合不会借用上一回合的助手文本。
func TestCancelIsNotFailure(t *testing.T) {
	app, fake := newTestApp("chat")
	app.appendTurn("问题", chat.Waiting)
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnStart, Text: "问题"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnCancel, Text: "回合已被用户中断"})
	tr := app.entries[0].turn
	if tr.status != chat.Cancelled || tr.errText != "" || tr.stopNote == "" {
		t.Fatalf("取消状态 = %v err=%q note=%q", tr.status, tr.errText, tr.stopNote)
	}
	fake.lastAssistant = "上一回合的回复"
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	if app.runningNow() || tr.status != chat.Cancelled || tr.final != "" {
		t.Errorf("收尾后 running=%v status=%v final=%q", app.runningNow(), tr.status, tr.final)
	}
	if app.currentTurn != nil {
		t.Error("回合结束后应清空活跃引用")
	}
}

// LLM 客户端把用户停止包装成 "context canceled" 错误上报时，
// 前端应渲染为中性取消（带中断提示），而不是红色失败。
func TestCancelErrorRendersAsCancelled(t *testing.T) {
	app, fake := newTestApp("chat")
	app.appendTurn("问题", chat.Waiting)
	app.handleEvent(backend.AgentEvent{Kind: backend.EventError, Text: "abort: context canceled"})
	tr := app.entries[0].turn
	if tr.status != chat.Cancelled {
		t.Fatalf("context canceled 应渲染为取消，status = %v", tr.status)
	}
	if tr.errText != "" || tr.stopNote == "" {
		t.Errorf("取消不应带错误文本：err=%q note=%q", tr.errText, tr.stopNote)
	}
	fake.lastAssistant = "上一回合的回复"
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	if tr.final != "" || app.runningNow() {
		t.Errorf("收尾异常：final=%q running=%v", tr.final, app.runningNow())
	}
}

// 中途报错后仍持有回合引用，TurnEnd 可以正常收尾。
func TestTurnEndAfterErrorFinalizes(t *testing.T) {
	app, fake := newTestApp("chat")
	app.appendTurn("问题", chat.Waiting)
	fake.lastAssistant = "上一回合的回复"
	app.handleEvent(backend.AgentEvent{Kind: backend.EventError, Text: "LLM 错误"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	tr := app.entries[0].turn
	if tr.status != chat.Failed || tr.errText != "LLM 错误" {
		t.Errorf("失败回合 = %v %q", tr.status, tr.errText)
	}
	if tr.final != "" {
		t.Errorf("失败回合不应借用上一回合回复，final=%q", tr.final)
	}
	if app.currentTurn != nil || app.runningNow() {
		t.Error("回合结束后应清空引用与运行态")
	}
}

// 历史恢复保留 Result/Error：失败与取消按原状态还原。
func TestRestoreHistoryPreservesResult(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{
		{Prompt: "成功", Final: "ok", Result: "done"},
		{Prompt: "失败", Result: "error", Error: "超时"},
		{Prompt: "停止", Result: "cancelled"},
	}
	app.restoreHistory()
	if len(app.entries) != 3 {
		t.Fatalf("恢复条目 = %d, want 3", len(app.entries))
	}
	if app.entries[0].turn.status != chat.Completed {
		t.Errorf("done 回合状态 = %v", app.entries[0].turn.status)
	}
	failed := app.entries[1].turn
	if failed.status != chat.Failed || failed.errText != "超时" {
		t.Errorf("error 回合 = %v %q", failed.status, failed.errText)
	}
	if app.entries[2].turn.status != chat.Cancelled || app.entries[2].turn.stopNote == "" {
		t.Errorf("cancelled 回合 = %+v", app.entries[2].turn)
	}
	if app.currentTurn != nil {
		t.Error("恢复历史不应留下活跃回合引用")
	}
}

// 后端切换会话后前端跟随，并按新会话重建对话流。
func TestSessionSyncFollowsBackend(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.sessionID = "s1"
	app.syncSessionID(fake.SessionID())
	if app.session.sessionID != "s1" {
		t.Fatalf("sessionID = %q, want s1", app.session.sessionID)
	}
	app.appendTurn("旧会话消息", chat.Completed)
	fake.sessionID = "s2"
	app.syncSessionID(fake.SessionID())
	if app.session.sessionID != "s2" {
		t.Errorf("sessionID = %q, want s2", app.session.sessionID)
	}
	if len(app.entries) != 0 {
		t.Errorf("切换会话后应重建对话流，仍有 %d 条旧记录", len(app.entries))
	}
}

// 危险操作确认：取消不执行、确认执行一次、重复结算为空操作。
func TestConfirmResolution(t *testing.T) {
	app, _ := newTestApp("chat")
	ran := 0
	app.askConfirm("删除", "不可撤销", "删除", func() { ran++ })
	app.resolveConfirm(false)
	if ran != 0 || app.confirm.pending != nil || app.confirm.open {
		t.Fatalf("取消后 ran=%d pending=%v open=%v", ran, app.confirm.pending, app.confirm.open)
	}
	app.askConfirm("删除", "不可撤销", "删除", func() { ran++ })
	app.resolveConfirm(true)
	app.resolveConfirm(true)
	if ran != 1 {
		t.Errorf("确认应只执行一次回调，ran=%d", ran)
	}
}

// 设置保存有回执：模型列表提交成功，选择器即时同步；写盘失败时明确报失败。
func TestSaveConfigReportsResult(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:      []backend.ModelEntry{{Name: "old", BaseURL: "https://old", APIKey: "sk-old"}},
		ActiveModel: "old",
	}
	app.initCfgDraft(fake.cfg)
	app.settings.draft = cfgDraft{
		models: []modelDraftRow{
			{name: "new", baseURL: "https://new", apiKey: "sk-new", current: true},
			{name: "second", baseURL: "https://alt", apiKey: "sk-alt"},
		},
	}
	app.saveConfig()
	if !app.settings.statusOK || app.settings.status == "" {
		t.Errorf("成功保存应有正向回执，status=%q ok=%v", app.settings.status, app.settings.statusOK)
	}
	if len(fake.cfg.Models) != 2 || fake.cfg.Models[0].Name != "new" ||
		fake.cfg.Models[0].BaseURL != "https://new" || fake.cfg.Models[0].APIKey != "sk-new" ||
		fake.cfg.ActiveModel != "new" {
		t.Errorf("配置未生效 = %+v", fake.cfg)
	}
	// 保存后只重建「模型」面板草稿，loaded 保持 true，其它面板未保存的编辑保留。
	if !app.settings.loaded {
		t.Error("保存后应保持其它面板草稿，不做全量重建")
	}
	if len(app.settings.draft.models) != 2 || app.settings.draft.models[0].name != "new" {
		t.Errorf("模型面板应按落盘值回显: %+v", app.settings.draft.models)
	}
	if app.model.activeModel != "new" || len(app.model.models) != 2 {
		t.Errorf("保存后选择器应即时同步，models=%+v active=%q", app.model.models, app.model.activeModel)
	}

	// 模拟写盘失败：内存不变并明确报失败。
	fake.cfgReadOnly = true
	app.settings.loaded = true
	app.settings.draft = cfgDraft{
		models: []modelDraftRow{{name: "another", baseURL: "https://another", apiKey: "sk-a", current: true}},
	}
	app.saveConfig()
	if app.settings.statusOK || app.settings.status == "" {
		t.Errorf("写盘未生效应报失败，status=%q ok=%v", app.settings.status, app.settings.statusOK)
	}
	if fake.cfg.Models[0].Name != "new" {
		t.Errorf("写盘失败不应改动已保存配置，= %+v", fake.cfg.Models)
	}
}

// 非法模型草稿必须在本地拦下，后端不被调用。
func TestSaveConfigRejectsInvalidModels(t *testing.T) {
	app, fake := newTestApp("settings")
	app.initCfgDraft(fake.cfg)
	for _, rows := range [][]modelDraftRow{
		{},                            // 空列表
		{{name: "  ", current: true}}, // 空名称
		{{name: "dup", current: true}, {name: "dup"}},           // 重名
		{{name: "a"}, {name: "b"}},                              // 未指定当前
		{{name: "no-addr", current: true}},                      // 缺 API 地址
		{{name: "no-key", baseURL: "https://x", current: true}}, // 缺 API Key
	} {
		app.settings.draft = cfgDraft{models: rows}
		app.saveConfig()
		if app.settings.statusOK {
			t.Errorf("非法草稿应报失败：%+v", rows)
		}
	}
	if got := fake.cfg.Models; len(got) != 1 || got[0].Name != "m1" {
		t.Errorf("校验失败不应写入后端配置，= %+v", got)
	}
}

// 模型写盘固定失败时立即报失败，不产生「成功」回执。
func TestSaveConfigEarlyReturnOnModelError(t *testing.T) {
	app, fake := newTestApp("settings")
	app.initCfgDraft(fake.cfg)
	fake.saveModelsErr = errors.New("磁盘已满")
	app.settings.draft = cfgDraft{
		models: []modelDraftRow{{name: "new", baseURL: "https://new", apiKey: "sk-new", current: true}},
	}
	app.saveConfig()
	if app.settings.statusOK {
		t.Error("模型写盘失败应报失败")
	}
	if got := fake.cfg.Models; len(got) != 1 || got[0].Name != "m1" {
		t.Errorf("写盘失败不应改动现有配置，= %+v", got)
	}
}

// 模型草稿增删与「当前」标记：删掉当前行后应自动把标记移到第一行。
func TestModelDraftEditing(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.Models = []backend.ModelEntry{{Name: "a"}, {Name: "b"}}
	fake.cfg.ActiveModel = "b"
	app.initCfgDraft(fake.cfg)
	if got := app.currentDraftName(); got != "b" {
		t.Fatalf("初始化应选中 b，got %q", got)
	}
	app.addModelRow()
	app.settings.draft.models[2].name = "c"
	app.setCurrentRow(2)
	if got := app.currentDraftName(); got != "c" {
		t.Errorf("设为当前后应选中 c，got %q", got)
	}
	app.removeModelRow(2)
	if got := app.currentDraftName(); got != "a" {
		t.Errorf("删掉当前行后应回退到第一行，got %q", got)
	}
	if len(app.settings.draft.models) != 2 {
		t.Errorf("删除后行数 = %d", len(app.settings.draft.models))
	}
}

// 运行历史只在定时任务页（或有运行中的任务）拉取，其余页面不产生 N 次文件读。
func TestCronRunsFetchedOnlyWhenNeeded(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.jobs = []backend.CronJob{{ID: "j1"}}
	if sn := app.fetchStateSnapshots("chat"); sn.cronRuns != nil {
		t.Error("对话页不应拉取运行历史")
	}
	if fake.cronRunsCalls != 0 {
		t.Errorf("对话页 CronRuns 调用 = %d, want 0", fake.cronRunsCalls)
	}
	_ = app.fetchStateSnapshots("cron")
	if fake.cronRunsCalls != 1 {
		t.Errorf("定时任务页 CronRuns 调用 = %d, want 1", fake.cronRunsCalls)
	}
}

// 工具卡不会永久停在「运行中」：ToolEnd 带结果状态（权限拒绝/解析失败≠完成），
// TurnEnd 对后端漏发的事件做兜底收敛，工具卡保留 Status。
func TestToolEndStatusAndTurnEndFallback(t *testing.T) {
	app, _ := newTestApp("chat")
	tr := app.appendTurn("问题", chat.Running)
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "bash", Detail: "rm -rf"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "bash", Status: "denied", Text: "权限被拒绝"})
	if tr.tools[0].status != chat.Failed || tr.tools[0].output != "权限被拒绝" {
		t.Fatalf("拒绝的工具卡 = %v %q, want Failed", tr.tools[0].status, tr.tools[0].output)
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolStart, Tool: "read_file", Detail: "main.go"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventTurnEnd})
	if tr.tools[1].status != chat.Cancelled {
		t.Errorf("漏发 ToolEnd 的工具卡 = %v, want Cancelled", tr.tools[1].status)
	}
}

// todo_write 一完成就刷新待办条，不等 2 秒轮询。
func TestTodoRefreshesOnToolEnd(t *testing.T) {
	app, fake := newTestApp("chat")
	app.appendTurn("问题", chat.Running)
	fake.todos = []backend.Todo{{Content: "整理代码", Status: "completed"}}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventToolEnd, Tool: "todo_write",
		Status: "completed", Text: "Updated 1 tasks"})
	if len(app.snapshots.todos) != 1 || app.snapshots.todos[0].Status != "completed" {
		t.Fatalf("待办未即时刷新 = %+v", app.snapshots.todos)
	}
}

// cron 触发/结束事件即时更新运行态，使快任务可见。
// 运行历史与运行次数经统一快照通道后台刷新（窗口未就绪时静默跳过），
// 事件处理器只做纯内存更新 + 触发补拉，不在 UI 线程读磁盘。
func TestCronEventsUpdateStateImmediately(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronFire, Tool: "j1", Text: "检查"})
	if !app.cron.running["j1"] {
		t.Fatal("触发事件应即时置运行态")
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronEnd, Tool: "j1",
		Status: "failed", Text: "超时", Detail: "耗时 10s"})
	if app.cron.running["j1"] {
		t.Error("结束事件应即时清运行态")
	}
}

// 事件先于在途快照到达时，旧快照不得把刚结束的任务写回「运行中」；
// 新快照则要与尚未结束的乐观态合并。
func TestCronSnapshotDoesNotUndoRunningEvents(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronFire, Tool: "j1", Text: "开始"})
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronEnd, Tool: "j1",
		Status: backend.CronStatusCompleted, Text: "完成"})
	seqAtEnd := app.snapshotSeq.Load()

	// 在途旧快照（序号不晚于结束事件）携带 stale 的 running=true。
	app.applyStateSnapshots(stateSnapshots{
		seq:         seqAtEnd,
		cronRunning: map[string]bool{"j1": true},
	})
	if app.cron.running["j1"] {
		t.Error("旧快照不应把已结束任务写回运行中")
	}

	// 新快照可覆盖，但必须保留尚未收到 end 的乐观态。
	app.cron.pending["j2"] = true
	app.applyStateSnapshots(stateSnapshots{
		seq:         seqAtEnd + 1,
		cronRunning: map[string]bool{"j1": false},
	})
	if !app.cron.running["j2"] {
		t.Error("新快照应合并未结算的乐观运行态")
	}
}

// cron 结束事件不进对话流：完成通知走邮件。
func TestCronEndNeverAddsSystemLine(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCronEnd, Tool: "j1",
		Status: "completed", Text: "项目进度正常", Detail: "耗时 3s"})
	if len(app.entries) != 0 {
		t.Fatalf("cron_end 不应进对话流（通知走邮件），entries = %d", len(app.entries))
	}
}

// 压缩事件即时更新 UI 状态，不依赖 2 秒轮询。
func TestCompactImmediate(t *testing.T) {
	app, _ := newTestApp("chat")
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCompactStart})
	if !app.compactingNow {
		t.Error("压缩开始应即时置位")
	}
	app.handleEvent(backend.AgentEvent{Kind: backend.EventCompactEnd})
	if app.compactingNow {
		t.Error("压缩结束应即时清位")
	}
}

// 输入框左下角选择器切换模型：写盘、即时同步、正向回执；未知模型给出失败提示。
func TestSelectModel(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1"}, {Name: "m2"}}
	app.syncConfigNow()
	app.selectModel("m2")
	if fake.cfg.ActiveModel != "m2" || app.model.activeModel != "m2" {
		t.Errorf("切换未生效：backend=%q ui=%q", fake.cfg.ActiveModel, app.model.activeModel)
	}
	if !app.notice.noticeOK || app.notice.notice == "" {
		t.Errorf("成功切换应有正向回执，notice=%q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
	app.selectModel("nope")
	if fake.cfg.ActiveModel != "m2" || app.model.activeModel != "m2" {
		t.Errorf("非法切换不应改动选中项：backend=%q ui=%q", fake.cfg.ActiveModel, app.model.activeModel)
	}
	if app.notice.noticeOK {
		t.Error("非法切换应给出警示回执")
	}
}

// 轮询快照同步模型列表与选中项：设置页改动后对话页选择器也能跟上。
func TestSnapshotsSyncModels(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = []backend.ModelEntry{{Name: "x"}, {Name: "y"}}
	fake.cfg.ActiveModel = "y"
	app.applyStateSnapshots(app.fetchStateSnapshots("chat"))
	if len(app.model.models) != 2 || app.model.activeModel != "y" {
		t.Errorf("快照未同步模型状态，models=%+v active=%q", app.model.models, app.model.activeModel)
	}
}

// 快照合并分支：未携带的项（nil）沿用缓存，activeModel 空串不覆盖当前选中。
func TestApplyStateSnapshotsMergeBranches(t *testing.T) {
	app, _ := newTestApp("cron")
	app.cron.runs = map[string][]backend.CronRunRecord{"j1": {{Status: "completed"}}}
	app.cron.running = map[string]bool{"j1": true}
	app.model.activeModel = "m1"
	app.applyStateSnapshots(stateSnapshots{seq: 1}) // cronRuns/cronRunning/activeModel 全零值
	if len(app.cron.runs["j1"]) != 1 {
		t.Error("nil cronRuns 应沿用运行历史缓存")
	}
	if !app.cron.running["j1"] {
		t.Error("nil cronRunning 应沿用运行态缓存")
	}
	if app.model.activeModel != "m1" {
		t.Errorf("空 activeModel 不应覆盖当前选中，got %q", app.model.activeModel)
	}
}

// 快照内容未变化时开关指针稳定：Switch 跨帧绑定同一 *bool，
// 每 2 秒重建指针会让开关状态与已提交值错位。
func TestTogglePointerStable(t *testing.T) {
	app, fake := newTestApp("tools")
	fake.tools = []backend.ToolInfo{{Name: "read_file", Enabled: true}}
	app.applyStateSnapshots(stateSnapshots{seq: 1, tools: fake.tools})
	p1 := app.toggles.toolOn.on["read_file"]
	app.applyStateSnapshots(stateSnapshots{seq: 2, tools: fake.tools}) // 相同内容的新快照
	if p2 := app.toggles.toolOn.on["read_file"]; p2 != p1 {
		t.Error("未变化的快照不应重建开关指针")
	}
}

// 输入区左下角确实渲染了模型选择器（Composer.Accessory 插槽）。
func TestComposerRendersModelPicker(t *testing.T) {
	app, _ := newTestApp("chat")
	tt := ui.NewTester(app.view, 900, 640)
	if !tt.HasText("模型：m1") {
		t.Errorf("输入区左下角应有模型选择器，texts=%v", tt.Texts())
	}
}

// 真实点击链路：展开选择器 → 选另一个模型 → 后端与 UI 同步切换。
func TestModelPickerClickSwitches(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1"}, {Name: "m2"}}
	app.syncConfigNow()
	tt := ui.NewTester(app.view, 900, 640)
	if err := tt.Click("模型：m1"); err != nil {
		t.Fatalf("点击模型选择器: %v, texts=%v", err, tt.Texts())
	}
	if !app.model.modelPicker.Open {
		t.Fatal("选择器未展开")
	}
	if err := tt.Click("m2"); err != nil {
		t.Fatalf("选择 m2: %v, texts=%v", err, tt.Texts())
	}
	if fake.cfg.ActiveModel != "m2" || app.model.activeModel != "m2" {
		t.Errorf("点击选择未生效：backend=%q ui=%q", fake.cfg.ActiveModel, app.model.activeModel)
	}
}

// 设置页渲染多模型列表，且「添加模型」按钮可用（不触碰切片遍历中的增删）。
func TestSettingsRendersModelList(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.cfg.Models = []backend.ModelEntry{{Name: "m1"}, {Name: "m2", BaseURL: "https://alt"}}
	fake.cfg.ActiveModel = "m1"
	app.openSettings() // 设置是模态弹窗：先打开，默认「常规」分类展示模型列表
	tt := ui.NewTester(app.view, 900, 640)
	if !tt.HasText("模型（2）") {
		t.Errorf("设置页应展示模型数量，texts=%v", tt.Texts())
	}
	if err := tt.Click("+ 添加模型"); err != nil {
		t.Fatalf("点击添加模型: %v, texts=%v", err, tt.Texts())
	}
	if len(app.settings.draft.models) != 3 {
		t.Errorf("添加模型后草稿行数 = %d", len(app.settings.draft.models))
	}
}

// 旧快照后到时不得覆盖新快照（切页补拉与定时轮询两个 goroutine 并发）。
func TestStaleSnapshotIgnored(t *testing.T) {
	app, _ := newTestApp("chat")
	app.applyStateSnapshots(stateSnapshots{seq: 5, todos: []backend.Todo{{Content: "new"}}})
	app.applyStateSnapshots(stateSnapshots{seq: 4, todos: []backend.Todo{{Content: "old"}}})
	if len(app.snapshots.todos) != 1 || app.snapshots.todos[0].Content != "new" {
		t.Errorf("旧快照覆盖了新值，todos = %+v", app.snapshots.todos)
	}
}

// 重启/切换会话后工具步骤、系统提示行与计划快照都要还原。
func TestRestoreHistoryRestoresContext(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.history = []backend.TurnSummary{{
		Prompt:  "问题",
		Final:   "答案",
		Result:  "done",
		Steps:   []backend.TurnStep{{Action: "read_file", Detail: "main.go", Output: "ok", Status: "completed"}},
		Notices: []string{"上下文已压缩"},
		Todos:   []backend.Todo{{Content: "整理代码", Status: "completed"}},
	}}
	app.restoreHistory()
	if len(app.entries) != 2 || app.entries[0].system != "上下文已压缩" || app.entries[1].turn == nil {
		t.Fatalf("恢复的对话流 = %+v", app.entries)
	}
	tr := app.entries[1].turn
	if len(tr.tools) != 1 || tr.tools[0].action != "read_file" || tr.tools[0].status != chat.Completed {
		t.Errorf("工具步骤未还原 = %+v", tr.tools)
	}
	if len(app.snapshots.todos) != 1 || app.snapshots.todos[0].Content != "整理代码" {
		t.Errorf("计划快照未还原 = %+v", app.snapshots.todos)
	}
}

// Submit 忙时不能静默吞掉输入。
func TestSubmitBusyShowsNotice(t *testing.T) {
	app, fake := newTestApp("chat")
	fake.submitBusy = true
	app.draft = "你好"
	app.send()
	if app.notice.notice == "" || len(fake.submitted) != 0 || app.draft != "你好" {
		t.Errorf("忙时反馈异常 notice=%q submitted=%v draft=%q", app.notice.notice, fake.submitted, app.draft)
	}
}

// cron 类型草稿转换为后端 JobSpec：周期性保留表达式，一次性解析绝对时刻。
func TestCronKindDraftConversion(t *testing.T) {
	d := cronKindDraft{kind: backend.CronKindOnce}
	spec, err := d.toJobSpec("2026-11-25 22:00", "提醒")
	if err != nil {
		t.Fatalf("合法草稿不应报错: %v", err)
	}
	if spec.Kind != backend.CronKindOnce || spec.OnceAt.IsZero() || spec.Prompt != "提醒" {
		t.Errorf("一次性 JobSpec = %+v", spec)
	}
	def := defaultCronKindDraft()
	spec, err = def.toJobSpec("0 9 * * *", "早上好")
	if err != nil {
		t.Fatalf("默认草稿不应报错: %v", err)
	}
	if spec.Kind != backend.CronKindRecurring || spec.Cron != "0 9 * * *" {
		t.Errorf("周期性 JobSpec = %+v", spec)
	}
	if _, err := def.toJobSpec("0 9 * * *", " "); err == nil {
		t.Error("空内容应报错")
	}
	if _, err := d.toJobSpec("不是时刻", "提醒"); err == nil {
		t.Error("非法时刻应报错")
	}
}

// 权限确认结算：清理待决状态并把决策经 perm.result 回传回合 goroutine。
func TestResolvePermissionClearsPending(t *testing.T) {
	app, _ := newTestApp("chat")
	ch := make(chan backend.PermissionDecision, 1)
	app.perm.pending = &backend.PermissionRequest{Tool: "bash", Reason: "需要执行命令"}
	app.perm.result = ch
	app.perm.open = true

	app.resolvePermission(backend.PermissionAllowOnce)
	if dec := <-ch; !dec.Allowed() {
		t.Fatalf("批准决策未回传回合 goroutine: %v", dec)
	}
	if app.perm.pending != nil || app.perm.open {
		t.Error("决策后应清理待决状态")
	}
}

// 选择题结算：点按钮回传选中项并清理待决状态。
func TestResolveUserQuestionReturnsChoice(t *testing.T) {
	app, _ := newTestApp("chat")
	ch := make(chan backend.UserAnswer, 1)
	app.askUser.pending = &backend.UserQuestion{Question: "选哪个？", Options: []string{"甲", "乙"}}
	app.askUser.result = ch
	app.askUser.open = true

	app.resolveUserQuestion(backend.UserAnswer{Choice: "乙"})
	ans := <-ch
	if ans.Cancelled || ans.Choice != "乙" {
		t.Fatalf("答复 = %+v, want 选择乙", ans)
	}
	if app.askUser.pending != nil || app.askUser.result != nil || app.askUser.open {
		t.Error("结算后应清理选择题待决状态")
	}
}

// Stop / Shutdown：ctx 取消时撤回弹窗并按未作答结算，绝不悬挂回合 goroutine。
func TestAskUserQuestionCancelClearsPending(t *testing.T) {
	app, _ := newTestApp("chat")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	ans := app.askUserQuestion(ctx, backend.UserQuestion{Question: "选哪个？", Options: []string{"甲", "乙"}})
	if !ans.Cancelled {
		t.Fatalf("取消后应按未作答结算，got %+v", ans)
	}
	if app.askUser.pending != nil || app.askUser.result != nil || app.askUser.open {
		t.Error("取消后应撤回选择题弹窗状态")
	}
}

// 弹窗按钮必须真的把选项回传给回合 goroutine（不是只画了个样子）。
func TestUserQuestionDialogButtonAnswers(t *testing.T) {
	app, _ := newTestApp("chat")
	ch := make(chan backend.UserAnswer, 1)
	app.askUser.pending = &backend.UserQuestion{Question: "选哪个？", Options: []string{"甲", "乙"}}
	app.askUser.result = ch
	app.askUser.open = true

	tt := ui.NewTester(app.view, 800, 600)
	if err := tt.Click("乙"); err != nil {
		t.Fatalf("点击选项按钮: %v", err)
	}
	ans := <-ch
	if ans.Cancelled || ans.Choice != "乙" {
		t.Fatalf("按钮答复 = %+v, want 选择乙", ans)
	}
}

// 审批模式下拉：用户改选即提交后端并给出成功回执；
// 提交失败时下拉拨回已提交值，界面不停留在未生效的选项上。
func TestPermissionSelectCommit(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.perm = backend.PermissionSettings{
		Default:          backend.PermissionModeAsk,
		OutsideWorkspace: backend.PermissionModeAsk,
		Tools:            map[string]string{},
		ToolNames:        []string{"bash"},
	}
	app.settings.permSel.replace(permSelectValues(fake.perm))

	// 未变化的下拉不提交。
	app.commitPermission("bash")
	if len(fake.permCalls) != 0 {
		t.Fatalf("未变化不应提交，got %v", fake.permCalls)
	}

	// 工具改选「无需审批」：提交 target=工具名。
	*app.settings.permSel.ptr("bash", "") = backend.PermissionModeAllow
	app.commitPermission("bash")
	if len(fake.permCalls) != 1 || fake.permCalls[0] != [2]string{"bash", backend.PermissionModeAllow} {
		t.Fatalf("应提交 bash=allow，got %v", fake.permCalls)
	}
	if !app.settings.permStatusOK || app.settings.permStatus == "" {
		t.Errorf("保存成功应有回执: %q ok=%v", app.settings.permStatus, app.settings.permStatusOK)
	}

	// 工具改回「跟随默认」：提交空 mode。
	*app.settings.permSel.ptr("bash", "") = ""
	app.commitPermission("bash")
	if last := fake.permCalls[len(fake.permCalls)-1]; last != [2]string{"bash", ""} {
		t.Fatalf("跟随默认应提交空 mode，got %v", last)
	}

	// 写盘失败：回执为失败，下拉拨回已提交值。
	fake.permErr = errors.New("写盘失败：配置文件只读")
	defPtr := app.settings.permSel.ptr(backend.PermissionTargetDefault, backend.PermissionModeAsk)
	*defPtr = backend.PermissionModeAllow
	app.commitPermission(backend.PermissionTargetDefault)
	if app.settings.permStatusOK || !strings.Contains(app.settings.permStatus, "保存失败") {
		t.Errorf("保存失败应有失败回执: %q ok=%v", app.settings.permStatus, app.settings.permStatusOK)
	}
	if *defPtr != backend.PermissionModeAsk {
		t.Errorf("失败后下拉应拨回已提交值，got %q", *defPtr)
	}
}

// SMTP 设置保存：端口校验、字段落盘、回执与测试发信。
func TestSMTPSettings(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{Models: []backend.ModelEntry{{Name: "m"}}, ActiveModel: "m"}
	app.initCfgDraft(fake.cfg)

	app.settings.smtpDraft = backend.SMTPConfig{Enabled: true, Host: "smtp.test", User: "u@test.com", Password: "pw"}
	app.settings.smtpPortDraft = "587"
	app.saveSMTP()
	if !app.settings.smtpStatusOK || app.settings.smtpStatus == "" {
		t.Errorf("保存应有成功回执，status=%q ok=%v", app.settings.smtpStatus, app.settings.smtpStatusOK)
	}
	if len(fake.smtpSet) != 1 || fake.smtpSet[0].Port != 587 || fake.smtpSet[0].Host != "smtp.test" {
		t.Errorf("SMTP 未正确下发: %+v", fake.smtpSet)
	}

	// 非法端口就地报错并阻止保存。
	app.settings.smtpPortDraft = "not-a-port"
	app.saveSMTP()
	if app.settings.smtpStatusOK || len(fake.smtpSet) != 1 {
		t.Errorf("非法端口应报错且不落盘: status=%q set=%d", app.settings.smtpStatus, len(fake.smtpSet))
	}
	// 越界端口同样拦下：超出 1-65535 的数字必须被指出。
	app.settings.smtpPortDraft = "65536"
	app.saveSMTP()
	if app.settings.smtpStatusOK || len(fake.smtpSet) != 1 {
		t.Errorf("越界端口应报错且不落盘: status=%q set=%d", app.settings.smtpStatus, len(fake.smtpSet))
	}
	// 空端口 = 默认 465（隐式 TLS）。
	app.settings.smtpPortDraft = ""
	app.saveSMTP()
	if !app.settings.smtpStatusOK || len(fake.smtpSet) != 2 || fake.smtpSet[1].Port != 465 {
		t.Errorf("空端口应按默认 465 保存: %+v", fake.smtpSet)
	}

	// 测试发信：空收件人与非法端口本地拦截；失败/成功回执。
	app.settings.smtpTestTo = ""
	app.testSMTP()
	if app.settings.smtpStatusOK || fake.smtpTestCalls != 0 {
		t.Errorf("空收件人应本地拦截: status=%q calls=%d", app.settings.smtpStatus, fake.smtpTestCalls)
	}
	app.settings.smtpTestTo = "me@example.com"
	app.settings.smtpPortDraft = "99999"
	app.testSMTP()
	if app.settings.smtpStatusOK || fake.smtpTestCalls != 0 {
		t.Errorf("非法端口应本地拦截测试发信: status=%q calls=%d", app.settings.smtpStatus, fake.smtpTestCalls)
	}
	app.settings.smtpPortDraft = "465"
	app.testSMTP()
	if !app.settings.smtpStatusOK || fake.smtpTestCalls != 1 {
		t.Errorf("测试发信应成功: status=%q calls=%d", app.settings.smtpStatus, fake.smtpTestCalls)
	}
	fake.smtpTestErr = errors.New("连接超时")
	app.testSMTP()
	if app.settings.smtpStatusOK || fake.smtpTestCalls != 2 {
		t.Errorf("发信失败应有失败回执: status=%q calls=%d", app.settings.smtpStatus, fake.smtpTestCalls)
	}
}

// 启用邮件发送但缺必填项时保存被本地拦截，不落到后端。
func TestSMTPSaveValidation(t *testing.T) {
	app, fake := newTestApp("settings")
	app.settings.smtpDraft = backend.SMTPConfig{Enabled: true, Host: "", User: "", Password: ""}
	app.settings.smtpPortDraft = "465"
	app.saveSMTP()
	if app.settings.smtpStatusOK || len(fake.smtpSet) != 0 {
		t.Errorf("缺必填项应被拦截: status=%q set=%d", app.settings.smtpStatus, len(fake.smtpSet))
	}
}

// 联网搜索设置保存：结果数校验、字段落盘、回读回执与写盘失败。
func TestWebSearchSettings(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:      []backend.ModelEntry{{Name: "m"}},
		ActiveModel: "m",
		WebSearch:   backend.WebSearchConfig{Provider: "duckduckgo", MaxResults: 5},
	}
	app.initCfgDraft(fake.cfg)
	if app.settings.webSearchDraft.Provider != "duckduckgo" || app.settings.webSearchResultsDraft != "5" {
		t.Errorf("草稿未从配置回填: %+v %q", app.settings.webSearchDraft, app.settings.webSearchResultsDraft)
	}

	// 正常保存：provider + Key + 结果数落到后端并回读成功。
	app.settings.webSearchDraft = backend.WebSearchConfig{Provider: "brave", BraveAPIKey: "bk"}
	app.settings.webSearchResultsDraft = "8"
	app.saveWebSearch()
	if !app.settings.wsStatusOK || app.settings.wsStatus == "" {
		t.Errorf("保存应有成功回执: status=%q ok=%v", app.settings.wsStatus, app.settings.wsStatusOK)
	}
	if !strings.Contains(app.settings.wsStatus, "下一次搜索") || strings.Contains(app.settings.wsStatus, "重启后生效") {
		t.Errorf("成功回执不应再提示重启: %q", app.settings.wsStatus)
	}
	if len(fake.webSearchSet) != 1 || fake.webSearchSet[0].MaxResults != 8 || fake.webSearchSet[0].Provider != "brave" {
		t.Errorf("联网搜索未正确下发: %+v", fake.webSearchSet)
	}

	// 非法结果数就地报错并阻止保存。
	for _, bad := range []string{"0", "11", "abc"} {
		app.settings.webSearchResultsDraft = bad
		app.saveWebSearch()
		if app.settings.wsStatusOK || len(fake.webSearchSet) != 1 {
			t.Errorf("非法结果数 %q 应报错且不落盘: status=%q set=%d", bad, app.settings.wsStatus, len(fake.webSearchSet))
		}
	}

	// 写盘失败：失败回执。
	fake.cfgReadOnly = true
	app.settings.webSearchResultsDraft = "5"
	app.saveWebSearch()
	if app.settings.wsStatusOK || len(fake.webSearchSet) != 1 {
		t.Errorf("写盘失败应有失败回执: status=%q set=%d", app.settings.wsStatus, len(fake.webSearchSet))
	}
}

// 技能保存：完整内容 + 原技能名一次交给后端（改名收在后端完成）；
// 失败/撞名就地报错、不关弹窗；校验错误（frontmatter 不合规）同样就地展示。
func TestSaveSkillRenameNonDestructive(t *testing.T) {
	app, fake := newTestApp("skills")
	fake.existingSkills = map[string]backend.Skill{"old": {Name: "old", Content: "---\nname: old\ndescription: d\n---\n\nb"}}
	app.openSkillEdit(false, "old")
	app.skillEdit.body = "---\nname: new\ndescription: d\n---\n\nb"
	app.saveSkill()
	if len(fake.skillCalls) != 2 || fake.skillCalls[0] != "write:new" || fake.skillCalls[1] != "delete:old" {
		t.Fatalf("后端改名语义应为写新名后删旧名，calls = %v", fake.skillCalls)
	}
	if app.skillEdit.open {
		t.Error("保存成功应关闭对话框")
	}

	// 写失败：旧技能不删（非破坏），对话框保留并就地报错。
	fake.skillCalls = nil
	fake.existingSkills["old"] = backend.Skill{Content: "---\nname: old\ndescription: d\n---\n\nb"}
	fake.writeSkillErr = errors.New("磁盘已满")
	app.openSkillEdit(false, "old")
	app.skillEdit.body = "---\nname: new2\ndescription: d\n---\n\nb"
	app.saveSkill()
	if len(fake.skillCalls) != 1 || fake.skillCalls[0] != "write:new2" {
		t.Fatalf("写失败不应删旧名，calls = %v", fake.skillCalls)
	}
	if !app.skillEdit.open || app.skillEdit.err == "" {
		t.Error("写失败应保留对话框并就地报错")
	}
	if _, ok := fake.existingSkills["old"]; !ok {
		t.Error("写失败时旧技能必须原样保留")
	}

	// 撞名：就地报错，不写入。
	fake.skillCalls = nil
	fake.writeSkillErr = nil
	fake.existingSkills["taken"] = backend.Skill{}
	app.openSkillEdit(false, "old")
	app.skillEdit.body = "---\nname: taken\ndescription: d\n---\n\nb"
	app.saveSkill()
	if len(fake.skillCalls) != 0 || app.skillEdit.err == "" {
		t.Fatalf("撞名应就地报错且不写入，calls = %v err = %q", fake.skillCalls, app.skillEdit.err)
	}

	// frontmatter 不合规（name 含大写）：后端校验错误就地展示。
	app.skillEdit.body = "---\nname: BadName\ndescription: d\n---\n\nb"
	app.saveSkill()
	if app.skillEdit.open == false || app.skillEdit.err == "" {
		t.Fatalf("校验失败应保留对话框并展示错误, err=%q", app.skillEdit.err)
	}
}

// TestApplyStateSnapshotsKeyMergeBranches 表驱动覆盖 applyStateSnapshots 的三个合并分支：
//   - 缓存沿用：快照未变化时跳过开关图重建，保持 *bool 指针跨帧稳定；
//   - cronRunning 兜底：快照未带运行态时沿用前端乐观态，带了则整体覆盖；
//   - 空 activeModel：不覆盖当前选中，前后端均无选中时显示「选择模型」。
func TestApplyStateSnapshotsKeyMergeBranches(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(app *chatApp, fake *fakeBackend)
		snap   stateSnapshots
		verify func(t *testing.T, app *chatApp, fake *fakeBackend)
	}{
		{
			name: "技能快照未变化：跳过开关图重建",
			snap: stateSnapshots{seq: 1, skills: []backend.SkillEntry{{Name: "s1", Enabled: true}}},
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				p1 := app.toggles.skillOn.on["s1"]
				if p1 == nil || !*p1 {
					t.Fatalf("首次应用应建立技能开关，skillOn = %+v", app.toggles.skillOn)
				}
				// 相同内容的新快照：开关指针必须稳定（Switch 跨帧绑定同一 *bool）。
				app.applyStateSnapshots(stateSnapshots{seq: 2, skills: []backend.SkillEntry{{Name: "s1", Enabled: true}}})
				if p2 := app.toggles.skillOn.on["s1"]; p2 != p1 {
					t.Error("未变化的技能快照不应重建开关指针")
				}
			},
		},
		{
			name: "MCP 快照未变化：跳过开关图重建",
			snap: stateSnapshots{seq: 1, mcps: []backend.MCPServerStatus{
				{Name: "srv", Enabled: true, ToolNames: []string{"toolA"}},
			}},
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				s1 := app.toggles.mcpOn.on["srv"]
				t1 := app.toggles.mcpToolOn.on["srv|toolA"]
				if s1 == nil || !*s1 {
					t.Fatalf("首次应用应建立服务器级开关，mcpOn = %+v", app.toggles.mcpOn)
				}
				if t1 == nil || !*t1 {
					t.Fatalf("首次应用应建立逐工具开关，mcpToolOn = %+v", app.toggles.mcpToolOn)
				}
				app.applyStateSnapshots(stateSnapshots{seq: 2, mcps: []backend.MCPServerStatus{
					{Name: "srv", Enabled: true, ToolNames: []string{"toolA"}},
				}})
				if p := app.toggles.mcpOn.on["srv"]; p != s1 {
					t.Error("未变化的 MCP 快照不应重建服务器级开关指针")
				}
				if p := app.toggles.mcpToolOn.on["srv|toolA"]; p != t1 {
					t.Error("未变化的 MCP 快照不应重建逐工具开关指针")
				}
			},
		},
		{
			name: "内置工具快照变化：开关图按新快照重建",
			snap: stateSnapshots{seq: 1, tools: []backend.ToolInfo{{Name: "t1", Enabled: true}}},
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				p1 := app.toggles.toolOn.on["t1"]
				if p1 == nil || !*p1 {
					t.Fatalf("首次应用应建立工具开关，toolOn = %+v", app.toggles.toolOn)
				}
				// 变化快照：禁用 t1、新增 t2 —— 开关图内容必须跟上。
				app.applyStateSnapshots(stateSnapshots{seq: 2, tools: []backend.ToolInfo{
					{Name: "t1", Enabled: false}, {Name: "t2", Enabled: true},
				}})
				on := app.toggles.toolOn.on
				if p := on["t1"]; p == nil || *p {
					t.Errorf("快照变化后 t1 开关应关闭：toolOn = %+v", on)
				}
				if p := on["t2"]; p == nil || !*p {
					t.Errorf("新增工具 t2 应出现在开关图：toolOn = %+v", on)
				}
				if on["t1"] == p1 {
					t.Error("快照变化应重建开关指针（换新 *bool 才能绑到新值）")
				}
			},
		},
		{
			name: "后端快照未带 cron 运行态：沿用事件置位的乐观运行态",
			setup: func(app *chatApp, _ *fakeBackend) {
				// 触发即置运行态：快任务可能整个「运行中」阶段都落在两次轮询之间。
				app.handleEvent(backend.AgentEvent{Kind: backend.EventCronFire, Tool: "j1"})
			},
			snap: stateSnapshots{seq: 1}, // cronRunning 为 nil：本轮快照未带运行态
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				if !app.cron.running["j1"] {
					t.Error("nil 运行态快照不应清掉乐观置位的运行态")
				}
			},
		},
		{
			name: "后端快照带 cron 运行态：按后端整体覆盖",
			setup: func(app *chatApp, _ *fakeBackend) {
				app.cron.running = map[string]bool{"j1": true, "j2": true}
			},
			snap: stateSnapshots{seq: 1, cronRunning: map[string]bool{"j2": true}},
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				if app.cron.running["j1"] {
					t.Error("后端运行态应整体覆盖：已结束的 j1 应清除")
				}
				if !app.cron.running["j2"] {
					t.Error("后端运行中的 j2 应保留")
				}
			},
		},
		{
			name: "空 activeModel：不覆盖前端当前选中模型",
			setup: func(app *chatApp, _ *fakeBackend) {
				app.model.activeModel = "m1" // 后端快照已无活跃模型，前端保留上次选中
			},
			snap: stateSnapshots{seq: 1}, // activeModel 为空
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				if app.model.activeModel != "m1" {
					t.Errorf("空 activeModel 不应覆盖当前选中，got %q", app.model.activeModel)
				}
			},
		},
		{
			name: "前后端均无活跃模型：选择器显示「选择模型」",
			setup: func(app *chatApp, _ *fakeBackend) {
				app.model.activeModel = "" // 启动时后端就没有活跃模型
			},
			snap: stateSnapshots{seq: 1}, // activeModel 仍为空
			verify: func(t *testing.T, app *chatApp, _ *fakeBackend) {
				tt := ui.NewTester(app.view, 900, 640)
				if !tt.HasText("选择模型") {
					t.Errorf("无活跃模型时选择器应显示「选择模型」，texts=%v", tt.Texts())
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, fake := newTestApp("chat")
			if tc.setup != nil {
				tc.setup(app, fake)
			}
			app.applyStateSnapshots(tc.snap)
			tc.verify(t, app, fake)
		})
	}
}

// 保存任一面板不得丢弃其它面板未保存的修改。
func TestSaveSMTPKeepsOtherPanelDrafts(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:      []backend.ModelEntry{{Name: "old", BaseURL: "https://old", APIKey: "sk-old"}},
		ActiveModel: "old",
	}
	app.initCfgDraft(fake.cfg)
	app.settings.draft.models[0].name = "未保存的模型名"
	app.settings.smtpDraft = backend.SMTPConfig{Host: "smtp.example.com"}
	app.settings.smtpPortDraft = "465"
	app.saveSMTP()
	if !app.settings.smtpStatusOK {
		t.Fatalf("SMTP 保存应成功: %s", app.settings.smtpStatus)
	}
	if app.settings.draft.models[0].name != "未保存的模型名" {
		t.Error("保存 SMTP 后模型面板草稿被丢弃")
	}
}

// 启停任务后的乐观态不能被在途旧快照打回旧值。
func TestJobLocalUpdateBlocksStaleSnapshot(t *testing.T) {
	app, _ := newTestApp("cron")
	app.cron.jobs = []backend.CronJob{{ID: "j1", State: backend.CronStatePaused}}
	app.snapshotSeq.Store(2)
	app.appliedSeq = 1
	app.updateJobLocal("j1", func(u *backend.CronJob) { u.State = backend.CronStateActive })
	if app.cron.jobs[0].State != backend.CronStateActive {
		t.Fatal("乐观更新未生效")
	}
	// 发起于点击之前的在途旧快照（序号已在发起时分配 = jobsSeq）。
	app.applyStateSnapshots(stateSnapshots{seq: 2,
		jobs: []backend.CronJob{{ID: "j1", State: backend.CronStatePaused}}})
	if app.cron.jobs[0].State != backend.CronStateActive {
		t.Error("在途旧快照把刚启用的任务打回旧值")
	}
	// 点击后发起的补拉序号更大，应正常生效。
	app.applyStateSnapshots(stateSnapshots{seq: 3,
		jobs: []backend.CronJob{{ID: "j1", State: backend.CronStateActive}}})
	if app.cron.jobs[0].State != backend.CronStateActive {
		t.Error("新快照应正常应用")
	}
}

// 删除运行中任务后页头不能一直显示「运行中」。
func TestClearCronRunStateRemovesPending(t *testing.T) {
	app, _ := newTestApp("cron")
	app.cron.running["j1"] = true
	app.cron.pending["j1"] = true
	app.clearCronRunState("j1")
	app.applyStateSnapshots(stateSnapshots{seq: app.snapshotSeq.Add(1), cronRunning: map[string]bool{}})
	if app.cron.running["j1"] || app.cron.pending["j1"] {
		t.Error("删除后的运行态被快照合并复活")
	}
}

// 回合进行中发送作为引导消息插入当前回合（steering），不另起回合。
func TestSendWhileRunningSteersCurrentTurn(t *testing.T) {
	app, fake := newTestApp("chat")
	tr := app.appendTurn("问题", chat.Running)
	app.draft = "新消息"
	app.send()
	if len(fake.submitted) != 0 {
		t.Errorf("运行中发送不应提交新回合，submitted=%v", fake.submitted)
	}
	if len(fake.steerCalls) != 1 || fake.steerCalls[0] != "新消息" {
		t.Errorf("Steer 调用 = %v, want [新消息]", fake.steerCalls)
	}
	if app.draft != "" {
		t.Errorf("插入成功后应清空草稿，got %q", app.draft)
	}
	if len(tr.steers) != 1 || tr.steers[0] != "新消息" {
		t.Errorf("回合引导消息 = %v, want [新消息]", tr.steers)
	}
	if !app.notice.noticeOK || app.notice.notice == "" {
		t.Errorf("插入成功应给出正向回执，notice=%q ok=%v", app.notice.notice, app.notice.noticeOK)
	}
}

// 助手设置：全局指令长度校验/保存回执/写盘失败，时区保存与项目指令状态展示。
func TestAssistantSettings(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg = backend.ConfigInfo{
		Models:               []backend.ModelEntry{{Name: "m"}},
		ActiveModel:          "m",
		UserInstructionsPath: "/data/instructions.md",
		TimezoneOptions:      []string{"UTC", "Asia/Shanghai"},
		ProjectInstructions:  backend.ProjectInstructionsInfo{Path: "/work/AGENTS.md", Exists: true, Chars: 12, SizeBytes: 20},
	}
	app.initCfgDraft(fake.cfg)
	if app.settings.userInstructionsDraft != "" || app.settings.timezoneDraft != "" {
		t.Errorf("草稿未初始化为空: %q %q", app.settings.userInstructionsDraft, app.settings.timezoneDraft)
	}

	// 打开设置页助手分组应展示项目指令状态与保存入口。
	app.settings.open = true
	app.settings.tab = 1
	app.settings.loaded = true
	tt := ui.NewTester(app.view, 1000, 760)
	expectLabel(t, tt, "全局指令", true)
	expectLabel(t, tt, "已找到（12 字符 / 20 字节）", true)

	// 正常保存全局指令：下发并回读成功，保留其他草稿。
	app.settings.smtpDraft = backend.SMTPConfig{Host: "unsaved"}
	app.settings.userInstructionsDraft = "默认用中文回答"
	app.saveUserInstructions()
	if !app.settings.instrStatusOK || !strings.Contains(app.settings.instrStatus, "下一回合") {
		t.Errorf("保存全局指令应成功: %q ok=%v", app.settings.instrStatus, app.settings.instrStatusOK)
	}
	if len(fake.userInstrSet) != 1 || fake.userInstrSet[0] != "默认用中文回答" {
		t.Errorf("全局指令未正确下发: %+v", fake.userInstrSet)
	}
	if app.settings.smtpDraft.Host != "unsaved" {
		t.Error("保存全局指令不应丢弃其它面板草稿")
	}

	// 超过 8KB 本地拦截，不调用后端。
	fake.cfg.UserInstructions = "" // 后端快照不代表当前草稿
	app.settings.userInstructionsDraft = strings.Repeat("x", backend.MaxInstructionBytes+1)
	app.saveUserInstructions()
	if app.settings.instrStatusOK || len(fake.userInstrSet) != 1 {
		t.Errorf("超限应报错且不落盘: status=%q set=%d", app.settings.instrStatus, len(fake.userInstrSet))
	}

	// 写盘失败：失败回执。
	fake.cfgReadOnly = true
	app.settings.userInstructionsDraft = "ok"
	app.saveUserInstructions()
	if app.settings.instrStatusOK || len(fake.userInstrSet) != 1 {
		t.Errorf("写盘失败应有失败回执: status=%q set=%d", app.settings.instrStatus, len(fake.userInstrSet))
	}

	// 时区保存：正常、回读、写盘失败。
	fake.cfgReadOnly = false
	app.settings.timezoneDraft = "Asia/Shanghai"
	app.saveTimezone()
	if !app.settings.tzStatusOK || len(fake.timezoneSet) != 1 || fake.timezoneSet[0] != "Asia/Shanghai" {
		t.Errorf("时区保存失败: status=%q set=%+v", app.settings.tzStatus, fake.timezoneSet)
	}
	if !strings.Contains(app.settings.tzStatus, "下一次时间查询") {
		t.Errorf("时区回执文案异常: %q", app.settings.tzStatus)
	}
	fake.cfgReadOnly = true
	app.settings.timezoneDraft = "UTC"
	app.saveTimezone()
	if app.settings.tzStatusOK || len(fake.timezoneSet) != 1 {
		t.Errorf("写盘失败应有失败回执: status=%q set=%+v", app.settings.tzStatus, fake.timezoneSet)
	}
}

// 项目指令不存在/读取失败时，状态文案与错误提示应明确。
func TestProjectInstructionsStatusText(t *testing.T) {
	if got := projectInstructionsStatus(backend.ProjectInstructionsInfo{}); !strings.Contains(got, "未找到") {
		t.Errorf("不存在状态文案 = %q", got)
	}
	if got := projectInstructionsStatus(backend.ProjectInstructionsInfo{Error: "超限"}); !strings.Contains(got, "读取失败") {
		t.Errorf("错误状态文案 = %q", got)
	}
	app, fake := newTestApp("settings")
	fake.cfg.ProjectInstructions = backend.ProjectInstructionsInfo{
		Path: "/work/AGENTS.md", Exists: true, Error: "项目指令超过 8192 字节上限",
	}
	app.openSettings()
	app.settings.tab = 1
	tt := ui.NewTester(app.view, 1000, 760)
	expectLabel(t, tt, "读取失败，未注入系统提示", true)
	if _, ok := tt.Find("项目指令超过 8192 字节上限"); !ok {
		t.Errorf("应展示项目指令错误详情，texts=%v", tt.Texts())
	}
}
