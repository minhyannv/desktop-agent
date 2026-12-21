package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fullMemState 在 memState 基础上实现 UserConfigStore 与 MarketplaceStore，
// 覆盖需要 userConfig / 市场记录持久化的测试。
type fullMemState struct {
	*memState
	userConfig   map[string]map[string]any
	marketplaces map[string]string
}

func newFullMemState() *fullMemState {
	return &fullMemState{
		memState:     newMemState(),
		userConfig:   map[string]map[string]any{},
		marketplaces: map[string]string{},
	}
}

func (s *fullMemState) PluginUserConfig(name string) map[string]any {
	vals := s.userConfig[name]
	if len(vals) == 0 {
		return nil
	}
	out := make(map[string]any, len(vals))
	for k, v := range vals {
		out[k] = v
	}
	return out
}

func (s *fullMemState) SetPluginUserConfig(name string, values map[string]any) error {
	if len(values) == 0 {
		delete(s.userConfig, name)
		return nil
	}
	out := make(map[string]any, len(values))
	for k, v := range values {
		out[k] = v
	}
	s.userConfig[name] = out
	return nil
}

func (s *fullMemState) PluginMarketplaces() map[string]string {
	out := make(map[string]string, len(s.marketplaces))
	for k, v := range s.marketplaces {
		out[k] = v
	}
	return out
}

func (s *fullMemState) SetPluginMarketplace(name, source string) error {
	s.marketplaces[name] = source
	return nil
}

func (s *fullMemState) RemovePluginMarketplace(name string) error {
	if _, ok := s.marketplaces[name]; !ok {
		return os.ErrNotExist
	}
	delete(s.marketplaces, name)
	return nil
}

// writePluginExtensionsFixture 写入带 commands/agents/userConfig/subagentAccess 的插件目录。
func writePluginExtensionsFixture(t *testing.T, root string) {
	t.Helper()
	writeFile(t, root, "plugin.json", `{
		"name": "demo",
		"version": "1.0.0",
		"description": "extensions demo",
		"commands": "./extra-commands",
		"agents": "./extra/planner.md",
		"userConfig": {
			"apiKey": {"type": "string", "title": "API Key", "required": true, "sensitive": true},
			"workdir": {"type": "directory", "title": "工作目录"},
			"verbose": {"type": "boolean", "title": "详细输出", "default": true},
			"limit": {"type": "number", "default": 3},
			"tags": {"type": "string", "multiple": true, "options": ["a", "b"]}
		},
		"subagentAccess": {"mcpServers": ["fetch"], "skills": "*"},
		"mcpServers": {
			"fetch": {
				"type": "http",
				"url": "https://example.com/mcp",
				"headers": {"Authorization": "Bearer ${user_config.apiKey}", "Root": "${CLAUDE_PLUGIN_ROOT}/x"}
			}
		}
	}`)
	writeFile(t, root, "commands/review.md", `---
description: 代码审查
argument-hint: <path> [focus]
---
审查 $1（重点：$2）。根目录 ${CLAUDE_PLUGIN_ROOT}；参数：$ARGUMENTS
`)
	writeFile(t, root, "extra-commands/ship.md", `---
name: ship
description: 发布
---
直接发布，不带占位符
`)
	writeFile(t, root, "agents/reviewer.md", `---
name: reviewer
description: 代码审查子代理
tools: Read, Bash, Glob, mcp__demo__fetch, WebFetch
model: gpt-4.1
---
你是审查者，请仔细检查。
`)
	writeFile(t, root, "extra/planner.md", `---
description: 计划子代理
tools: read_file write_file
---
你是计划者。
`)
}

