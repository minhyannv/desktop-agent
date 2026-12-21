package tools

import (
	"context"
	"strings"
	"testing"
)

// plainSpawner 仅实现 SubagentSpawner（不支持具名子代理）。
type plainSpawner struct {
	desc string
	ctx  context.Context
}

func (p *plainSpawner) SpawnSubagent(ctx context.Context, description string) string {
	p.ctx, p.desc = ctx, description
	return "plain summary"
}

// namedSpawner 同时实现 NamedSubagentSpawner。
type namedSpawner struct {
	plainSpawner
	agentType string
}

func (n *namedSpawner) SpawnNamedSubagent(ctx context.Context, agentType, description string) string {
	n.ctx, n.desc, n.agentType = ctx, description, agentType
	return "named summary"
}

// spawn_subagent 支持可选 subagent_type：省略走默认子代理，提供时要求启动器实现
// NamedSubagentSpawner；缺失 description 或非法参数不启动子代理。
func TestSpawnSubagentToolSubagentType(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxKeyForTest{}, "v")

	plain := &plainSpawner{}
	tool := NewSpawnSubagentTool(plain)
	out, status := tool.ExecuteWithContext(ctx, `{"description":"find bug"}`)
	if status != ToolStatusSuccess || out != "plain summary" {
		t.Fatalf("默认子代理结果不符: status=%v out=%q", status, out)
	}
	if plain.desc != "find bug" || plain.ctx != ctx {
		t.Errorf("默认子代理参数/ctx 未传递: desc=%q ctx=%v", plain.desc, plain.ctx)
	}
	out, status = tool.ExecuteWithContext(ctx, `{"description":"find bug","subagent_type":"demo:reviewer"}`)
	if status != ToolStatusError || !strings.Contains(out, "subagent_type is not supported by this runner") {
		t.Errorf("不支持的 runner 应返回错误: status=%v out=%q", status, out)
	}

	named := &namedSpawner{}
	namedTool := NewSpawnSubagentTool(named)
	out, status = namedTool.ExecuteWithContext(ctx, `{"description":"审查代码","subagent_type":"demo:reviewer"}`)
	if status != ToolStatusSuccess || out != "named summary" {
		t.Fatalf("具名子代理结果不符: status=%v out=%q", status, out)
	}
	if named.agentType != "demo:reviewer" || named.desc != "审查代码" || named.ctx != ctx {
		t.Errorf("具名子代理参数/ctx 未传递: type=%q desc=%q", named.agentType, named.desc)
	}
	// 空白 subagent_type 视为省略，走默认子代理。
	out, status = namedTool.ExecuteWithContext(ctx, `{"description":"默认路径","subagent_type":"   "}`)
	if status != ToolStatusSuccess || out != "plain summary" || named.agentType != "demo:reviewer" {
		t.Errorf("空白 subagent_type 应回退默认: status=%v out=%q type=%q", status, out, named.agentType)
	}

	// 缺少 description 不启动子代理。
	before := named.desc
	out, status = namedTool.ExecuteWithContext(ctx, `{"description":"   ","subagent_type":"demo:reviewer"}`)
	if status != ToolStatusError || !strings.Contains(out, "description") || named.desc != before {
		t.Errorf("空描述应报错: status=%v out=%q", status, out)
	}
	out, status = namedTool.ExecuteWithContext(ctx, `{bad json`)
	if status != ToolStatusError || out == "" {
		t.Errorf("非法 JSON 应报错: status=%v out=%q", status, out)
	}
}

type ctxKeyForTest struct{}
