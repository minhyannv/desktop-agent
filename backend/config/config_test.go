package config

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func floatPtr(v float64) *float64 { return &v }
func intPtr(v int) *int           { return &v }
func seedPtr(v int64) *int64      { return &v }

// testConfig 构造一份内存里的合法配置（两个模型、m1 选中；
// 每个模型自带必填的连接参数）。
func testConfig(t *testing.T) *Config {
	t.Helper()
	return &Config{
		path: filepath.Join(t.TempDir(), "config.json"),
		models: []ModelConfig{
			{Name: "m1", BaseURL: "https://m1/v1", APIKey: "sk-1"},
			{Name: "m2", BaseURL: "https://m2/v1", APIKey: "sk-2"},
		},
		active:         "m1",
		mcpServers:     map[string]*MCPServerConfig{},
		disabledTools:  map[string]bool{},
		disabledSkills: map[string]bool{},
	}
}

// 配置路径必须跟随数据根：dataDir 被隔离移出工作区时，
// config.json 不能留在 home 里被文件工具按工作区相对路径读到。
func TestConfigPathFollowsDataDir(t *testing.T) {
	dir := t.TempDir()
	if got, want := ConfigPath(dir), filepath.Join(dir, "config.json"); got != want {
		t.Fatalf("ConfigPath() = %q, want %q", got, want)
	}
}

// 写盘失败必须由 setter 返回 error 且内存回滚到保存前状态（磁盘未变 = 内存未变）。
// 把配置文件路径指向一个已存在的目录，让原子 rename 必定失败。
func TestSetActiveModelReturnsPersistError(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config-is-a-dir")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	c := testConfig(t)
	c.path = target
	if err := c.SetActiveModel("m2"); err == nil {
		t.Fatal("写盘失败应返回 error")
	}
	if got := c.LLMInfo().Model; got != "m1" {
		t.Errorf("写盘失败后内存应回滚为 m1，Model = %q", got)
	}
}

// 切换到不存在的模型必须被拒绝，且不能改动当前选中项或写盘。
func TestSetActiveModelRejectsUnknown(t *testing.T) {
	c := testConfig(t)
	if err := c.SetActiveModel("nope"); err == nil {
		t.Fatal("未知模型应返回错误")
	}
	if got := c.LLMInfo().Model; got != "m1" {
		t.Errorf("非法切换不应改动选中项，Model = %q", got)
	}
	if _, err := os.Stat(c.path); !os.IsNotExist(err) {
		t.Error("校验失败不应产生写盘")
	}
}

// 整体替换列表时的非法输入都必须返回错误且不破坏现有配置：
// APIKey 必填；BaseURL 可选（不填默认 OpenAI 官方地址）。
func TestSetModelsValidation(t *testing.T) {
	c := testConfig(t)
	cases := []struct {
		name   string
		models []ModelConfig
		active string
	}{
		{"空列表", nil, ""},
		{"空名称", []ModelConfig{{Name: "  "}}, ""},
		{"重名", []ModelConfig{{Name: "x", BaseURL: "u", APIKey: "k"}, {Name: "x", BaseURL: "u", APIKey: "k"}}, "x"},
		{"选中项不在列表", []ModelConfig{{Name: "x", BaseURL: "u", APIKey: "k"}}, "m1"},
		{"缺 API Key", []ModelConfig{{Name: "x", BaseURL: "u"}}, "x"},
		{"温度越界", []ModelConfig{{Name: "x", APIKey: "k", Temperature: floatPtr(2.5)}}, "x"},
		{"温度 NaN", []ModelConfig{{Name: "x", APIKey: "k", Temperature: floatPtr(math.NaN())}}, "x"},
		{"TopP 越界", []ModelConfig{{Name: "x", APIKey: "k", TopP: floatPtr(1.2)}}, "x"},
		{"最大 tokens 非正", []ModelConfig{{Name: "x", APIKey: "k", MaxTokens: intPtr(0)}}, "x"},
		{"频率惩罚越界", []ModelConfig{{Name: "x", APIKey: "k", FrequencyPenalty: floatPtr(-3)}}, "x"},
		{"存在惩罚越界", []ModelConfig{{Name: "x", APIKey: "k", PresencePenalty: floatPtr(3)}}, "x"},
		{"思考强度非法", []ModelConfig{{Name: "x", APIKey: "k", ReasoningEffort: "ultra"}}, "x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := c.SetModels(tc.models, tc.active); err == nil {
				t.Fatal("非法列表应返回错误")
			}
			info := c.LLMInfo()
			if info.Model != "m1" || len(info.Models) != 2 {
				t.Errorf("校验失败不应改动内存配置：%+v", info)
			}
		})
	}
}

