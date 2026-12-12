package agent

import (
	"context"
	"desktop-agent/backend/recovery"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

// callLLM 向 LLM 发送对话历史（动态附加 system 消息），返回完整响应。
// 使用 withRetry 处理瞬态错误；模型与客户端取 Run 开头绑定的回合级快照，
// maxTokens 从 recovery state 获取。toolDefs 支持动态工具池（builtin + MCP）。
//
// 流式优先：文本增量经 EventTextDelta 实时上报，流成功结束后以 EventTextCommit
// 给出本轮全文（与持久化历史一致）。每次尝试分配新 StreamID，重试或多轮工具的
// 半截文本由前端按 ID 区分，不会串进最终回复。
// 部分 OpenAI 兼容端点不支持 stream：首次遇到非瞬态失败即永久降级为非流式 New，
// 且当次请求仍立即用非流式拿到结果，不丢这一轮。
func (a *Agent) callLLM(ctx context.Context, system string, requestMessages []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam) (*openai.ChatCompletion, error) {
	maxTokens := recovery.DefaultMaxTokens
	if a.recoveryState.HasEscalated() {
		maxTokens = recovery.EscalatedMaxTokens
	}

	model, client := a.turnModel, a.turnClient
	if model == "" { // 防御：正常调用都在 Run 内，绑定已就绪
		client, model = a.llmSnapshot()
	}
	return recovery.WithRetry(ctx, func() (*openai.ChatCompletion, error) {
		params := openai.ChatCompletionNewParams{
			Model: openai.ChatModel(model),
			Messages: append(
				[]openai.ChatCompletionMessageParamUnion{openai.SystemMessage(system)},
				requestMessages...,
			),
			Tools:     toolDefs,
			MaxTokens: openai.Int(int64(maxTokens)),
		}
		opts := reasoningSuppressOpts()

		streamID := fmt.Sprintf("s%d", streamSeq.Add(1))
		if !a.streamDisabled.Load() {
			resp, err := a.streamCompletion(ctx, client, params, opts, streamID)
			if err == nil {
				a.commitStreamText(streamID, resp)
				return resp, nil
			}
			// 取消与瞬态错误交给 withRetry；下一次尝试换新 StreamID，
			// 前端据此丢弃本轮只发了一半的预览文本。
			if ctx.Err() != nil || recovery.IsTransient(err) {
				return nil, err
			}
			// 只有「端点确实不支持流式」才永久降级。密钥错误(401)、
			// 断网、临时 SSE 解析错误等一次性故障不关闭流式，
			// 当次仍用非流式补齐这一轮，配置修复后 ApplyConfig 也会复位。
			if streamUnsupported(err) {
				a.streamDisabled.Store(true)
				slog.Warn("streaming unavailable, falling back to non-streaming", "error", err)
			} else {
				slog.Warn("streaming attempt failed, retrying non-streaming for this call", "error", err)
			}
		}

		resp, err := client.Chat.Completions.New(ctx, params, opts...)
		if err == nil {
			a.commitStreamText(streamID, resp)
		}
		return resp, err
	})
}

// streamUnsupported 判断错误是否来自「端点不支持流式」。
// 其余错误（401、网络中断、瞬态解析失败）不得永久关闭流式输出。
func streamUnsupported(err error) bool {
	msg := strings.ToLower(err.Error())
	explicit := strings.Contains(msg, "stream") &&
		(strings.Contains(msg, "not supported") || strings.Contains(msg, "unsupported") ||
			strings.Contains(msg, "not support") || strings.Contains(msg, "does not support"))
	if explicit {
		return true
	}
	var apiErr *openai.Error
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case 404, 405, 415, 501:
			return true
		case 400:
			return strings.Contains(msg, "stream")
		}
	}
	return false
}

// toolEventStatus 把工具执行状态映射为 tool_end 事件状态：
// success → completed，error → error。
func toolEventStatus(s tools.ToolStatus) string {
	if s == tools.ToolStatusError {
		return toolEndError
	}
	return toolEndCompleted
}

// reasoningSuppressOpts 返回「禁用推理输出」的请求 options：
// Ollama /v1 的 reasoning_effort=none 与 vLLM / llama.cpp 的
// chat_template_kwargs.enable_thinking=false。
// 主循环、子代理与压缩摘要的 LLM 调用统一复用，避免多份拷贝。
func reasoningSuppressOpts() []option.RequestOption {
	return []option.RequestOption{
		option.WithJSONSet("reasoning_effort", "none"),
		option.WithJSONSet("chat_template_kwargs", map[string]interface{}{
			"enable_thinking": false,
		}),
	}
}

// streamCompletion 以流式方式完成一次 LLM 调用：逐块上报文本增量，
// 并用 ChatCompletionAccumulator 正确拼回分片到达的 tool_calls 参数，
// 返回与非流式 New 等价的 ChatCompletion，主循环无需区分两种模式。
func (a *Agent) streamCompletion(ctx context.Context, client openai.Client,
	params openai.ChatCompletionNewParams, opts []option.RequestOption,
	streamID string) (*openai.ChatCompletion, error) {

	stream := client.Chat.Completions.NewStreaming(ctx, params, opts...)
	// Stream 持有底层 HTTP 响应体：早退/取消/错误路径必须显式释放，
	// 否则连接无法复用直至 GC；Close 幂等，正常耗尽后再调是无害空操作
	defer stream.Close()
	acc := openai.ChatCompletionAccumulator{}
	for stream.Next() {
		chunk := stream.Current()
		if !acc.AddChunk(chunk) {
			return nil, fmt.Errorf("stream chunk accumulation failed")
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != "" {
				a.Emit(AgentEvent{
					Kind: EventTextDelta, StreamID: streamID, Text: choice.Delta.Content,
				})
			}
		}
	}
	if err := stream.Err(); err != nil {
		return nil, err
	}
	return &acc.ChatCompletion, nil
}

// commitStreamText 把一次成功的 LLM 输出全文定稿给 UI。
// finishReason=length 的截断输出会被主循环丢弃/续写，不入 final，
// 避免预览里的半截文本被当成正式回复保留。
func (a *Agent) commitStreamText(streamID string, resp *openai.ChatCompletion) {
	if resp == nil || len(resp.Choices) == 0 {
		return
	}
	if resp.Choices[0].FinishReason == "length" {
		return
	}
	text := resp.Choices[0].Message.Content
	if text == "" {
		return
	}
	a.Emit(AgentEvent{Kind: EventTextCommit, StreamID: streamID, Text: text})
}

// trimDanglingToolUse 移除尾部悬挂的 assistant tool_use 消息
// （已带 ToolCalls 但没有对应 tool result），用于中断后的收尾清理。
func trimDanglingToolUse(msgs []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	for len(msgs) > 0 {
		last := msgs[len(msgs)-1]
		if last.OfAssistant != nil && len(last.OfAssistant.ToolCalls) > 0 {
			msgs = msgs[:len(msgs)-1]
			continue
		}
		break
	}
	return msgs
}

// printToolArgs 将 JSON 参数脱敏、格式化后记入 slog 日志。
// 原始参数可能含 Authorization/API Key/文件里的密码，绝不原样落盘。
func printToolArgs(args string) {
	var v any
	if err := json.Unmarshal([]byte(args), &v); err != nil {
		return
	}
	pretty, err := json.MarshalIndent(textutil.RedactToolArgs(v), "  ", "  ")
	if err != nil {
		return
	}
	slog.Info("tool: args", "args", string(pretty))
}