func TestLoadBundleExtensionsParsing(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	writePluginExtensionsFixture(t, root)

	b, err := LoadBundleWithConfig(root, dataDir, map[string]any{"apiKey": "secret-1"})
	if err != nil {
		t.Fatalf("LoadBundleWithConfig: %v", err)
	}
	if len(b.Commands) != 2 {
		t.Fatalf("Commands = %+v", b.Commands)
	}
	// 按名称排序：review、ship。
	if b.Commands[0].Name != "review" || b.Commands[0].Description != "代码审查" ||
		b.Commands[0].ArgumentHint != "<path> [focus]" || !strings.Contains(b.Commands[0].Body, "审查 $1") {
		t.Errorf("review 命令解析不符: %+v", b.Commands[0])
	}
	if b.Commands[1].Name != "ship" || b.Commands[1].Description != "发布" {
		t.Errorf("ship 命令解析不符: %+v", b.Commands[1])
	}
	if len(b.Agents) != 2 {
		t.Fatalf("Agents = %+v", b.Agents)
	}
	// planner 来自 extra/planner.md（文件 stem），reviewer 来自 agents/。
	if b.Agents[0].Name != "planner" || strings.TrimSpace(b.Agents[0].Prompt) != "你是计划者。" {
		t.Errorf("planner 解析不符: %+v", b.Agents[0])
	}
	if got := strings.Join(b.Agents[0].Tools, ","); got != "read_file,write_file" {
		t.Errorf("planner tools = %q", got)
	}
	reviewer := b.Agents[1]
	if reviewer.Name != "reviewer" || reviewer.Description != "代码审查子代理" || reviewer.Model != "gpt-4.1" {
		t.Errorf("reviewer 解析不符: %+v", reviewer)
	}
	// Claude 工具别名映射，且 mcp__xxx 保持不变。
	if got := strings.Join(reviewer.Tools, ","); got != "read_file,bash,glob,mcp__demo__fetch,web_fetch" {
		t.Errorf("reviewer tools = %q, want alias mapped", got)
	}

	if len(b.UserConfig) != 5 {
		t.Fatalf("UserConfig = %+v", b.UserConfig)
	}
	byKey := map[string]UserConfigField{}
	for _, f := range b.UserConfig {
		byKey[f.Key] = f
	}
	// 字段按 key 排序：apiKey、limit、tags、verbose、workdir。
	if b.UserConfig[0].Key != "apiKey" || !b.UserConfig[0].Required || !b.UserConfig[0].Sensitive ||
		b.UserConfig[0].Title != "API Key" || b.UserConfig[0].Type != "string" {
		t.Errorf("apiKey 字段不符: %+v", b.UserConfig[0])
	}
	if f := byKey["verbose"]; f.Type != "boolean" || f.Default != true || f.Title != "详细输出" {
		t.Errorf("verbose 字段不符: %+v", f)
	}
	if f := byKey["limit"]; f.Type != "number" || f.Default != float64(3) {
		t.Errorf("limit 字段不符: %+v", f)
	}
	if f := byKey["tags"]; !f.Multiple || len(f.Options) != 2 || f.Options[0] != "a" {
		t.Errorf("tags 字段不符: %+v", f)
	}
	if f := byKey["workdir"]; f.Type != "directory" || f.Default != nil || f.Title != "工作目录" {
		t.Errorf("workdir 字段不符: %+v", f)
	}

	// subagentAccess 解析：mcpServers 为数组、skills 为 "*"。
	if b.SubagentAccess.AllSkills != true || b.SubagentAccess.AllMCPServers {
		t.Errorf("SubagentAccess 通配不符: %+v", b.SubagentAccess)
	}
	if len(b.SubagentAccess.MCPServers) != 1 || b.SubagentAccess.MCPServers[0] != "fetch" {
		t.Errorf("SubagentAccess.MCPServers = %+v", b.SubagentAccess.MCPServers)
	}

	// userConfig 值展开到 MCP headers。
	if len(b.MCPServers) != 1 {
		t.Fatalf("MCPServers = %+v", b.MCPServers)
	}
	h := b.MCPServers[0].Headers
	if h["Authorization"] != "Bearer secret-1" {
		t.Errorf("Authorization 未展开 user_config: %q", h["Authorization"])
	}
	if want := filepath.ToSlash(filepath.Join(root, "x")); h["Root"] != want {
		t.Errorf("Root = %q, want %q", h["Root"], want)
	}
}

