package backend

import (
	"testing"
)

// 设置页与权限页必须覆盖仅主 Agent 注册的工具（记忆读写/搜索、ask_user），
// 否则用户无法在界面开关记忆工具或配置审批模式。
func TestFacadeListsMainOnlyTools(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)

	byName := make(map[string]ToolInfo)
	for _, info := range sys.ListTools() {
		byName[info.Name] = info
	}
	for _, name := range []string{"memory_write", "memory_read", "memory_search", "ask_user"} {
		if _, ok := byName[name]; !ok {
			t.Errorf("ListTools 缺少主 Agent 专属工具 %q", name)
		}
	}
	if len(byName) != 25 {
		t.Errorf("ListTools 工具数 = %d, want 25（新增工具需同步断言）", len(byName))
	}

	permNames := make(map[string]bool)
	for _, name := range sys.Permissions().ToolNames {
		permNames[name] = true
	}
	for _, name := range []string{"memory_write", "memory_read", "memory_search"} {
		if !permNames[name] {
			t.Errorf("Permissions.ToolNames 缺少 %q", name)
		}
	}
	if permNames["ask_user"] {
		t.Error("ask_user 应继续排除在可配置审批工具之外")
	}
}

// 记忆总开关：默认开启，关闭后读写与搜索全部短路，重新开启恢复；搜索走宽松全文检索。
func TestFacadeMemoryToggleAndSearch(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	if !sys.MemoryEnabled() || !sys.Config().MemoryEnabled {
		t.Fatal("记忆功能默认应开启")
	}
	if err := sys.WriteMemory("项目约定", "接口命名统一使用驼峰风格"); err != nil {
		t.Fatalf("WriteMemory: %v", err)
	}
	// 正文关键词（非标题）也能被全文搜索命中。
	if hits := sys.SearchMemories("驼峰"); len(hits) != 1 || hits[0].Title != "项目约定" || hits[0].UpdatedAt == 0 {
		t.Fatalf("SearchMemories = %+v", hits)
	}

	if err := sys.SetMemoryEnabled(false); err != nil {
		t.Fatalf("SetMemoryEnabled(false): %v", err)
	}
	if sys.MemoryEnabled() || sys.Config().MemoryEnabled {
		t.Error("关闭后 MemoryEnabled 应为 false")
	}
	if hits := sys.SearchMemories("驼峰"); len(hits) != 0 {
		t.Errorf("关闭后 SearchMemories 应为空: %+v", hits)
	}
	if _, ok := sys.GetMemory("项目约定"); ok {
		t.Error("关闭后 GetMemory 应失败")
	}
	if err := sys.WriteMemory("新", "x"); err == nil {
		t.Error("关闭后 WriteMemory 应报错")
	}

	if err := sys.SetMemoryEnabled(true); err != nil {
		t.Fatalf("SetMemoryEnabled(true): %v", err)
	}
	if hits := sys.SearchMemories("驼峰"); len(hits) != 1 {
		t.Errorf("重新开启后应恢复搜索: %+v", hits)
	}
}
