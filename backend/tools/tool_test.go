package tools

import (
	"testing"

	"github.com/openai/openai-go/v3"
)

type stubTool struct{ name string }

func (s stubTool) Name() string        { return s.name }
func (s stubTool) Description() string { return s.name }
func (s stubTool) Definition() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionToolUnionParam{}
}
func (s stubTool) Execute(string) (string, ToolStatus) { return s.name, ToolStatusSuccess }

func TestToolRegistryCloneIsolatesRegistration(t *testing.T) {
	base := NewToolRegistry()
	base.Register(stubTool{name: "shared"})

	clone := base.Clone()
	clone.Register(stubTool{name: "shared"})
	clone.Register(stubTool{name: "local"})

	if base.Get("local") != nil {
		t.Error("向克隆注册表注册工具不应影响原注册表")
	}
	if clone.Get("shared") == nil || clone.Get("local") == nil {
		t.Error("克隆注册表应保留原工具并可追加本地工具")
	}
}