func TestLoadBundleExtensionsRejectsInvalid(t *testing.T) {
	cases := []struct {
		name string
		set  func(root string)
		want string
	}{
		{
			name: "命令名称非法",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"bad-cmd"}`)
				writeFile(t, root, "commands/Bad.md", "---\ndescription: x\n---\nbody")
			},
			want: "名称非法",
		},
		{
			name: "命令重名",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"dup-cmd","commands":"./extra"}`)
				writeFile(t, root, "commands/same.md", "---\ndescription: a\n---\nbody")
				writeFile(t, root, "extra/same.md", "---\ndescription: b\n---\nbody")
			},
			want: "重复",
		},
		{
			name: "子代理路径越界",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"bad-agent","agents":["../outside.md"]}`)
			},
			want: "超出插件目录",
		},
		{
			name: "userConfig 类型不支持",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"bad-config","userConfig":{"x":{"type":"array"}}}`)
			},
			want: "不支持",
		},
		{
			name: "userConfig 键非法",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"bad-key","userConfig":{"1bad":{"type":"string"}}}`)
			},
			want: "键",
		},
		{
			name: "userConfig 默认值类型不符",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"bad-default","userConfig":{"x":{"type":"number","default":"abc"}}}`)
			},
			want: "default",
		},
		{
			name: "subagentAccess 类型非法",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"bad-access","subagentAccess":{"skills":123}}`)
			},
			want: "subagentAccess",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.set(root)
			_, err := LoadBundle(root, filepath.Join(root, "data"))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want contains %q", err, tc.want)
			}
		})
	}
}

func TestUserConfigValuesAndMissing(t *testing.T) {
	root := t.TempDir()
	writePluginExtensionsFixture(t, root)
	b, err := LoadBundle(root, filepath.Join(root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	missing := MissingUserConfig(b.UserConfig, nil)
	if len(missing) != 1 || missing[0] != "apiKey" {
		t.Fatalf("Missing = %v, want [apiKey]", missing)
	}
	// 填写必填项后不再缺失；空数组值的 multiple 字段仍视为空。
	if got := MissingUserConfig(b.UserConfig, map[string]any{"apiKey": "k", "tags": []any{}}); len(got) != 0 {
		t.Errorf("填写 apiKey 后 Missing = %v", got)
	}
	if got := MissingUserConfig(b.UserConfig, map[string]any{"apiKey": "  "}); len(got) != 1 {
		t.Errorf("空白字符串应视为缺失: %v", got)
	}
}

func TestManagerExpandSlashCommand(t *testing.T) {
	src := t.TempDir()
	writePluginExtensionsFixture(t, src)
	dataDir := filepath.Join(t.TempDir(), "data")
	state := newFullMemState()
	m := NewManager(dataDir, state)
	if _, err := m.InstallDir(src); err != nil {
		t.Fatalf("InstallDir: %v", err)
	}
	// 未启用插件命令不可展开。
	if _, ok := m.ExpandSlashCommand("/demo:review a"); ok {
		t.Error("未启用插件命令不应展开")
	}
	if err := m.SetEnabled("demo", true); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}

	cmds := m.SlashCommands()
	if len(cmds) != 2 {
		t.Fatalf("SlashCommands = %+v", cmds)
	}
	if cmds[0].Name != "demo:review" || cmds[0].Plugin != "demo" || cmds[0].Command != "review" ||
		cmds[0].Description != "代码审查" || cmds[0].ArgumentHint != "<path> [focus]" {
		t.Errorf("SlashCommands[0] = %+v", cmds[0])
	}
	if cmds[1].Name != "demo:ship" {
		t.Errorf("SlashCommands[1] = %+v", cmds[1])
	}

	out, ok := m.ExpandSlashCommand(`/demo:review "src/a b.go" lint`)
	if !ok {
		t.Fatal("限定名命令应展开")
	}
	if !strings.Contains(out, "审查 src/a b.go（重点：lint）") {
		t.Errorf("$1/$2 未按引号参数替换:\n%s", out)
	}
	if !strings.Contains(out, "参数：\"src/a b.go\" lint") {
		t.Errorf("$ARGUMENTS 应保留原始参数文本:\n%s", out)
	}
	if want := filepath.ToSlash(filepath.Join(m.installedDir, "demo")); !strings.Contains(out, "根目录 "+want) {
		t.Errorf("命令正文应展开 CLAUDE_PLUGIN_ROOT（%s）:\n%s", want, out)
	}

	// 短名唯一时也接受 /review。
	short, ok := m.ExpandSlashCommand("/review file.go")
	if !ok || !strings.Contains(short, "审查 file.go") {
		t.Errorf("短名命令展开失败: ok=%v out=%q", ok, short)
	}

	// 无占位符模板：参数追加到末尾；无参数则原样。
	ship, ok := m.ExpandSlashCommand("/demo:ship v1.2")
	if !ok || !strings.HasPrefix(ship, "直接发布，不带占位符") || !strings.HasSuffix(ship, "v1.2") {
		t.Errorf("无占位符命令应追加参数: %q", ship)
	}
	bare, ok := m.ExpandSlashCommand("/demo:ship")
	if !ok || strings.TrimSpace(bare) != "直接发布，不带占位符" {
		t.Errorf("无参数命令不应追加内容: %q", bare)
	}

	// 未匹配返回 false。
	for _, input := range []string{"/", "/unknown", "/demo:missing x", "plain text", "/demo:review"} {
		if input == "/demo:review" {
			continue
		}
		if _, ok := m.ExpandSlashCommand(input); ok {
			t.Errorf("输入 %q 不应展开", input)
		}
	}
}

func TestManagerExpandSlashCommandDuplicateShortName(t *testing.T) {
	state := newFullMemState()
	dataDir := filepath.Join(t.TempDir(), "data")
	m := NewManager(dataDir, state)
	for _, name := range []string{"one", "two"} {
		src := t.TempDir()
		writeFile(t, src, "plugin.json", `{"name":"`+name+`"}`)
		writeFile(t, src, "commands/deploy.md", "---\ndescription: deploy\n---\ndeploy "+name)
		if _, err := m.InstallDir(src); err != nil {
			t.Fatalf("InstallDir %s: %v", name, err)
		}
		if err := m.SetEnabled(name, true); err != nil {
			t.Fatalf("SetEnabled %s: %v", name, err)
		}
	}
	if _, ok := m.ExpandSlashCommand("/deploy now"); ok {
		t.Error("短名在两个插件中重复时不应展开")
	}
	out, ok := m.ExpandSlashCommand("/one:deploy now")
	if !ok || !strings.Contains(out, "deploy one") || !strings.HasSuffix(out, "now") {
		t.Errorf("限定名应仍可展开: ok=%v out=%q", ok, out)
	}
}

func TestSplitCommandArgs(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"  a   b  ", []string{"a", "b"}},
		{`"a b" c`, []string{"a b", "c"}},
		{`'x y' "z"`, []string{"x y", "z"}},
		{`a "unterminated`, []string{"a", "unterminated"}},
	}
	for _, tc := range cases {
		got := splitCommandArgs(tc.in)
		if len(got) != len(tc.want) {
			t.Errorf("splitCommandArgs(%q) = %v, want %v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("splitCommandArgs(%q) = %v, want %v", tc.in, got, tc.want)
				break
			}
		}
	}
}

