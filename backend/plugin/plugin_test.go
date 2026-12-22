package plugin

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type memState struct {
	enabled map[string]bool
}

func newMemState() *memState { return &memState{enabled: map[string]bool{}} }

func (s *memState) PluginEnabled(name string) bool { return s.enabled[name] }

func (s *memState) SetPluginEnabled(name string, enabled bool) error {
	if enabled {
		s.enabled[name] = true
	} else {
		delete(s.enabled, name)
	}
	return nil
}

// writeFile 在 root 下写入测试文件（自动建目录）。
func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

const validSkillMD = "---\nname: %s\ndescription: test skill\n---\n\nDo the thing.\n"

func TestLoadBundlePortableLayout(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")
	writeFile(t, root, "plugin.json", `{
		"$schema": "https://agent-plugins.org/schemas/1.0.0/plugin.schema.json",
		"name": "my-plugin",
		"version": "1.2.0",
		"description": "demo plugin"
	}`)
	writeFile(t, root, "skills/hello/SKILL.md", strings.Replace(validSkillMD, "%s", "hello", 1))
	writeFile(t, root, "mcp.json", `{
		"mcpServers": {
			"fetch": {
				"type": "stdio",
				"command": "${CLAUDE_PLUGIN_ROOT}/server.sh",
				"args": ["--data", "${CLAUDE_PLUGIN_DATA}/db"],
				"env": {"API_KEY": "abc"}
			},
			"remote": {
				"type": "http",
				"url": "https://example.com/mcp",
				"headers": {"X-Root": "${PLUGIN_ROOT}/x"}
			}
		}
	}`)
	writeFile(t, root, "hooks/hooks.json", `{
		"hooks": {
			"PreToolUse": [
				{"matcher": "bash", "hooks": [{"type": "command", "command": "${CLAUDE_PLUGIN_ROOT}/hooks/guard.sh"}]}
			],
			"Notification": [
				{"hooks": [{"type": "command", "command": "echo ignored"}]}
			],
			"Stop": [
				{"hooks": [{"type": "prompt", "command": "x"}, {"type": "command", "command": "echo done", "timeout": 999}]}
			]
		}
	}`)

	b, err := LoadBundle(root, dataDir)
	if err != nil {
		t.Fatalf("LoadBundle: %v", err)
	}
	if b.Name != "my-plugin" || b.Version != "1.2.0" || b.Description != "demo plugin" {
		t.Fatalf("manifest 归一化结果错误: %+v", b)
	}
	if len(b.Skills) != 1 || b.Skills[0].Name != "hello" {
		t.Fatalf("skills = %+v", b.Skills)
	}
	if b.QualifiedSkill("hello") != "my-plugin:hello" {
		t.Errorf("QualifiedSkill = %q", b.QualifiedSkill("hello"))
	}
	if len(b.MCPServers) != 2 {
		t.Fatalf("MCPServers = %+v", b.MCPServers)
	}
	byName := map[string]MCPServer{}
	for _, s := range b.MCPServers {
		byName[s.Name] = s
	}
	fetch := byName["fetch"]
	if fetch.Transport != "stdio" {
		t.Errorf("fetch transport = %q", fetch.Transport)
	}
	if fetch.Command != filepath.ToSlash(filepath.Join(root, "server.sh")) {
		t.Errorf("fetch command 未展开: %q", fetch.Command)
	}
	if len(fetch.Args) != 2 || fetch.Args[1] != filepath.ToSlash(filepath.Join(dataDir, "db")) {
		t.Errorf("fetch args 未展开: %+v", fetch.Args)
	}
	var gotEnv []string
	gotEnv = append(gotEnv, fetch.Env...)
	envJoined := strings.Join(gotEnv, "|")
	if !strings.Contains(envJoined, "API_KEY=abc") ||
		!strings.Contains(envJoined, "CLAUDE_PLUGIN_ROOT=") ||
		!strings.Contains(envJoined, "CLAUDE_PLUGIN_DATA=") {
		t.Errorf("fetch env = %+v", fetch.Env)
	}
	remote := byName["remote"]
	if remote.Transport != "http" || remote.Headers["X-Root"] != filepath.ToSlash(filepath.Join(root, "x")) {
		t.Errorf("remote = %+v", remote)
	}
	if len(b.Hooks) != 2 {
		t.Fatalf("Hooks = %+v", b.Hooks)
	}
	if b.Hooks[0].Event != "PreToolUse" || !b.Hooks[0].Shell || b.Hooks[0].Matcher != "bash" ||
		b.Hooks[0].Command != filepath.ToSlash(filepath.Join(root, "hooks", "guard.sh")) {
		t.Errorf("PreToolUse hook = %+v", b.Hooks[0])
	}
	if b.Hooks[1].Event != "Stop" || b.Hooks[1].TimeoutSeconds != maxHookTimeoutSeconds {
		t.Errorf("Stop hook = %+v", b.Hooks[1])
	}
	if len(b.Warnings) < 2 {
		t.Errorf("应记录不支持事件/类型警告，got %+v", b.Warnings)
	}
}

