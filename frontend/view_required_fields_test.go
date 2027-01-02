package frontend

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestFormFieldLabelRequiredStar 锁定必填标签在文字前展示一个星号、可选标签不展示。
func TestFormFieldLabelRequiredStar(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).AlignItems(ui.Start).Children(func() {
			formFieldLabel(c, "必填字段", true, fontSmall, 0)
			formFieldLabel(c, "可选字段", false, fontSmall, 0)
		})
	}, 260, 120)
	stars := 0
	for _, text := range tt.Texts() {
		if text == "*" {
			stars++
		}
	}
	if stars != 1 {
		t.Fatalf("必填星号数量 = %d，期望 1；texts=%q", stars, tt.Texts())
	}
	if !tt.HasText("必填字段") || !tt.HasText("可选字段") {
		t.Fatalf("标签文本缺失：texts=%q", tt.Texts())
	}
}
