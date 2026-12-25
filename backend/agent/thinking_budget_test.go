package agent

import (
	"context"
	"testing"

	"desktop-agent/backend/config"
)

// Anthropic thinking 预算高于默认 maxTokens(8192) 时自动抬高输出上限，避免 max_tokens <= budget_tokens 必回 400。
func TestAnthropicThinkingBudgetRaisesMaxTokensAboveBudget(t *testing.T) {
	capSrv := rawContractNewServer(t, rawContractAnthropicOKResp)
	cfg := config.ModelConfig{
		Name: "claude", ModelID: "claude-test", BaseURL: capSrv.srv.URL,
		APIKey: "k", APIKind: config.APIKindAnthropic,
		ReasoningBudget: rawContractIntPtr(16384),
	}
	// 模拟调用方传入默认 maxTokens=8192（小于推理预算）。
	if _, err := callRawModel(context.Background(), cfg, "sys", nil, nil, 8192); err != nil {
		t.Fatalf("callRawModel: %v", err)
	}
	body := capSrv.lastBody(t)
	maxTokens, ok := body["max_tokens"].(float64)
	if !ok || maxTokens <= 16384 {
		t.Fatalf("max_tokens 必须大于 budget_tokens(16384)，got %v", body["max_tokens"])
	}

	// 已大于预算时保持调用方给定值不改动。
	if _, err := callRawModel(context.Background(), cfg, "sys", nil, nil, 32768); err != nil {
		t.Fatal(err)
	}
	if got := capSrv.lastBody(t)["max_tokens"]; got != float64(32768) {
		t.Fatalf("maxTokens 已大于预算时应保留原值 32768，got %v", got)
	}
}