// LLMInfo 返回当前选中模型自己的连接参数；切换即换连接，无继承。
func TestLLMInfoResolvesActiveModel(t *testing.T) {
	c := testConfig(t)
	info := c.LLMInfo()
	if info.Model != "m1" || info.BaseURL != "https://m1/v1" || info.APIKey != "sk-1" {
		t.Errorf("快照应取当前模型自己的连接参数：%+v", info)
	}
	if err := c.SetActiveModel("m2"); err != nil {
		t.Fatal(err)
	}
	info = c.LLMInfo()
	if info.Model != "m2" || info.BaseURL != "https://m2/v1" || info.APIKey != "sk-2" {
		t.Errorf("切换后应取新模型的连接参数：%+v", info)
	}
}

// SetModels 落盘持久化：「所见即所得」，保存后重载应完全一致。
func TestSetModelsPersists(t *testing.T) {
	c := testConfig(t)
	if err := c.SetModels([]ModelConfig{
		{Name: "a", BaseURL: "https://a/v1", APIKey: "sk-a"},
		{Name: "b", BaseURL: "https://b/v1", APIKey: "sk-b"},
	}, "b"); err != nil {
		t.Fatalf("写盘应成功: %v", err)
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		t.Fatalf("配置文件应存在: %v", err)
	}
	if !strings.Contains(string(data), "https://a/v1") || !strings.Contains(string(data), "sk-a") {
		t.Errorf("落盘内容不含新配置: %s", data)
	}
	got := LoadConfigFrom(c.path).LLMInfo()
	if got.Model != "b" || got.BaseURL != "https://b/v1" || got.APIKey != "sk-b" || len(got.Models) != 2 {
		t.Errorf("重载后配置丢失: %+v", got)
	}
}

// 模型可选参数落盘并回载：采样参数指针与思考强度完整保留，且 LLMInfo 快照隔离外部修改。
func TestModelParamsPersistAndSnapshotIsolated(t *testing.T) {
	c := testConfig(t)
	in := ModelConfig{
		Name:             "x",
		BaseURL:          "https://x/v1",
		APIKey:           "sk-x",
		Temperature:      floatPtr(0.7),
		TopP:             floatPtr(0.9),
		MaxTokens:        intPtr(2048),
		FrequencyPenalty: floatPtr(0.1),
		PresencePenalty:  floatPtr(0.2),
		Seed:             seedPtr(42),
		ReasoningEffort:  " High ",
	}
	if err := c.SetModels([]ModelConfig{in}, "x"); err != nil {
		t.Fatalf("保存模型参数失败: %v", err)
	}
	info := c.LLMInfo()
	got := info.Active
	if got.Temperature == nil || *got.Temperature != 0.7 ||
		got.TopP == nil || *got.TopP != 0.9 ||
		got.MaxTokens == nil || *got.MaxTokens != 2048 ||
		got.FrequencyPenalty == nil || *got.FrequencyPenalty != 0.1 ||
		got.PresencePenalty == nil || *got.PresencePenalty != 0.2 ||
		got.Seed == nil || *got.Seed != 42 || got.ReasoningEffort != "high" {
		t.Fatalf("LLMInfo 参数不符: %+v", got)
	}
	// 修改快照指针不得影响配置内部值。
	*got.Temperature = 1.9
	if again := c.LLMInfo().Active; again.Temperature == nil || *again.Temperature != 0.7 {
		t.Errorf("LLMInfo 未隔离指针字段: %+v", again)
	}
	reloaded := LoadConfigFrom(c.path).LLMInfo().Active
	if reloaded.Temperature == nil || *reloaded.Temperature != 0.7 ||
		reloaded.MaxTokens == nil || *reloaded.MaxTokens != 2048 ||
		reloaded.Seed == nil || *reloaded.Seed != 42 || reloaded.ReasoningEffort != "high" {
		t.Errorf("重载后参数丢失: %+v", reloaded)
	}
}