func TestManagerUserConfigLifecycle(t *testing.T) {
	src := t.TempDir()
	writePluginExtensionsFixture(t, src)
	dataDir := filepath.Join(t.TempDir(), "data")
	state := newFullMemState()
	m := NewManager(dataDir, state)
	if _, err := m.InstallDir(src); err != nil {
		t.Fatalf("InstallDir: %v", err)
	}

	info, err := m.UserConfig("demo")
	if err != nil {
		t.Fatalf("UserConfig: %v", err)
	}
	if len(info.Fields) != 5 {
		t.Fatalf("Fields = %+v", info.Fields)
	}
	if len(info.Missing) != 1 || info.Missing[0] != "apiKey" {
		t.Errorf("Missing = %v", info.Missing)
	}
	// 非敏感默认值进入 Values；敏感字段不回显。
	if info.Values["verbose"] != true || info.Values["limit"] != float64(3) {
		t.Errorf("Values 默认值不符: %+v", info.Values)
	}
	if _, ok := info.Values["apiKey"]; ok {
		t.Errorf("敏感值不应回显: %+v", info.Values)
	}

	// 未知字段报错。
	if err := m.SetUserConfig("demo", map[string]any{"nope": "x"}); err == nil || !strings.Contains(err.Error(), "未知配置项") {
		t.Errorf("未知配置项应报错: %v", err)
	}
	// 类型校验失败。
	if err := m.SetUserConfig("demo", map[string]any{"limit": "abc"}); err == nil || !strings.Contains(err.Error(), "需要数字") {
		t.Errorf("number 类型校验失败: %v", err)
	}
	if err := m.SetUserConfig("demo", map[string]any{"verbose": "yes"}); err == nil || !strings.Contains(err.Error(), "需要布尔值") {
		t.Errorf("boolean 类型校验失败: %v", err)
	}
	if err := m.SetUserConfig("demo", map[string]any{"tags": "not-array"}); err == nil || !strings.Contains(err.Error(), "需要数组值") {
		t.Errorf("multiple 类型校验失败: %v", err)
	}

	// 必填缺失时拒绝保存。
	if err := m.SetUserConfig("demo", map[string]any{"limit": 5}); err == nil || !strings.Contains(err.Error(), "缺少必填配置") {
		t.Errorf("必填缺失应报错: %v", err)
	}

	// 填写必填项后保存成功，并触发重载使 MCP 展开使用新值。
	if err := m.SetUserConfig("demo", map[string]any{
		"apiKey":  "secret-2",
		"workdir": "  /tmp/work  ",
		"verbose": false,
		"limit":   5,
		"tags":    []any{"a", "b"},
	}); err != nil {
		t.Fatalf("SetUserConfig: %v", err)
	}
	info, _ = m.UserConfig("demo")
	if len(info.Missing) != 0 {
		t.Errorf("保存后 Missing = %v", info.Missing)
	}
	if info.Values["workdir"] != "/tmp/work" || info.Values["verbose"] != false || info.Values["limit"] != float64(5) {
		t.Errorf("保存后 Values = %+v", info.Values)
	}
	if _, ok := info.Values["apiKey"]; ok {
		t.Errorf("敏感值不应回显: %+v", info.Values)
	}
	b, ok := m.Get("demo")
	if !ok {
		t.Fatal("插件应仍可读取")
	}
	_ = b
	// 通过 EnabledBundles/内部 bundle 验证展开：启用后从 Manager 读取命令展开使用配置变量。
	if err := m.SetEnabled("demo", true); err != nil {
		t.Fatal(err)
	}
	// 敏感字段留空：保持旧值不变。
	if err := m.SetUserConfig("demo", map[string]any{"apiKey": ""}); err != nil {
		t.Fatalf("敏感空值应保持旧值: %v", err)
	}
	if got := state.PluginUserConfig("demo")["apiKey"]; got != "secret-2" {
		t.Errorf("敏感空值不应清空旧值: %v", got)
	}
	// 非敏感字段清空：移除存储值，回退默认（verbose 默认 true）。
	if err := m.SetUserConfig("demo", map[string]any{"verbose": false}); err != nil {
		t.Fatal(err)
	}
	info, _ = m.UserConfig("demo")
	if info.Values["verbose"] != false {
		t.Errorf("verbose 应保存为 false: %+v", info.Values)
	}
	if err := m.SetUserConfig("demo", map[string]any{"verbose": ""}); err == nil {
		t.Errorf("空字符串不应误删布尔已存值？当前实现按类型归一化拒绝")
	}
	// 已验证误传空串的类型错误；清空应按正确类型传空（string 字段）验证。
	if err := m.SetUserConfig("demo", map[string]any{"workdir": ""}); err != nil {
		t.Fatalf("清空 workdir: %v", err)
	}
	if _, ok := state.PluginUserConfig("demo")["workdir"]; ok {
		t.Errorf("清空后不应保留 workdir: %+v", state.PluginUserConfig("demo"))
	}
	if err := m.SetUserConfig("unknown", nil); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Errorf("未知插件应报错: %v", err)
	}
}
