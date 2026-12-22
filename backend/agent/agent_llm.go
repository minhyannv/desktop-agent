package agent

import (
	"context"
	"desktop-agent/backend/recovery"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"desktop-agent/backend/config"
)

// callLLM 向 LLM 发送对话历史（动态附加 system 消息）并返回完整响应，瞬态错误经 withRetry 处理。
// 模型与客户端取 Run 绑定的回合快照，maxTokens 取自 recovery state，toolDefs 为动态工具池。
// 流式优先：增量经 EventTextDelta 上报，成功后以 EventTextCommit 定稿；每次尝试换新 StreamID，前端据此丢弃失败轮预览。
// 端点不支持流式时永久降级为非流式 New，当次仍用非流式补齐，不丢这一轮。
func (a *Agent) callLLM(ctx context.Context, st *turnState, system string, requestMessages []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam) (*openai.ChatCompletion, error) {
	cfg := st.modelConfig
	maxTokens := requestMaxTokens(cfg, a.recoveryState.HasEscalated())

	model, client := st.model, st.client
	return recovery.WithRetry(ctx, func() (*openai.ChatCompletion, error) {
		params := openai.ChatCompletionNewParams{
			Model: openai.ChatModel(model),
			Messages: append(
				[]openai.ChatCompletionMessageParamUnion{openai.SystemMessage(system)},
				requestMessages...,
			),
			Tools:     toolDefs,
			MaxTokens: openai.Int(maxTokens),
		}
		applyModelParams(&params, cfg)
		opts := modelRequestOptions(cfg)

		streamID := fmt.Sprintf("s%d", a.streamSeq.Add(1))
		if !a.llm.StreamDisabled() {
			streamParams := params
			streamParams.StreamOptions = openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)}
			resp, reasoning, err := a.streamCompletion(ctx, client, streamParams, opts, streamID)
			if err == nil {
				a.commitModelOutput(st, streamID, resp, reasoning)
				a.recordUsage(st, resp)
				return resp, nil
			}
			// 取消与瞬态错误交给 withRetry；下一次尝试换新 StreamID，
			// 前端据此丢弃本轮只发了一半的预览文本。
			if ctx.Err() != nil || recovery.IsTransient(err) {
				return nil, err
			}
			// 只有端点确实不支持流式才永久降级。
			// 密钥错误（401）、断网、临时 SSE 解析错误等一次性故障不关闭流式，
			// 当次仍用非流式补齐这一轮；ApplyConfig 复位后重新尝试。
			if streamUnsupported(err) {
				a.llm.DisableStreaming()
				a.logger().Warn("streaming unavailable, falling back to non-streaming", "error", err)
			} else {
				a.logger().Warn("streaming attempt failed, retrying non-streaming for this call", "error", err)
			}
		}

		resp, err := client.Chat.Completions.New(ctx, params, opts...)
		if err == nil {
			a.commitModelOutput(st, streamID, resp, extractReasoningMessage(resp.RawJSON()))
			a.recordUsage(st, resp)
		}
		return resp, err
	})
}

// requestMaxTokens 取本次请求的输出上限：显式配置优先；未配置时沿用
// 8192 默认值，触发截断升级后至少为 65536（配置值更大则保留更大值）。
func requestMaxTokens(cfg config.ModelConfig, escalated bool) int64 {
	if cfg.MaxTokens != nil && *cfg.MaxTokens > 0 {
		n := int64(*cfg.MaxTokens)
		if escalated && n < recovery.EscalatedMaxTokens {
			return recovery.EscalatedMaxTokens
		}
		return n
	}
	if escalated {
		return recovery.EscalatedMaxTokens
	}
	return recovery.DefaultMaxTokens
}