// SMTP 配置写盘 + 重载保留：端口非法回退 465，字段 strip，敏感字段落盘可见。
func TestSetSMTPPersists(t *testing.T) {
	c := testConfig(t)
	cfg := SMTPConfig{
		Host: " smtp.qq.com ", Port: 0,
		User: " me@example.com ", Password: " secret ", From: " bot@example.com ",
	}
	if err := c.SetSMTP(cfg); err != nil {
		t.Fatalf("SetSMTP 写盘应成功: %v", err)
	}
	data, _ := os.ReadFile(c.path)
	if !strings.Contains(string(data), `"smtp"`) || !strings.Contains(string(data), "smtp.qq.com") {
		t.Errorf("落盘内容不含 smtp 段: %s", data)
	}
	got := c.SMTPInfo()
	if got.Host != "smtp.qq.com" || got.User != "me@example.com" || got.Password != "secret" ||
		got.From != "bot@example.com" {
		t.Errorf("内存值未 strip: %+v", got)
	}
	if got.Port != 465 {
		t.Errorf("非法端口应回退 465，= %d", got.Port)
	}
	// 重新从磁盘加载应保留 SMTP 段
	reloaded := LoadConfigFrom(c.path)
	if r := reloaded.SMTPInfo(); r.Host != "smtp.qq.com" || r.Port != 465 {
		t.Errorf("重载后 SMTP 丢失: %+v", r)
	}
}

// 联网搜索配置写盘 + 重载保留：provider 非法回退 DuckDuckGo，
// Key strip，结果数落到 [1,10]，默认配置本身可直接用于搜索。
func TestSetWebSearchPersists(t *testing.T) {
	c := testConfig(t)
	if err := c.SetWebSearch(WebSearchConfig{
		Provider:     " BRAVE ",
		BraveAPIKey:  " brave-secret ",
		TavilyAPIKey: " tavily-secret ",
		MaxResults:   0, // 非法：应回退默认 5
	}); err != nil {
		t.Fatalf("SetWebSearch 写盘应成功: %v", err)
	}

	data, err := os.ReadFile(c.path)
	if err != nil {
		t.Fatalf("配置文件应存在: %v", err)
	}
	if !strings.Contains(string(data), `"webSearch"`) || !strings.Contains(string(data), "brave-secret") {
		t.Errorf("落盘内容不含 webSearch 段: %s", data)
	}

	got := c.WebSearchInfo()
	if got.Provider != WebSearchProviderBrave {
		t.Errorf("provider 未规范化，= %q", got.Provider)
	}
	if got.BraveAPIKey != "brave-secret" || got.TavilyAPIKey != "tavily-secret" {
		t.Errorf("Key 未 strip: %+v", got)
	}
	if got.MaxResults != DefaultWebSearchResults {
		t.Errorf("非法结果数应回退 %d，= %d", DefaultWebSearchResults, got.MaxResults)
	}

	reloaded := LoadConfigFrom(c.path)
	if r := reloaded.WebSearchInfo(); r != got {
		t.Errorf("重载后联网搜索配置不一致: got %+v, want %+v", r, got)
	}

	// 非法 provider 回退 DuckDuckGo；超大结果数收到上限。
	if err := c.SetWebSearch(WebSearchConfig{Provider: "bogus", MaxResults: 999}); err != nil {
		t.Fatal(err)
	}
	if r := c.WebSearchInfo(); r.Provider != WebSearchProviderDuckDuckGo || r.MaxResults != MaxWebSearchResults {
		t.Errorf("非法取值未收敛: %+v", r)
	}

	// 首次运行的默认配置应零配置可用（DuckDuckGo + 默认结果数）。
	if d := LoadConfigFrom(filepath.Join(t.TempDir(), "fresh.json")).WebSearchInfo(); d.Provider != WebSearchProviderDuckDuckGo || d.MaxResults != DefaultWebSearchResults {
		t.Errorf("默认联网搜索配置不符: %+v", d)
	}
}

// 首次运行：不预置任何模型，用户经设置页补齐（空列表 + 空 active 合法）。
func TestLoadConfigNoPresetModels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	info := c.LLMInfo()
	if info.Model != "" || len(info.Models) != 0 {
		t.Fatalf("首次运行不应预置模型: %+v", info)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("首次运行应写入配置文件: %v", err)
	}
	if strings.Contains(string(data), "gpt-4o") {
		t.Fatalf("默认配置不应包含预置模型: %s", data)
	}
}

