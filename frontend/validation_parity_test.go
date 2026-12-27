package frontend

import (
	"testing"

	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
)

// TestValidationOptionsMatchBackend 锚定前后端重复校验：前端下拉选项与后端
// 接受的取值必须一致，避免任一侧新增/改名后另一侧静默拒绝或丢失选项。
func TestValidationOptionsMatchBackend(t *testing.T) {
	for _, o := range reasoningEffortOptions() {
		if !config.ValidReasoningEffort(o.Value) {
			t.Errorf("思考强度选项 %q 不被后端接受", o.Value)
		}
	}
	for _, v := range []string{"", "none", "minimal", "low", "medium", "high", "xhigh", "max"} {
		found := false
		for _, o := range reasoningEffortOptions() {
			if o.Value == v {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("后端思考强度取值 %q 未出现在前端选项中", v)
		}
	}
	for _, o := range hookEventOptions() {
		if got := hooks.NormalizeScriptEvent(o.Value); got != o.Value {
			t.Errorf("hook 事件选项 %q 不被后端识别（归一为 %q）", o.Value, got)
		}
	}
	for _, o := range hookFailureOptions() {
		if got := hooks.NormalizeScriptFailurePolicy(o.Value); got != o.Value {
			t.Errorf("hook 失败策略选项 %q 不被后端识别（归一为 %q）", o.Value, got)
		}
	}
	for _, tr := range []string{"stdio", "sse", "http"} {
		if !config.ValidTransport(tr) {
			t.Errorf("MCP 传输选项 %q 不被后端接受", tr)
		}
	}
}