// applyModelParams 把模型配置里的可选采样参数写入请求；nil 字段不发送。
func applyModelParams(params *openai.ChatCompletionNewParams, cfg config.ModelConfig) {
	if cfg.Temperature != nil {
		params.Temperature = openai.Float(*cfg.Temperature)
	}
	if cfg.TopP != nil {
		params.TopP = openai.Float(*cfg.TopP)
	}
	if cfg.FrequencyPenalty != nil {
		params.FrequencyPenalty = openai.Float(*cfg.FrequencyPenalty)
	}
	if cfg.PresencePenalty != nil {
		params.PresencePenalty = openai.Float(*cfg.PresencePenalty)
	}
	if cfg.Seed != nil {
		params.Seed = openai.Int(*cfg.Seed)
	}
}

// modelRequestOptions 根据思考强度生成请求 options。
// 留空不发送任何思考参数（由端点默认行为决定）；选择强度时同时发送
// Ollama / vLLM / llama.cpp 兼容的 reasoning_effort 与 enable_thinking。
func modelRequestOptions(cfg config.ModelConfig) []option.RequestOption {
	effort := strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort))
	if effort == "" || !config.ValidReasoningEffort(effort) {
		return nil
	}
	return []option.RequestOption{
		option.WithJSONSet("reasoning_effort", effort),
		option.WithJSONSet("chat_template_kwargs", map[string]any{
			"enable_thinking": effort != "none",
		}),
	}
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
// 用于子代理、压缩摘要等辅助调用（避免额外思考 token 开销）；
// 主对话请求按模型配置的思考强度走 modelRequestOptions。
func reasoningSuppressOpts() []option.RequestOption {
	return []option.RequestOption{
		option.WithJSONSet("reasoning_effort", "none"),
		option.WithJSONSet("chat_template_kwargs", map[string]any{
			"enable_thinking": false,
		}),
	}
}

// streamCompletion 以流式方式完成一次 LLM 调用：逐块上报文本与思考增量，
// 并用 ChatCompletionAccumulator 正确拼回分片到达的 tool_calls 参数，
// 返回与非流式 New 等价的 ChatCompletion 以及累积的思考内容。
// 主循环无需区分两种模式；SDK 未声明思考字段，从每块原始 JSON 解析。
func (a *Agent) streamCompletion(ctx context.Context, client openai.Client,
	params openai.ChatCompletionNewParams, opts []option.RequestOption,
	streamID string) (*openai.ChatCompletion, string, error) {

	stream := client.Chat.Completions.NewStreaming(ctx, params, opts...)
	// Stream 持有底层 HTTP 响应体：早退/取消/错误路径必须显式释放，
	// 否则连接无法复用直至 GC；Close 幂等，正常耗尽后再调是无害空操作
	defer stream.Close()
	acc := openai.ChatCompletionAccumulator{}
	var reasoning strings.Builder
	for stream.Next() {
		chunk := stream.Current()
		if !acc.AddChunk(chunk) {
			return nil, "", fmt.Errorf("stream chunk accumulation failed")
		}
		if r := extractReasoningDelta(chunk.RawJSON()); r != "" {
			reasoning.WriteString(r)
			a.Emit(AgentEvent{
				Kind: EventReasoningDelta, StreamID: streamID, Text: r,
			})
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
		return nil, "", err
	}
	return &acc.ChatCompletion, reasoning.String(), nil
}

// commitModelOutput 把一次成功的 LLM 输出的思考内容与正文定稿给 UI，
// 并把思考内容记入当前回合摘要（截断输出按既有策略丢弃，等待续写）。
func (a *Agent) commitModelOutput(st *turnState, streamID string, resp *openai.ChatCompletion, reasoning string) {
	if resp != nil && len(resp.Choices) > 0 && resp.Choices[0].FinishReason != "length" {
		if text := strings.TrimSpace(reasoning); text != "" {
			a.Emit(AgentEvent{Kind: EventReasoningCommit, StreamID: streamID, Text: text})
			st.thinking = append(st.thinking, text)
		}
	}
	a.commitStreamText(streamID, resp)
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
func (a *Agent) printToolArgs(args string) {
	var v any
	if err := json.Unmarshal([]byte(args), &v); err != nil {
		return
	}
	pretty, err := json.MarshalIndent(textutil.RedactToolArgs(v), "  ", "  ")
	if err != nil {
		return
	}
	a.logger().Info("tool: args", "args", string(pretty))
}