func TestLoadBundleClaudeLayoutInline(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".claude-plugin/plugin.json", `{
		"name": "claude-demo",
		"version": "0.1.0",
		"description": "claude style",
		"skills": ["./extra/"],
		"mcpServers": {"svc": {"command": "node", "args": ["${CLAUDE_PLUGIN_ROOT}/svc.js"]}},
		"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "echo done", "timeout": 42}]}]}
	}`)
	writeFile(t, root, "skills/default-skill/SKILL.md", strings.Replace(validSkillMD, "%s", "default-skill", 1))
	writeFile(t, root, "extra/review/SKILL.md", strings.Replace(validSkillMD, "%s", "review", 1))

	b, err := LoadBundle(root, filepath.Join(root, "data"))
	if err != nil {
		t.Fatalf("LoadBundle: %v", err)
	}
	if len(b.Skills) != 2 {
		t.Fatalf("skills 应追加默认与声明目录: %+v", b.Skills)
	}
	if b.Skills[0].Name != "default-skill" || b.Skills[1].Name != "review" {
		t.Errorf("skills = %+v", b.Skills)
	}
	if len(b.MCPServers) != 1 || b.MCPServers[0].Transport != "stdio" {
		t.Fatalf("mcp = %+v", b.MCPServers)
	}
	if len(b.Hooks) != 1 || b.Hooks[0].TimeoutSeconds != 42 || b.Hooks[0].Command != "echo done" {
		t.Fatalf("hooks = %+v", b.Hooks)
	}
}

