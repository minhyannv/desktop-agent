package backend

import (
	"testing"
)

// 设置页与权限页必须覆盖仅主 Agent 注册的工具（记忆读写、ask_user），
// 否则用户无法在界面开关记忆工具或配置审批模式。
func TestFacadeListsMainOnlyTools(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)

	byName := make(map[string]ToolInfo)
	for _, info := range sys.ListTools() {
		byName[info.Name] = info
	}
	for _, name := range []string{"memory_write", "memory_read", "ask_user", "save_artifact", "load_artifact", "list_artifacts", "list_artifact_versions", "delete_artifact"} {
		if _, ok := byName[name]; !ok {
			t.Errorf("ListTools 缺少主 Agent 专属或按会话绑定的工具 %q", name)
		}
	}
	if len(byName) != 27 {
		t.Errorf("ListTools 工具数 = %d, want 27（新增工具需同步断言）", len(byName))
	}

	permNames := make(map[string]bool)
	for _, name := range sys.Permissions().ToolNames {
		permNames[name] = true
	}
	for _, name := range []string{"memory_write", "memory_read"} {
		if !permNames[name] {
			t.Errorf("Permissions.ToolNames 缺少 %q", name)
		}
	}
	if permNames["ask_user"] {
		t.Error("ask_user 应继续排除在可配置审批工具之外")
	}
}

// 记忆总开关：默认开启，关闭后读写全部短路，重新开启恢复。
func TestFacadeMemoryToggle(t *testing.T) {
	sys := newFacadeTestSystem(t, nil)
	if !sys.MemoryEnabled() || !sys.Config().MemoryEnabled {
		t.Fatal("记忆功能默认应开启")
	}
	const content = "- 项目约定：接口命名统一使用驼峰风格"
	if err := sys.WriteMemory(content); err != nil {
		t.Fatalf("WriteMemory: %v", err)
	}
	if err := sys.SetMemoryEnabled(false); err != nil {
		t.Fatalf("SetMemoryEnabled(false): %v", err)
	}
	if sys.MemoryEnabled() || sys.Config().MemoryEnabled {
		t.Error("关闭后 MemoryEnabled 应为 false")
	}
	if got := sys.GetMemory(); got != "" {
		t.Error("关闭后 GetMemory 应为空")
	}
	if err := sys.WriteMemory("新"); err == nil {
		t.Error("关闭后 WriteMemory 应报错")
	}

	if err := sys.SetMemoryEnabled(true); err != nil {
		t.Fatalf("SetMemoryEnabled(true): %v", err)
	}
	if got := sys.GetMemory(); got != content {
		t.Errorf("重新开启后应恢复读取: %q", got)
	}
}
