package agent

import (
	"context"
	"desktop-agent/backend/compact"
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
	candidates := a.modelCandidates(st)
	var lastErr error
	for _, cand := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		resp, err := a.callLLMWithCandidate(ctx, st, cand, system, requestMessages, toolDefs)
		if err == nil {
			a.health.RecordModelSuccess(cand.cfg.Name)
			if cand.cfg.Name != st.model {
				// 回退仅作用于本次请求：不改写回合绑定，下一轮仍从主模型重新评估候选链。
				a.logger().Info("model fallback succeeded", "from", st.model, "to", cand.cfg.Name)
			}
			a.recordUsageFor(cand.cfg.Name, resp)
			return resp, nil
		}
		lastErr = err
		if ctx.Err() != nil || recovery.IsPromptTooLongErr(err) {
			return nil, err
		}
		// 只有瞬态错误（429/5xx/超时）计入冷却，配置/鉴权类错误不污染模型健康度。
		if recovery.IsTransient(err) {
			a.health.RecordModelFailure(cand.cfg.Name, err.Error())
		}
		a.logger().Warn("model call failed", "model", cand.cfg.Name, "error", err)
	}
	if lastErr == nil {
		lastErr = errNoModel
	}
	return nil, lastErr
}

// callLLMWithCandidate 对单个候选模型发起请求（流式优先，失败降级非流式）。
// anthropic / responses 协议走原生 SSE 流式适配器，端点不支持流式时永久降级为
// 原生非流式请求，当次补齐不丢这一轮。
func (a *Agent) callLLMWithCandidate(ctx context.Context, st *turnState, cand modelCandidate,
	system string, requestMessages []openai.ChatCompletionMessageParamUnion, toolDefs []openai.ChatCompletionToolUnionParam) (*openai.ChatCompletion, error) {
	cfg := cand.cfg
	release, err := a.limiter.acquire(ctx, cfg.Name, cfg.MaxConcurrency)
	if err != nil {
		return nil, err
	}
	defer release()

	maxTokens := requestMaxTokens(cfg, a.recoveryState.HasEscalated())
	kind := strings.ToLower(strings.TrimSpace(cfg.APIKind))
	if kind == config.APIKindAnthropic || kind == config.APIKindResponses {
		return recovery.WithRetry(ctx, func() (*openai.ChatCompletion, error) {
			streamID := fmt.Sprintf("s%d", a.streamSeq.Add(1))
			if cfg.StreamEnabled() && !a.llm.streamDisabledFor(cfg.Name) {
				resp, reasoning, err := callRawModelStreaming(ctx, cfg, system, requestMessages, toolDefs, maxTokens,
					func(text string) {
						a.Emit(AgentEvent{Kind: EventTextDelta, StreamID: streamID, Text: text})
					},
					func(text string) {
						a.Emit(AgentEvent{Kind: EventReasoningDelta, StreamID: streamID, Text: text})
					})
				if err == nil {
					a.commitModelOutput(st, streamID, resp, reasoning)
					return resp, nil
				}
				if ctx.Err() != nil {
					return nil, err
				}
				// 先判断「端点不支持流式」再判瞬态：501 属于 5xx，但应永久降级而不是重试。
				if streamUnsupported(err) {
					a.llm.disableStreamingFor(cfg.Name)
					a.logger().Warn("streaming unavailable, falling back to non-streaming", "model", cfg.Name, "error", err)
				} else if recovery.IsTransient(err) {
					return nil, err
				} else {
					a.logger().Warn("streaming attempt failed, retrying non-streaming for this call", "model", cfg.Name, "error", err)
				}
			}
			resp, err := callRawModel(ctx, cfg, system, requestMessages, toolDefs, maxTokens)
			if err == nil {
				a.commitModelOutput(st, streamID, resp, extractReasoningMessage(resp.RawJSON()))
			}
			return resp, err
		})
	}

	client := cand.client
	modelName := candidateModel(cand)
	return recovery.WithRetry(ctx, func() (*openai.ChatCompletion, error) {
		params := openai.ChatCompletionNewParams{
			Model: openai.ChatModel(modelName),
			Messages: append(
				[]openai.ChatCompletionMessageParamUnion{openai.SystemMessage(system)},
				requestMessages...,
			),
			Tools:     toolDefs,
			MaxTokens: openai.Int(maxTokens),
		}
		applyModelParams(&params, cfg)
		opts := modelRequestOptions(cfg, len(toolDefs) > 0)

		streamID := fmt.Sprintf("s%d", a.streamSeq.Add(1))
		if cfg.StreamEnabled() && !a.llm.streamDisabledFor(cfg.Name) {
			streamParams := params
			streamParams.StreamOptions = openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)}
			resp, reasoning, err := a.streamCompletion(ctx, client, streamParams, opts, streamID)
			if err == nil {
				a.commitModelOutput(st, streamID, resp, reasoning)
				return resp, nil
			}
			if ctx.Err() != nil {
				return nil, err
			}
			if streamUnsupported(err) {
				a.llm.disableStreamingFor(cfg.Name)
				a.logger().Warn("streaming unavailable, falling back to non-streaming", "model", cfg.Name, "error", err)
			} else if recovery.IsTransient(err) {
				return nil, err
			} else {
				a.logger().Warn("streaming attempt failed, retrying non-streaming for this call", "model", cfg.Name, "error", err)
			}
		}

		resp, err := client.Chat.Completions.New(ctx, params, opts...)
		if err == nil {
			a.commitModelOutput(st, streamID, resp, extractReasoningMessage(resp.RawJSON()))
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
func modelRequestOptions(cfg config.ModelConfig, hasTools bool) []option.RequestOption {
	var opts []option.RequestOption
	if effort := strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)); effort != "" && config.ValidReasoningEffort(effort) {
		opts = append(opts,
			option.WithJSONSet("reasoning_effort", effort),
			option.WithJSONSet("chat_template_kwargs", map[string]any{"enable_thinking": effort != "none"}),
		)
	}
	if len(cfg.Stop) > 0 {
		opts = append(opts, option.WithJSONSet("stop", cfg.Stop))
	}
	if cfg.ResponseFormat != "" {
		opts = append(opts, option.WithJSONSet("response_format", map[string]any{"type": cfg.ResponseFormat}))
	}
	// 没有工具定义时发送 tool_choice 会被 OpenAI 兼容端点拒绝（如压缩摘要、
	// 模型声明不支持工具调用），因此只在确实携带 tools 时附加。
	if hasTools && cfg.ToolChoice != "" {
		opts = append(opts, option.WithJSONSet("tool_choice", cfg.ToolChoice))
	}
	if cfg.ReasoningBudget != nil && *cfg.ReasoningBudget > 0 {
		opts = append(opts, option.WithJSONSet("reasoning_budget", *cfg.ReasoningBudget))
	}
	for k, v := range cfg.ExtraBody {
		if strings.TrimSpace(k) != "" {
			opts = append(opts, option.WithJSONSet(k, v))
		}
	}
	return opts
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
	var httpErr *recovery.HTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.Code {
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
	a.commitStreamText(st, streamID, resp)
}

// commitStreamText 把一次成功的 LLM 输出全文定稿给 UI。
// finishReason=length 的截断输出会被主循环丢弃/续写，不入 final，
// 避免预览里的半截文本被当成正式回复保留。
func (a *Agent) commitStreamText(st *turnState, streamID string, resp *openai.ChatCompletion) {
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
	st.recordAssistantCommit(text)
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

// compactCallerFor 按模型协议返回摘要补全调用函数：OpenAI 兼容走
// Chat.Completions，Anthropic / Responses 走原生非流式适配器。
func compactCallerFor(cfg config.ModelConfig, client openai.Client) compact.ChatCompletionFunc {
	kind := strings.ToLower(strings.TrimSpace(cfg.APIKind))
	if kind == config.APIKindAnthropic || kind == config.APIKindResponses {
		cfgCopy := cfg
		return func(ctx context.Context, _ string,
			messages []openai.ChatCompletionMessageParamUnion, maxTokens int64,
			_ ...option.RequestOption) (*openai.ChatCompletion, error) {
			return callRawModel(ctx, cfgCopy, "", messages, nil, maxTokens)
		}
	}
	return compact.ClientChatCompletion(client)
}

// compactTarget 返回上下文压缩使用的模型目标：配置了辅助模型时使用辅助模型，
// 否则沿用当前回合绑定的模型。模型未显式配置思考强度时强制关闭思考以节省 token；
// 配置了思考强度时按模型选项发送。
func (a *Agent) compactTarget(st *turnState) (compact.ChatCompletionFunc, string, []option.RequestOption) {
	cfg := st.modelConfig
	client := st.client
	if a.cfg != nil {
		if utilName := a.cfg.ModelRoutingInfo().UtilityModel; utilName != "" {
			info := a.cfg.LLMInfo()
			for _, m := range info.Models {
				if m.Name == utilName && !m.Disabled {
					cfg = m
					client = NewModelClient(m)
					break
				}
			}
		}
	}
	opts := modelRequestOptions(cfg, false)
	if strings.TrimSpace(cfg.ReasoningEffort) == "" {
		opts = append(reasoningSuppressOpts(), opts...)
	}
	base := compactCallerFor(cfg, client)
	cfgCopy := cfg
	call := func(ctx context.Context, model string,
		messages []openai.ChatCompletionMessageParamUnion, maxTokens int64,
		extraOpts ...option.RequestOption) (*openai.ChatCompletion, error) {
		resp, err := base(ctx, model, messages, maxTokens, extraOpts...)
		if err == nil {
			a.recordUsageFor(cfgCopy.Name, resp)
		}
		return resp, err
	}
	return call, cfg.RequestModel(), opts
}