func TestLoadBundleRejectsInvalid(t *testing.T) {
	skillMD := func(name string) string {
		return strings.Replace(validSkillMD, "%s", name, 1)
	}
	cases := []struct {
		name string
		set  func(root string)
		want string
	}{
		{
			name: "缺少 manifest",
			set:  func(root string) {},
			want: "缺少 manifest",
		},
		{
			name: "非法插件名",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"Bad_Name"}`)
			},
			want: "插件名",
		},
		{
			name: "技能路径越界",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"escape-demo","skills":["../outside"]}`)
			},
			want: "超出插件目录",
		},
		{
			name: "技能名与目录不一致",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"mismatch-demo"}`)
				writeFile(t, root, "skills/foo/SKILL.md", skillMD("bar"))
			},
			want: "不一致",
		},
		{
			name: "插件内技能重名",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"dup-demo","skills":["./more"]}`)
				writeFile(t, root, "skills/same/SKILL.md", skillMD("same"))
				writeFile(t, root, "more/same/SKILL.md", skillMD("same"))
			},
			want: "重名",
		},
		{
			name: "MCP 缺 command",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"bad-mcp","mcpServers":{"s":{"type":"stdio"}}}`)
			},
			want: "缺少 command",
		},
		{
			name: "hook matcher 非法",
			set: func(root string) {
				writeFile(t, root, "plugin.json", `{"name":"bad-hook","hooks":{"PreToolUse":[{"matcher":"[","hooks":[{"type":"command","command":"x"}]}]}}`)
			},
			want: "matcher",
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

func TestManagerInstallEnableRemove(t *testing.T) {
	src := t.TempDir()
	writeFile(t, src, "plugin.json", `{"name":"lifecycle-demo","version":"1.0.0","description":"d"}`)
	writeFile(t, src, "skills/hello/SKILL.md", strings.Replace(validSkillMD, "%s", "hello", 1))

	dataDir := filepath.Join(t.TempDir(), "data")
	state := newMemState()
	m := NewManager(dataDir, state)

	name, err := m.InstallDir(src)
	if err != nil {
		t.Fatalf("InstallDir: %v", err)
	}
	if name != "lifecycle-demo" {
		t.Fatalf("name = %q", name)
	}
	// 安装是缓存副本：改源目录不影响已安装内容。
	writeFile(t, src, "skills/hello/SKILL.md", "changed")
	info, ok := m.Get(name)
	if !ok || info.Enabled || len(info.Skills) != 1 || info.Skills[0] != "hello" {
		t.Fatalf("Get = %+v, ok=%v", info, ok)
	}
	if _, err := m.InstallDir(src); err == nil {
		t.Error("重复安装应报错")
	}
	if err := m.SetEnabled(name, true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	if bs := m.EnabledBundles(); len(bs) != 1 || bs[0].Name != name {
		t.Fatalf("EnabledBundles = %+v", bs)
	}
	if err := m.Remove(name); err == nil {
		t.Error("启用中的插件不应允许直接删除")
	}
	if err := m.SetEnabled(name, false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	if err := m.Remove(name); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, ok := m.Get(name); ok {
		t.Error("删除后仍能查到插件")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "plugins", "installed", name)); !os.IsNotExist(err) {
		t.Errorf("安装目录未清理: %v", err)
	}
}

func writeZip(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip entry %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
}

func TestManagerInstallZipLayoutAndSlip(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "plugin.zip")
	writeZip(t, zipPath, map[string]string{
		"wrapped/plugin.json":        `{"name":"zip-demo","version":"0.2.0"}`,
		"wrapped/skills/hi/SKILL.md": strings.Replace(validSkillMD, "%s", "hi", 1),
	})

	m := NewManager(filepath.Join(dir, "data"), newMemState())
	name, err := m.InstallZip(zipPath)
	if err != nil {
		t.Fatalf("InstallZip: %v", err)
	}
	if name != "zip-demo" {
		t.Fatalf("name = %q", name)
	}
	if info, ok := m.Get(name); !ok || len(info.Skills) != 1 {
		t.Fatalf("Get = %+v ok=%v", info, ok)
	}

	slipPath := filepath.Join(dir, "slip.zip")
	writeZip(t, slipPath, map[string]string{
		"plugin.json": `{"name":"slip-demo"}`,
		"../evil.txt": "evil",
	})
	if _, err := m.InstallZip(slipPath); err == nil || !strings.Contains(err.Error(), "非法路径") {
		t.Fatalf("zip slip 应被拒绝, err=%v", err)
	}
}

// manifest 文件或父目录是链接时拒绝加载，防止借插件根内的 manifest 链接读取根外内容。
func TestLoadBundleRejectsLinkedManifest(t *testing.T) {
	outside := t.TempDir()
	writeFile(t, outside, "plugin.json", `{"name":"outside"}`)

	root := t.TempDir()
	if err := os.Symlink(filepath.Join(outside, "plugin.json"), filepath.Join(root, "plugin.json")); err != nil {
		t.Skipf("当前环境无法创建符号链接：%v", err)
	}
	if _, err := LoadBundle(root, filepath.Join(root, "data")); err == nil || !strings.Contains(err.Error(), "不能是链接") {
		t.Fatalf("manifest 文件链接应被拒绝，err=%v", err)
	}

	rootDirLink := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(rootDirLink, ".claude-plugin")); err != nil {
		t.Skipf("当前环境无法创建符号链接：%v", err)
	}
	if _, err := LoadBundle(rootDirLink, filepath.Join(rootDirLink, "data")); err == nil || !strings.Contains(err.Error(), "不能是链接") {
		t.Fatalf("manifest 目录链接应被拒绝，err=%v", err)
	}

	// 默认 skills 目录若为指向插件根外的链接也必须拒绝。
	skillsRoot := t.TempDir()
	writeFile(t, skillsRoot, "plugin.json", `{"name":"linked-skills"}`)
	outsideSkills := t.TempDir()
	writeFile(t, outsideSkills, "SKILL.md", strings.Replace(validSkillMD, "%s", "skills", 1))
	if err := os.Symlink(outsideSkills, filepath.Join(skillsRoot, "skills")); err != nil {
		t.Skipf("当前环境无法创建符号链接：%v", err)
	}
	if _, err := LoadBundle(skillsRoot, filepath.Join(skillsRoot, "data")); err == nil || !strings.Contains(err.Error(), "不能是链接") {
		t.Fatalf("skills 目录链接应被拒绝，err=%v", err)
	}
}

// Remove 只允许删除 installedDir 下的单级插件目录，路径分隔符/.. 不得逃逸删除其他目录。
func TestManagerRemoveRejectsPathTraversal(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	victim := filepath.Join(dataDir, "plugins", "victim")
	if err := os.MkdirAll(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(victim, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManager(dataDir, newMemState())
	for _, name := range []string{"", ".", "..", "../victim", `..\victim`, filepath.Join(t.TempDir(), "abs")} {
		if err := m.Remove(name); err == nil || !strings.Contains(err.Error(), "非法") {
			t.Errorf("Remove(%q) err = %v, want 非法", name, err)
		}
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("路径遍历不得删除目标目录内容: %v", err)
	}
}

// 模拟插件目录被外部删除后重装同名插件：残留的启用状态必须清除，
// 不能未经确认直接以启用态恢复（否则重启后会执行插件 hooks/MCP）。
func TestManagerReinstallClearsStaleEnabledState(t *testing.T) {
	src := t.TempDir()
	writeFile(t, src, "plugin.json", `{"name":"stale-demo","version":"1.0.0"}`)
	dataDir := filepath.Join(t.TempDir(), "data")
	state := newMemState()
	m := NewManager(dataDir, state)
	if _, err := m.InstallDir(src); err != nil {
		t.Fatalf("InstallDir: %v", err)
	}
	if err := m.SetEnabled("stale-demo", true); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	// 外部删除安装目录但配置里 enabledPlugins 仍残留。
	if err := os.RemoveAll(filepath.Join(m.installedDir, "stale-demo")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.InstallDir(src); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	info, ok := m.Get("stale-demo")
	if !ok || info.Enabled {
		t.Fatalf("重装后应默认停用: info=%+v ok=%v", info, ok)
	}
	if state.PluginEnabled("stale-demo") {
		t.Errorf("残留启用状态未清除: %+v", state.enabled)
	}
}
