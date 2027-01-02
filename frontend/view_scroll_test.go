package frontend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 所有内部滚动区域都必须使用标准 scrollView/scrollList 包装（统一预留右侧滚动条 gutter），
// 禁止在业务代码里直接调用 components.ScrollView 或 components.List，避免新增弹窗/页面
// 再次被覆盖式滚动条压住内容，或各页面滚动条与内容边缘相对位置不一致。
func TestScrollViewsUseStandardGutter(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("列举前端源码失败: %v", err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "view_page.go" {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", name, err)
		}
		if strings.Contains(string(raw), "components.ScrollView(") {
			t.Errorf("%s 直接调用 components.ScrollView，请改用标准 scrollView 包装", name)
		}
		if strings.Contains(string(raw), "components.List(") {
			t.Errorf("%s 直接调用 components.List，请改用标准 scrollList 包装", name)
		}
	}

	// 标准包装本身必须保留右侧滚动条 gutter（主题 ScrollbarWidth=8，gutter=14）。
	raw, err := os.ReadFile("view_page.go")
	if err != nil {
		t.Fatalf("读取 view_page.go 失败: %v", err)
	}
	if !strings.Contains(string(raw), "components.ScrollView(c, components.ScrollViewOptions{}).Padding(0, scrollViewGutter, 0, 0)") {
		t.Error("标准 scrollView 包装必须为悬浮滚动条预留右侧 scrollViewGutter")
	}
	if !strings.Contains(string(raw), "components.List(c, state, count, row).Padding(0, scrollViewGutter, 0, 0)") {
		t.Error("标准 scrollList 包装必须为悬浮滚动条预留右侧 scrollViewGutter")
	}
	if scrollViewGutter < 8+4 {
		t.Errorf("scrollViewGutter=%v 过小，无法避开 8px 悬浮滚动条", scrollViewGutter)
	}
}
