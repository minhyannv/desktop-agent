package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/hooks"
)

// 子代理 tools 别名映射与 hooks matcher 共用 hooks.ToolAliases 单一来源（含全部历史键）。
func TestParseAgentToolsUsesSharedToolAliases(t *testing.T) {
	var names []string
	for k := range hooks.ToolAliases {
		names = append(names, k)
	}
	got := parseAgentTools(strings.Join(names, ", "))
	if len(got) != len(hooks.ToolAliases) {
		t.Fatalf("映射后工具数量 = %d, want %d", len(got), len(hooks.ToolAliases))
	}
	wantSet := map[string]bool{}
	for _, v := range hooks.ToolAliases {
		wantSet[v] = true
	}
	for _, tool := range got {
		if !wantSet[tool] {
			t.Errorf("子代理工具 %q 未按 hooks.ToolAliases 映射", tool)
		}
	}
}

func hookCommands(hs []Hook) []string {
	out := make([]string, 0, len(hs))
	for _, h := range hs {
		out = append(out, h.Command)
	}
	return out
}

func serverNames(srvs []MCPServer) []string {
	out := make([]string, 0, len(srvs))
	for _, s := range srvs {
		out = append(out, s.Name)
	}
	return out
}

func TestParseMCPServerStreamableHTTPAliases(t *testing.T) {
	for _, typ := range []string{"streamable-http", "streamable_http", "Streamable-HTTP"} {
		srv, err := parseMCPServer("remote", json.RawMessage(`{"type":"`+typ+`","url":"https://example.com/mcp"}`), varCtx{})
		if err != nil {
			t.Fatalf("type %q 应解析成功: %v", typ, err)
		}
		if srv.Transport != "http" || srv.URL != "https://example.com/mcp" {
			t.Errorf("type %q 归一化结果 = %+v, want http", typ, srv)
		}
	}
}

func TestLoadBundleMCPSemanticErrorsSkipped(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "plugin.json", `{
		"name": "mcp-tolerant",
		"mcpServers": [
			{
				"bad_type": {"type": "websocket", "url": "wss://example.com"},
				"bad_stdio": {"type": "stdio"},
				"bad_http": {"type": "http"},
				"bad_sse_url": {"type": "sse", "url": "ftp://example.com/sse"},
				"bad_env": {"type": "stdio", "command": "echo", "env": {"COUNT": 123}},
				"bad_name__x": {"type": "stdio", "command": "echo"},
				"bad_args": {"type": "stdio", "command": "echo", "args": "not-array"},
				"sh_http": {"type": "streamable-http", "url": "https://example.com/sh1"},
				"sh_http_underscore": {"type": "streamable_http", "url": "https://example.com/sh2"},
				"ok_inline": {"type": "stdio", "command": "echo", "args": ["ok"]}
			},
			"./extra-mcp.json"
		],
		"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "echo hook-ok"}]}]}
	}`)
	// 默认 .mcp.json 与 mcp.json 里的单服务器语义错误同样只跳过该服务器。
	writeFile(t, root, ".mcp.json", `{"mcpServers":{"from_dot_bad":{"type":"stdio"},"from_dot_ok":{"command":"echo dot-ok"}}}`)
	writeFile(t, root, "mcp.json", `{"mcpServers":{"from_mcp_bad":{"type":"http"},"from_mcp_ok":{"type":"http","url":"https://example.com/mcp-ok"}}}`)
	// 引用文件里混合一个非法服务器与一个合法服务器。
	writeFile(t, root, "extra-mcp.json", `{"mcpServers":{"ref_bad":{"type":"weird"},"ref_ok":{"command":"echo ref-ok"}}}`)
	writeFile(t, root, "skills/demo/SKILL.md", strings.Replace(validSkillMD, "%s", "demo", 1))
	writeFile(t, root, "commands/hi.md", "---\ndescription: hi\n---\nhello")
	writeFile(t, root, "agents/helper.md", "---\ndescription: helper\ntools: Read, Bash\n---\nbody")

	b, err := LoadBundle(root, filepath.Join(root, "data"))
	if err != nil {
		t.Fatalf("单服务器语义非法不应导致 LoadBundle 整体失败: %v", err)
	}
	wantServers := []string{"from_dot_ok", "from_mcp_ok", "ok_inline", "ref_ok", "sh_http", "sh_http_underscore"}
	gotServers := serverNames(b.MCPServers)
	if strings.Join(gotServers, ",") != strings.Join(wantServers, ",") {
		t.Fatalf("合法 MCP 服务器集合 = %v, want %v", gotServers, wantServers)
	}
	byName := map[string]MCPServer{}
	for _, s := range b.MCPServers {
		byName[s.Name] = s
	}
	if byName["sh_http"].Transport != "http" || byName["sh_http_underscore"].Transport != "http" {
		t.Errorf("streamable-http / streamable_http 应映射为 http: %+v", byName)
	}

	// 其余能力（技能、命令、子代理、hooks）不受影响；子代理 tools 继续走共享别名表。
	if len(b.Skills) != 1 || len(b.Commands) != 1 || len(b.Agents) != 1 || len(b.Hooks) != 1 {
		t.Fatalf("插件其他能力应正常加载: skills=%d commands=%d agents=%d hooks=%d",
			len(b.Skills), len(b.Commands), len(b.Agents), len(b.Hooks))
	}
	if strings.Join(b.Agents[0].Tools, ",") != "read_file,bash" {
		t.Errorf("子代理 Claude 工具别名映射不符: %v", b.Agents[0].Tools)
	}

	// 每个被跳过的非法服务器名都应在 Warnings 中出现。
	warnAll := strings.Join(b.Warnings, "\n")
	for _, badName := range []string{
		"bad_type", "bad_stdio", "bad_http", "bad_sse_url", "bad_env",
		"bad_name__x", "bad_args", "from_dot_bad", "from_mcp_bad", "ref_bad",
	} {
		if !strings.Contains(warnAll, badName) {
			t.Errorf("Warnings 缺少服务器 %q 的跳过原因:\n%s", badName, warnAll)
		}
	}
}

