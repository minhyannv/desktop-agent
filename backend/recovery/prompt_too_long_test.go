package recovery

import (
	"errors"
	"testing"
)

func TestIsPromptTooLongErrRealProviderFormats(t *testing.T) {
	samples := []string{
		`API error 400: {"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 215000 tokens > 200000 maximum"}}`,      // Anthropic 官方
		`{"error":{"message":"This model's maximum context length is 128000 tokens","type":"invalid_request_error","code":"context_length_exceeded"}}`, // OpenAI / Azure
		`request failed: context_length_exceeded`,      // 兼容网关透传 code
		`The input exceeds the model's context length`, // 部分 OpenAI 兼容端点文案
	}
	for _, s := range samples {
		if !IsPromptTooLongErr(errors.New(s)) {
			t.Errorf("应识别为 prompt 超长（触发应急压缩而非直接失败）：%s", s)
		}
	}
	if IsPromptTooLongErr(errors.New("401 unauthorized: invalid api key")) {
		t.Error("鉴权失败不应误判为超长")
	}
}

func TestHTTPErrorTypedStatusPreventsFalseTransientOn400Body(t *testing.T) {
	// 400 参数校验失败正文里出现 "timeout" / "500" 字样也不得按瞬态错误重试。
	badRequest := &HTTPError{Code: 400, Body: `{"error":{"message":"timeout_seconds must be <= 500"}}`}
	if IsTransient(badRequest) {
		t.Fatal("HTTP 400 即使正文含 timeout/500 也不得判为瞬态错误")
	}
	if !IsTransient(&HTTPError{Code: 429, Body: "rate limited"}) {
		t.Fatal("HTTP 429 应判为瞬态错误")
	}
	if !IsTransient(&HTTPError{Code: 503, Body: "overloaded"}) {
		t.Fatal("HTTP 503 应判为瞬态错误")
	}
}