// 损坏文件保留 .corrupt 现场，当前进程以空模型继续（引导补齐）。
func TestLoadConfigCorruptFallsBackToDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	info := LoadConfigFrom(path).LLMInfo()
	if info.Model != "" || len(info.Models) != 0 {
		t.Errorf("损坏文件应回退空模型引导补齐：%+v", info)
	}
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Errorf("应保留损坏现场: %v", err)
	}
}

// 备份失败时降级原因必须如实说明，不能声称「已备份」误导用户。
func TestLoadConfigCorruptBackupFailureReported(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 让 .corrupt 目标成为非空目录，rename 必然失败。
	blocker := path + ".corrupt"
	if err := os.MkdirAll(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocker, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := LoadConfigFrom(path)
	ok, reason := cfg.LoadDegraded()
	if !ok {
		t.Fatal("损坏配置应进入降级")
	}
	if !strings.Contains(reason, "备份失败") {
		t.Errorf("备份失败应写入降级原因，实际: %q", reason)
	}
	if strings.Contains(reason, "原文已备份为") {
		t.Errorf("备份失败时不得声称已备份: %q", reason)
	}
}

func TestSMTPConfigured(t *testing.T) {
	cases := []struct {
		name string
		cfg  SMTPConfig
		want bool
	}{
		{"空配置", SMTPConfig{}, false},
		{"缺密码", SMTPConfig{Host: "h", Port: 465, User: "u"}, false},
		{"缺端口", SMTPConfig{Host: "h", User: "u", Password: "p"}, false},
		{"完整", SMTPConfig{Host: "h", Port: 465, User: "u", Password: "p"}, true},
	}
	for _, c := range cases {
		if got := c.cfg.Configured(); got != c.want {
			t.Errorf("%s: Configured()=%v, want %v", c.name, got, c.want)
		}
	}
}

func TestFromAddressFallback(t *testing.T) {
	c := SMTPConfig{User: "user@example.com"}
	if got := c.FromAddress(); got != "user@example.com" {
		t.Errorf("From 为空应回退到 User，得到 %q", got)
	}
	c.From = "bot@example.com"
	if got := c.FromAddress(); got != "bot@example.com" {
		t.Errorf("From 非空应优先，得到 %q", got)
	}
}

// SetMCPServer 的校验失败必须返回错误，而不是静默 return（UI 才能给反馈）。
func TestSetMCPServerValidation(t *testing.T) {
	c := testConfig(t)
	if err := c.SetMCPServer("", MCPServerConfig{Command: "npx"}); err == nil {
		t.Error("空名称应返回错误")
	}
	if err := c.SetMCPServer("x", MCPServerConfig{Transport: TransportStdio}); err == nil {
		t.Error("stdio 缺 command 应返回错误")
	}
	if err := c.SetMCPServer("x", MCPServerConfig{Transport: TransportHTTP}); err == nil {
		t.Error("http 缺 url 应返回错误")
	}
	if err := c.SetMCPServer("x", MCPServerConfig{Command: "npx"}); err == nil {
		t.Error("缺少 transport 应返回错误")
	}
	if err := c.SetMCPServer("x", MCPServerConfig{Transport: "bogus", Command: "npx"}); err == nil {
		t.Error("未知 transport 应返回错误")
	}
	if err := c.SetMCPServer("x", MCPServerConfig{Transport: TransportStdio, Command: "npx"}); err != nil {
		t.Errorf("合法配置应成功: %v", err)
	}
}

// 审批配置：显式配置（含按工具覆盖）随配置加载、后续保存不丢失；
// 非法取值回退为每次审批。
func TestPermissionsPersistAcrossLoadAndSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{
  "model": {
    "active": "m1",
    "models": [{"name":"m1","baseUrl":"https://m1/v1","apiKey":"sk-1"}]
  },
  "permissions": {
    "default": "allow",
    "outsideWorkspace": "session",
    "tools": {"bash": "ask", "mcp__lark__send_message": "bogus"}
  }
}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c := LoadConfigFrom(path)
	p := c.Permissions()
	if p.Default != PermissionAllow || p.OutsideWorkspace != PermissionSession {
		t.Fatalf("加载后审批模式不一致: %+v", p)
	}
	if got := c.ToolPermission("bash"); got != PermissionAsk {
		t.Errorf("bash 应为显式配置的 ask，got %q", got)
	}
	// 非法的工具条目被丢弃，跟随默认
	if _, ok := p.Tools["mcp__lark__send_message"]; ok {
		t.Error("非法模式的工具条目应被丢弃")
	}
	if got := c.ToolPermission("mcp__lark__send_message"); got != PermissionAllow {
		t.Errorf("未配置的工具应跟随默认模式，got %q", got)
	}
	// 任意一次保存都不应把审批配置清空
	if err := c.SetActiveModel("m1"); err != nil {
		t.Fatal(err)
	}
	reloaded := LoadConfigFrom(path)
	if got := reloaded.ToolPermission("bash"); got != PermissionAsk {
		t.Errorf("保存后重载按工具的审批配置丢失，got %q", got)
	}
	if got := reloaded.Permissions().OutsideWorkspace; got != PermissionSession {
		t.Errorf("保存后重载越过工作区审批模式丢失，got %q", got)
	}
}

