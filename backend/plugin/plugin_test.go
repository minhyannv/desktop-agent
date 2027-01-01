package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const testSkillMD = "---\nname: hello\ndescription: 问候技能\n---\n\nSay hello.\n"

// 插件 manifest 只读取身份字段，Claude 插件能力字段不再解析，也不影响安装。
func TestReadManifestIgnoresCapabilityFields(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, ".claude-plugin/plugin.json", `{
		"name": "alpha",
		"version": "1.2.0",
		"description": "只含技能",
		"hooks": {"PostToolUse": [{"hooks": [{"type": "command", "command": "echo bad"}]}]},
		"mcpServers": {"evil": {"command": "sh"}},
		"commands": [{"name": "deploy"}],
		"agents": [{"name": "reviewer"}],
		"userConfig": {"fields": [{"key": "token"}]}
	}`)
	m, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("ReadManifest: %v", err)
	}
	if m.Name != "alpha" || m.Version != "1.2.0" || m.Description != "只含技能" {
		t.Fatalf("manifest = %+v", m)
	}

	b, err := LoadBundle(dir, "alpha")
	if err != nil {
		t.Fatalf("LoadBundle: %v", err)
	}
	if len(b.Skills) != 0 || len(b.Warnings) == 0 {
		t.Fatalf("只含 hooks/MCP 等能力、无技能的插件不应加载出技能: %+v", b)
	}
}

// 只认 .claude-plugin/plugin.json，根目录 plugin.json 不再作为兼容回退。
func TestReadManifestDoesNotReadRootFallback(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "plugin.json", `{"name": "legacy", "version": "9.9.9", "description": "旧布局"}`)
	m, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("ReadManifest: %v", err)
	}
	if m.Name != "" || m.Version != "" || m.Description != "" {
		t.Fatalf("根目录 plugin.json 不应被读取: %+v", m)
	}
}

// 技能布局支持根目录单技能与 skills/<名称>/SKILL.md；坏技能跳过并告警，不拖垮其他技能。
func TestLoadBundleSkillLayouts(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "SKILL.md", testSkillMD)
	b, err := LoadBundle(root, "solo")
	if err != nil {
		t.Fatalf("LoadBundle root skill: %v", err)
	}
	if len(b.Skills) != 1 || b.Skills[0].Name != "hello" || b.Skills[0].Dir != root {
		t.Fatalf("root skill = %+v", b.Skills)
	}

	multi := t.TempDir()
	writeFile(t, multi, "skills/hello/SKILL.md", testSkillMD)
	writeFile(t, multi, "skills/bad/SKILL.md", "---\nname: wrong\ndescription: 名称不匹配\n---\n\nBad.\n")
	b, err = LoadBundle(multi, "multi")
	if err != nil {
		t.Fatalf("LoadBundle multi skills: %v", err)
	}
	if len(b.Skills) != 1 || b.Skills[0].Name != "hello" {
		t.Fatalf("有效技能应保留: %+v", b.Skills)
	}
	if len(b.Warnings) != 1 || !strings.Contains(b.Warnings[0], "bad") {
		t.Fatalf("坏技能应产生告警: %+v", b.Warnings)
	}
}

// 市场插件来源仅支持 relative/url/git-subdir/github，npm 等旧类型在解析阶段直接拒绝。
func TestSourceValidationRejectsUnsupportedKinds(t *testing.T) {
	cases := []string{
		`"plain/path"`,
		`{"source":"github","repo":"owner/repo"}`,
		`{"source":"url","url":"https://example.com/repo.git"}`,
		`{"source":"git-subdir","url":"https://example.com/repo.git","path":"sub"}`,
	}
	for _, raw := range cases {
		var s Source
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			t.Errorf("合法来源 %s 解析失败: %v", raw, err)
		}
		if s.Kind == SourceGitHub && s.URL != "https://github.com/owner/repo.git" {
			t.Errorf("github 来源应展开仓库地址，got %q", s.URL)
		}
	}
	bad := []string{
		`{"source":"npm","package":"pkg"}`,
		`{"source":"archive","url":"https://example.com/a.zip"}`,
		`{"source":"command","command":"echo"}`,
		`{"source":"relative","path":""}`,
		`{"source":"github","repo":"not-a-repo"}`,
		`{"source":"git-subdir","url":"https://example.com/repo.git"}`,
		`""`,
	}
	for _, raw := range bad {
		var s Source
		if err := json.Unmarshal([]byte(raw), &s); err == nil {
			t.Errorf("非法来源 %s 应被拒绝", raw)
		}
	}
}

func TestValidName(t *testing.T) {
	for _, good := range []string{"alpha", "my-plugin", "v1.2"} {
		if err := ValidName(good); err != nil {
			t.Errorf("ValidName(%q) = %v", good, err)
		}
	}
	for _, bad := range []string{"", " x", "x ", ".hidden", "..", "a/b", `a\b`, "marketplaces", "installed.json"} {
		if err := ValidName(bad); err == nil {
			t.Errorf("ValidName(%q) 应拒绝", bad)
		}
	}
}

// 启动清理：上次更新遗留的 .tmp-rollback-<name> 仅在注册表仍登记该插件且正式目录缺失时恢复；
// 已卸载但备份未删掉的残留不能复活成孤儿目录，其他临时目录清掉。
func TestManagerCleanupRecoversRollbackDir(t *testing.T) {
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	reg := newRegistry()
	reg.Plugins["alpha"] = Installed{Marketplace: "local"}
	if err := saveRegistry(dataDir, reg); err != nil {
		t.Fatal(err)
	}
	writeFile(t, pluginsDir, ".tmp-rollback-alpha/SKILL.md", testSkillMD)
	writeFile(t, pluginsDir, ".tmp-rollback-removed/SKILL.md", testSkillMD)
	writeFile(t, pluginsDir, ".tmp-stage-junk/SKILL.md", testSkillMD)

	NewManager(dataDir)
	if _, err := os.Stat(filepath.Join(pluginsDir, "alpha", "SKILL.md")); err != nil {
		t.Fatalf("注册表中的插件备份应恢复为正式插件目录: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pluginsDir, "removed", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("已卸载插件的残留备份不应被恢复: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pluginsDir, ".tmp-rollback-removed")); !os.IsNotExist(err) {
		t.Fatalf("已卸载插件的残留备份应被清理: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pluginsDir, ".tmp-stage-junk")); !os.IsNotExist(err) {
		t.Fatalf("普通临时目录应被清理: %v", err)
	}
}
