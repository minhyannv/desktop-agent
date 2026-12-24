package frontend

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"desktop-agent/backend"
)

// 记忆页搜索走后端全文搜索（标题+正文），命中结果正常渲染并记录查询词。
func TestMemoryViewFullTextSearch(t *testing.T) {
	app, fake := newTestApp("memory")
	fake.memories = []backend.MemorySummary{{Title: "项目约定", Preview: "接口命名规范"}}
	fake.memorySearchHits = []backend.MemorySummary{{
		Title: "项目约定", Preview: "接口命名统一使用驼峰风格", UpdatedAt: 1700000000,
	}}
	app.snapshots.memories = fake.memories
	app.lists.memSearch = "驼峰"
	app.ensureMemorySearch("驼峰")

	tt := ui.NewTester(app.view, 1000, 700)
	if fake.memorySearchQuery != "驼峰" {
		t.Fatalf("SearchMemories 查询词 = %q, want 驼峰", fake.memorySearchQuery)
	}
	expectLabel(t, tt, "接口命名统一使用驼峰风格", true)
}

// 记忆总开关关闭时记忆页展示停用提示。
func TestMemoryViewShowsDisabledBanner(t *testing.T) {
	app, fake := newTestApp("memory")
	fake.memories = []backend.MemorySummary{{Title: "偏好", Preview: "正文"}}
	app.snapshots.memories = fake.memories
	app.snapshots.memoryEnabled = false

	tt := ui.NewTester(app.view, 1000, 700)
	expectLabel(t, tt, "记忆功能已关闭", true)
	expectLabel(t, tt, "自动注入与记忆读写工具均已停用；可在「设置 → 审批与安全」中重新启用。", true)
}

// 设置页记忆开关保存：调用后端并更新状态与提示回执。
func TestSettingsMemoryToggleSaves(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.MemoryEnabled = true
	app.settings.cfg = &backend.ConfigInfo{MemoryEnabled: true}
	app.settings.memEnabledDraft = false

	app.saveMemoryEnabled()
	if !fake.memDisabled {
		t.Fatal("保存关闭后 fake 记忆开关应为关闭")
	}
	if app.settings.memStatus == "" || !app.settings.memStatusOK {
		t.Errorf("保存回执 = %q ok=%v", app.settings.memStatus, app.settings.memStatusOK)
	}
	if fake.cfg.MemoryEnabled {
		t.Error("设置快照缓存未同步关闭状态")
	}
}

// 记忆设置面板在「审批与安全」分组可见。
func TestSettingsMemoryPanelVisible(t *testing.T) {
	app, fake := newTestApp("settings")
	fake.cfg.MemoryEnabled = true
	app.settings.tab = 4
	app.openSettings()

	tt := ui.NewTester(app.view, 1000, 800)
	expectLabel(t, tt, "跨会话记忆", true)
	if strings.TrimSpace(app.settings.memStatus) != "" {
		t.Errorf("初始不应有保存回执: %q", app.settings.memStatus)
	}
}
