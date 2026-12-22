package backend

import (
	"testing"

	"desktop-agent/backend/config"
)

// 门面自定义子代理 CRUD：校验、落盘、重启恢复与删除。
func TestSubagentFacadeCRUD(t *testing.T) {
	dataDir := t.TempDir()
	sys, cfg, _ := newPluginFacadeSys(t, dataDir)
	if got := sys.ListSubagents(); len(got) != 0 {
		t.Fatalf("初始应无自定义子代理: %+v", got)
	}
	def := SubagentDef{
		Name:        "reviewer",
		Description: "代码审查",
		Model:       "m-override",
		Tools:       []string{"read_file"},
		Prompt:      "你是审查者。",
		MCPServers:  []string{"demo__fetch"},
		Skills:      []string{"alpha:hello"},
	}
	if err := sys.SaveSubagent(def); err != nil {
		t.Fatalf("SaveSubagent: %v", err)
	}
	list := sys.ListSubagents()
	if len(list) != 1 || list[0].Name != "reviewer" || list[0].Model != "m-override" {
		t.Fatalf("ListSubagents = %+v", list)
	}
	reloaded := config.LoadConfigFrom(cfg.Path()).Subagents()
	if len(reloaded) != 1 || reloaded[0].Name != "reviewer" || len(reloaded[0].Skills) != 1 {
		t.Errorf("重启持久化结果不符: %+v", reloaded)
	}
	if err := sys.SaveSubagent(SubagentDef{Name: "Bad_Name"}); err == nil {
		t.Error("非法名称应被拒绝")
	}
	if len(sys.ListSubagents()) != 1 {
		t.Error("校验失败不应改动已有定义")
	}
	if err := sys.DeleteSubagent("reviewer"); err != nil {
		t.Fatalf("DeleteSubagent: %v", err)
	}
	if len(sys.ListSubagents()) != 0 || len(config.LoadConfigFrom(cfg.Path()).Subagents()) != 0 {
		t.Error("删除后应无定义")
	}
	if err := sys.DeleteSubagent("missing"); err == nil {
		t.Error("删除缺失子代理应报错")
	}
}
