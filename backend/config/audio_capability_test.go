package config

import (
	"path/filepath"
	"testing"
)

// 模型音频能力声明与视觉能力一样随配置落盘并在重载后保留。
func TestModelAudioCapabilityPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := LoadConfigFrom(path)
	if err := c.SetModels([]ModelConfig{
		{Name: "m", BaseURL: "https://example.com/v1", APIKey: "k", Audio: true},
	}, "m"); err != nil {
		t.Fatalf("SetModels: %v", err)
	}
	got := LoadConfigFrom(path).LLMInfo()
	if len(got.Models) != 1 || !got.Models[0].Audio {
		t.Fatalf("重载后音频能力丢失: %+v", got.Models)
	}
}
