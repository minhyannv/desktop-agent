package backend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/memory"
	"desktop-agent/backend/plan"
	"desktop-agent/backend/skill"
	"desktop-agent/backend/workspace"
)

// 组装根的 setup* 函数都接受 dataDir / workDir / cfg 参数，不碰全局 logger
// 与真实用户目录，因此可以直接在 TempDir 上验证装配契约。
// 这里不测 Setup() 本体：它调 logger.Init → slog.SetDefault，是全局副作用。

// TestSetupToolsBuildsSharedPoolWithoutMainOnlyTools 锁住共享工具表的边界：
// 内置工具必须齐全，而 spawn_subagent / memory_write 是主 Agent 专属，由
// registerMainOnlyTools 后加，setupTools 阶段不得出现。
// web_fetch 属共享表：cron 子代理无人值守时同样可以抓公开网页。
func TestSetupToolsBuildsSharedPoolWithoutMainOnlyTools(t *testing.T) {
	dir := t.TempDir()
	catalog := skill.NewSkillCatalog(filepath.Join(dir, "skills"))
	cfg := config.LoadConfigFrom(filepath.Join(dir, "config.json"))
	reg := setupTools(workspace.NewRoot(dir, workspace.Options{}), plan.NewStore(), catalog, configToolPorts{cfg: cfg}, nil)

	for _, name := range []string{
		"bash", "read_file", "write_file", "edit_file", "glob", "grep",
		"todo_write", "load_skill", "list_skills", "load_skill_resource", "compact", "web_fetch", "web_search",
		"get_current_time", "send_email",
	} {
		if reg.Get(name) == nil {
			t.Errorf("共享工具表缺少 %q", name)
		}
	}
	for _, name := range []string{"spawn_subagent", "memory_write", "memory_read"} {
		if reg.Get(name) != nil {
			t.Errorf("%q 不该由 setupTools 注册（属主 Agent 专属）", name)
		}
	}
	if got := len(reg.Names()); got != 15 {
		t.Errorf("共享工具数 = %d, want 15；新增内置工具需同步更新本用例", got)
	}
}

// TestSetupToolsWebSearchReadsLiveConfig 锁住联网搜索热生效契约：
// setupTools 注册的 web_search 必须每次读取最新配置，保存设置后无需重启。
func TestSetupToolsWebSearchReadsLiveConfig(t *testing.T) {
	dir := t.TempDir()
	catalog := skill.NewSkillCatalog(filepath.Join(dir, "skills"))
	cfg := config.LoadConfigFrom(filepath.Join(dir, "config.json"))
	reg := setupTools(workspace.NewRoot(dir, workspace.Options{}), plan.NewStore(), catalog, configToolPorts{cfg: cfg}, nil)
	tool := reg.Get("web_search")
	if tool == nil {
		t.Fatal("共享工具表缺少 web_search")
	}
	defBefore, err := json.Marshal(tool.Definition())
	if err != nil {
		t.Fatalf("序列化工具定义失败: %v", err)
	}
	if !strings.Contains(string(defBefore), "default 5, max 10") {
		t.Errorf("默认结果数未出现在工具定义中: %s", defBefore)
	}

	if err := cfg.SetWebSearch(config.WebSearchConfig{
		Provider:     config.WebSearchProviderTavily,
		TavilyAPIKey: "tv-key",
		MaxResults:   8,
	}); err != nil {
		t.Fatalf("写入联网搜索配置失败: %v", err)
	}
	defAfter, err := json.Marshal(tool.Definition())
	if err != nil {
		t.Fatalf("序列化更新后的工具定义失败: %v", err)
	}
	if !strings.Contains(string(defAfter), "default 8, max 10") {
		t.Errorf("保存配置后 web_search 定义未热更新（仍暗示需要重启）: %s", defAfter)
	}
}

// TestSetupMemoryAndSkillsUseDataDir 锁住用户级数据归属：记忆与技能目录
// 必须落在传入的 dataDir 下，而不是当前工作区或进程 cwd。
func TestSetupMemoryAndSkillsUseDataDir(t *testing.T) {
	dir := t.TempDir()
	cfg := config.LoadConfigFrom(filepath.Join(dir, "config.json"))

	memDir := filepath.Join(dir, ".memory")
	mem := memory.NewMemorySystem(memDir)
	t.Cleanup(mem.Close)
	catalog := setupSkills(dir, cfg)

	if info, err := os.Stat(memDir); err != nil || !info.IsDir() {
		t.Errorf("记忆目录未落在 dataDir/.memory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(memDir, "memory.db")); err == nil {
		t.Error("纯文件记忆不应再创建 memory.db")
	}
	if got := mem.Read(); got != "" {
		t.Errorf("空记忆库应为空, got %q", got)
	}
	// 写入记忆后应在 dataDir/.memory 下生成单个 MEMORY.md。
	if err := mem.Save("路径探针正文"); err != nil {
		t.Fatalf("写入记忆失败: %v", err)
	}
	entries, err := os.ReadDir(memDir)
	if err != nil {
		t.Fatalf("读取记忆目录失败: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "MEMORY.md" {
		t.Errorf("dataDir/.memory 下应只生成 MEMORY.md, got %v", entries)
	}
	// 用户技能目录为空时，条目只剩启动落盘的内置只读技能。
	if got := catalog.Entries(); len(got) != 1 || got[0].Name != "skill-creator" || !got[0].ReadOnly {
		t.Errorf("空用户技能目录应只含内置技能 skill-creator, got %+v", got)
	}
	// 技能目录是懒创建的，写入一条技能后才能确证它挂在 dataDir 下。
	const probeSkill = "---\nname: probe\ndescription: 组装根路径探针\n---\n\n正文\n"
	if err := catalog.WriteSkill("", probeSkill); err != nil {
		t.Fatalf("写入探针技能失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "skills", "probe", "SKILL.md")); err != nil {
		t.Errorf("技能文件未落在 dataDir/skills/probe: %v", err)
	}
}

// TestSetupSensitiveWordLoadsCustomDictFromDataDir 验证自定义词库路径注入：
// 预置在 dataDir 的词必须能被检测到，否则用户配置的敏感词会全部失效。
func TestSetupSensitiveWordLoadsCustomDictFromDataDir(t *testing.T) {
	dir := t.TempDir()
	dict := filepath.Join(dir, "sensitive-words.txt")
	if err := os.WriteFile(dict, []byte("组装根词库标记\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.LoadConfigFrom(filepath.Join(dir, "config.json"))

	svc := setupSensitiveWord(dir, cfg)
	if svc == nil {
		t.Fatal("setupSensitiveWord 返回 nil，检测功能会被整体禁用")
	}
	svc.SetEnabled(true) // 本用例只验证词库路径，开关由配置中心另行决定
	if !svc.Check("这里出现组装根词库标记").Hit() {
		t.Error("自定义词库未从 dataDir/sensitive-words.txt 载入")
	}
}