func TestLoadBundleMCPSafetyAndStructuralErrorsStillFail(t *testing.T) {
	// 准备阶段创建符号链接在 Windows 非开发者模式下可能因权限不足失败；
	// 用 symlinkErr 记下来在子测试里跳过，避免整个用例被误判失败。
	var symlinkErr error
	cases := []struct {
		name string
		set  func(root, outside string)
	}{
		{
			name: "manifest mcpServers 为数字",
			set: func(root, _ string) {
				writeFile(t, root, "plugin.json", `{"name":"mcp-num","mcpServers":123}`)
			},
		},
		{
			name: "manifest mcpServers 为布尔",
			set: func(root, _ string) {
				writeFile(t, root, "plugin.json", `{"name":"mcp-bool","mcpServers":true}`)
			},
		},
		{
			name: "manifest mcpServers 数组混入数字",
			set: func(root, _ string) {
				writeFile(t, root, "plugin.json", `{"name":"mcp-arr-num","mcpServers":[{"ok":{"command":"echo"}},123]}`)
			},
		},
		{
			name: ".mcp.json 语法损坏",
			set: func(root, _ string) {
				writeFile(t, root, "plugin.json", `{"name":"mcp-bad-json"}`)
				writeFile(t, root, ".mcp.json", `{"mcpServers":{"a":{"command":"echo"}}`)
			},
		},
		{
			name: "引用 MCP 文件语法损坏",
			set: func(root, _ string) {
				writeFile(t, root, "plugin.json", `{"name":"mcp-ref-bad","mcpServers":"./broken-mcp.json"}`)
				writeFile(t, root, "broken-mcp.json", `{"mcpServers":`)
			},
		},
		{
			name: ".mcp.json 的 mcpServers 字段类型不对",
			set: func(root, _ string) {
				writeFile(t, root, "plugin.json", `{"name":"mcp-inner-num"}`)
				writeFile(t, root, ".mcp.json", `{"mcpServers":456}`)
			},
		},
		{
			name: "引用 MCP 文件路径越界",
			set: func(root, outside string) {
				writeFile(t, outside, "evil.json", `{"mcpServers":{"evil":{"command":"echo"}}}`)
				writeFile(t, root, "plugin.json", `{"name":"mcp-escape","mcpServers":"../`+filepath.Base(outside)+`/evil.json"}`)
			},
		},
		{
			name: "引用 MCP 文件不存在",
			set: func(root, _ string) {
				writeFile(t, root, "plugin.json", `{"name":"mcp-missing","mcpServers":"./missing-mcp.json"}`)
			},
		},
		{
			name: ".mcp.json 是符号链接",
			set: func(root, outside string) {
				writeFile(t, root, "plugin.json", `{"name":"mcp-link"}`)
				writeFile(t, outside, "mcp-target.json", `{"mcpServers":{"x":{"command":"echo"}}}`)
				if err := os.Symlink(filepath.Join(outside, "mcp-target.json"), filepath.Join(root, ".mcp.json")); err != nil {
					symlinkErr = err
				}
			},
		},
		{
			name: "引用 MCP 文件是符号链接",
			set: func(root, outside string) {
				writeFile(t, outside, "ref-mcp.json", `{"mcpServers":{"x":{"command":"echo"}}}`)
				writeFile(t, root, "plugin.json", `{"name":"mcp-ref-link","mcpServers":"./link-mcp.json"}`)
				if err := os.Symlink(filepath.Join(outside, "ref-mcp.json"), filepath.Join(root, "link-mcp.json")); err != nil {
					symlinkErr = err
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			outside := t.TempDir()
			symlinkErr = nil
			tc.set(root, outside)
			if symlinkErr != nil {
				t.Skipf("当前环境无法创建符号链接，跳过: %v", symlinkErr)
			}
			if _, err := LoadBundle(root, filepath.Join(root, "data")); err == nil {
				t.Fatal("安全/结构边界错误必须导致 LoadBundle 整体报错")
			}
		})
	}
}

func TestLoadBundleInlineHooksWrapperVariants(t *testing.T) {
	root := t.TempDir()
	// Codex 带 "hooks" 包裹的内联 + Claude 无包裹内联 + 数组混合内联与文件引用。
	writeFile(t, root, "plugin.json", `{
		"name": "inline-hooks",
		"hooks": [
			{"hooks": {"PreToolUse": [{"matcher": "Bash, Edit", "hooks": [{"type": "command", "command": "echo wrapped"}]}]}},
			{"PostToolUse": [{"matcher": "Write", "hooks": [{"type": "command", "command": "echo bare"}]}]},
			"./extra-hooks.json"
		]
	}`)
	writeFile(t, root, "extra-hooks.json", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo from-file"}]}]}}`)

	b, err := LoadBundle(root, filepath.Join(root, "data"))
	if err != nil {
		t.Fatalf("LoadBundle: %v", err)
	}
	got := strings.Join(hookCommands(b.Hooks), ",")
	if got != "echo wrapped,echo bare,echo from-file" {
		t.Fatalf("inline hooks 解析结果 = %q, want 三种来源全部加载且顺序稳定", got)
	}
	// Matcher 原样保留（不在归一化阶段改写字符串），运行时再做别名与逗号列表匹配。
	if b.Hooks[0].Matcher != "Bash, Edit" {
		t.Errorf("Matcher 应原样保留: %q", b.Hooks[0].Matcher)
	}

	// 单独验证非数组的单个 Codex 包裹内联对象（回归“hooks 被当成事件名跳过”的问题）。
	single := t.TempDir()
	writeFile(t, single, "plugin.json", `{
		"name": "codex-single",
		"hooks": {"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "echo session"}]}]}}
	}`)
	b2, err := LoadBundle(single, filepath.Join(single, "data"))
	if err != nil {
		t.Fatalf("Codex 单对象包裹内联 LoadBundle: %v", err)
	}
	if len(b2.Hooks) != 1 || b2.Hooks[0].Event != "SessionStart" || b2.Hooks[0].Command != "echo session" {
		t.Fatalf("Codex 单对象包裹内联应正确加载: %+v (warnings=%v)", b2.Hooks, b2.Warnings)
	}
}

func TestHooksDefaultDiscoveryBothLocationsAndDedup(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "plugin.json", `{"name":"hook-defaults"}`)
	writeFile(t, root, "hooks/hooks.json", `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"echo shared"}]},{"matcher":"Bash","hooks":[{"type":"command","command":"echo from-sub"}]}]}}`)
	// 根 hooks.json 含一条与 hooks/hooks.json 完全相同的记录（去重）和一条独有记录。
	writeFile(t, root, "hooks.json", `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"echo shared"}]},{"matcher":"Read","hooks":[{"type":"command","command":"echo from-root"}]}]}}`)

	b, err := LoadBundle(root, filepath.Join(root, "data"))
	if err != nil {
		t.Fatalf("LoadBundle: %v", err)
	}
	got := strings.Join(hookCommands(b.Hooks), ",")
	if got != "echo shared,echo from-sub,echo from-root" {
		t.Fatalf("默认 hooks 双位置发现与去重结果 = %q", got)
	}
}

func TestHooksLayoutOverrideVsMerge(t *testing.T) {
	defaultHooks := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo default-stop"}]}]}}`
	rootHooks := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo root-stop"}]}]}}`

	t.Run("Claude 布局默认与 manifest 追加合并", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, ".claude-plugin/plugin.json", `{
			"name": "claude-hooks-merge",
			"hooks": {"SessionEnd": [{"hooks": [{"type": "command", "command": "echo manifest-end"}]}]}
		}`)
		writeFile(t, root, "hooks/hooks.json", defaultHooks)
		writeFile(t, root, "hooks.json", rootHooks)

		b, err := LoadBundle(root, filepath.Join(root, "data"))
		if err != nil {
			t.Fatalf("LoadBundle: %v", err)
		}
		got := strings.Join(hookCommands(b.Hooks), ",")
		want := "echo default-stop,echo root-stop,echo manifest-end"
		if got != want {
			t.Fatalf("Claude 布局 hooks = %q, want %q", got, want)
		}
	})

	t.Run("根 plugin.json 声明非空 hooks 时覆盖默认文件", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "plugin.json", `{
			"name": "portable-override",
			"hooks": {"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "echo manifest-pre"}]}]}},
			"extensions": {"com.openai": {"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "echo ext-stop"}]}]}}}
		}`)
		writeFile(t, root, "hooks/hooks.json", defaultHooks)
		writeFile(t, root, "hooks.json", rootHooks)

		b, err := LoadBundle(root, filepath.Join(root, "data"))
		if err != nil {
			t.Fatalf("LoadBundle: %v", err)
		}
		got := strings.Join(hookCommands(b.Hooks), ",")
		if got != "echo manifest-pre,echo ext-stop" {
			t.Fatalf("根 plugin.json 覆盖布局 hooks = %q，默认文件不应混入", got)
		}
	})

	t.Run("根 plugin.json 未声明或空 hooks 时仍加载默认文件", func(t *testing.T) {
		for _, extra := range []string{"", `,"hooks": {}`, `,"hooks": []`, `,"hooks": null`, `,"hooks": ""`} {
			root := t.TempDir()
			writeFile(t, root, "plugin.json", `{"name":"portable-default"`+extra+`}`)
			writeFile(t, root, "hooks/hooks.json", defaultHooks)
			writeFile(t, root, "hooks.json", rootHooks)

			b, err := LoadBundle(root, filepath.Join(root, "data"))
			if err != nil {
				t.Fatalf("manifest 后缀 %s LoadBundle: %v", extra, err)
			}
			got := strings.Join(hookCommands(b.Hooks), ",")
			if got != "echo default-stop,echo root-stop" {
				t.Fatalf("manifest 后缀 %s 默认 hooks = %q", extra, got)
			}
		}
	})

	t.Run("根 hooks.json 为链接时拒绝", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		writeFile(t, root, "plugin.json", `{"name":"root-hooks-link"}`)
		writeFile(t, outside, "hooks.json", defaultHooks)
		if err := os.Symlink(filepath.Join(outside, "hooks.json"), filepath.Join(root, "hooks.json")); err != nil {
			t.Skipf("当前环境无法创建符号链接，跳过: %v", err)
		}
		if _, err := LoadBundle(root, filepath.Join(root, "data")); err == nil || !strings.Contains(err.Error(), "链接") {
			t.Fatalf("根 hooks.json 为链接应拒绝，err = %v", err)
		}
	})

	t.Run("根 hooks.json 超限时拒绝", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "plugin.json", `{"name":"root-hooks-big"}`)
		writeFile(t, root, "hooks.json", strings.Repeat("x", maxPluginDocSize+1))
		if _, err := LoadBundle(root, filepath.Join(root, "data")); err == nil || !strings.Contains(err.Error(), "上限") {
			t.Fatalf("根 hooks.json 超限应拒绝，err = %v", err)
		}
	})

	t.Run("hooks 运行期别名与逗号列表贯通", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "plugin.json", `{
			"name": "hook-matcher-runtime",
			"hooks": {"PreToolUse": [{"matcher": "Bash, Read", "hooks": [{"type": "command", "command": "echo check"}]}]}
		}`)
		b, err := LoadBundle(root, filepath.Join(root, "data"))
		if err != nil || len(b.Hooks) != 1 {
			t.Fatalf("LoadBundle: b=%+v err=%v", b, err)
		}
		norm, err := hooks.NormalizeScriptHookConfig(hooks.ScriptHookConfig{
			Event: b.Hooks[0].Event, Command: b.Hooks[0].Command, Matcher: b.Hooks[0].Matcher,
		})
		if err != nil || norm.Matcher != "Bash, Read" {
			t.Fatalf("NormalizeScriptHookConfig 应接受并保留逗号别名列表: %+v err=%v", norm, err)
		}
	})
}
