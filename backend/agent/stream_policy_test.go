package agent

import (
	"errors"
	"testing"

	"github.com/openai/openai-go/v3"
)

// 只有端点能力问题才允许永久关闭流式；密钥错误、断网等一次性故障
// 不能让修好配置后也永远不走流式。
func TestStreamUnsupportedClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"明确不支持", errors.New("streaming is not supported by this endpoint"), true},
		{"501", &openai.Error{StatusCode: 501}, true},
		{"405", &openai.Error{StatusCode: 405}, true},
		{"密钥错误 401", &openai.Error{StatusCode: 401}, false},
		{"429 限流", &openai.Error{StatusCode: 429}, false},
		{"断网", errors.New("dial tcp: connect: connection refused"), false},
		{"400 参数错误", &openai.Error{StatusCode: 400}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := streamUnsupported(tc.err); got != tc.want {
				t.Errorf("streamUnsupported(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