// 配置文件未写 permissions 段时不做猜测：一律按最严格的每次审批。
func TestPermissionsMissingSectionIsStrictest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"model": {"active": "m1", "models": [{"name":"m1","baseUrl":"https://m1/v1","apiKey":"sk-1"}]}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c := LoadConfigFrom(path)
	for _, tool := range []string{
		"read_file", "glob", "write_file", "edit_file",
		"bash", "list_schedule_tasks", "create_schedule_task",
	} {
		if got := c.ToolPermission(tool); got != PermissionAsk {
			t.Errorf("%s 审批模式 = %q, want %q", tool, got, PermissionAsk)
		}
	}
	if got := c.Permissions().OutsideWorkspace; got != PermissionAsk {
		t.Errorf("越过工作区应为每次审批，got %q", got)
	}
}

// SetPermission 更新默认/越过工作区/单个工具的模式并落盘；工具传空模式即删除覆盖。
func TestSetPermission(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)

	if err := c.SetPermission(PermissionTargetDefault, PermissionSession); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPermission(PermissionTargetOutsideWorkspace, PermissionAllow); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPermission("bash", PermissionAllow); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPermission("read_file", ""); err != nil { // 删除覆盖：改回跟随默认
		t.Fatal(err)
	}
	reloaded := LoadConfigFrom(path)
	p := reloaded.Permissions()
	if p.Default != PermissionSession || p.OutsideWorkspace != PermissionAllow {
		t.Errorf("重载后全局审批模式不一致: %+v", p)
	}
	if reloaded.ToolPermission("bash") != PermissionAllow {
		t.Error("重载后 bash 应为 allow")
	}
	if reloaded.ToolPermission("read_file") != PermissionSession {
		t.Errorf("删除覆盖后 read_file 应跟随默认，got %q", reloaded.ToolPermission("read_file"))
	}

	for _, tc := range []struct{ target, mode string }{
		{"", PermissionAllow},
		{"bash", "bogus"},
		{PermissionTargetDefault, ""},
		{PermissionTargetOutsideWorkspace, ""},
	} {
		if err := c.SetPermission(tc.target, tc.mode); err == nil {
			t.Errorf("SetPermission(%q, %q) 应报错", tc.target, tc.mode)
		}
	}
}

// deny 是合法审批模式：默认、越界与按工具覆盖均可持久化，不被规范化回退。
func TestPermissionDenyPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	if err := c.SetPermission(PermissionTargetDefault, PermissionDeny); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPermission(PermissionTargetOutsideWorkspace, PermissionDeny); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPermission("bash", PermissionDeny); err != nil {
		t.Fatal(err)
	}
	reloaded := LoadConfigFrom(path)
	p := reloaded.Permissions()
	if p.Default != PermissionDeny || p.OutsideWorkspace != PermissionDeny {
		t.Fatalf("deny 模式未持久化: %+v", p)
	}
	if got := reloaded.ToolPermission("bash"); got != PermissionDeny {
		t.Fatalf("bash 工具覆盖应为 deny，got %q", got)
	}
}
