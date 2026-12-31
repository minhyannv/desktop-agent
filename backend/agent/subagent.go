package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"

	"desktop-agent/backend/compact"
	"desktop-agent/backend/config"
	"desktop-agent/backend/hooks"
	"desktop-agent/backend/recovery"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/tools"
)

// extractAssistantText 从消息中取助手纯文本。
func extractAssistantText(m openai.ChatCompletionMessageParamUnion) string {
	if m.OfAssistant == nil {
		return ""
	}
	if s := m.OfAssistant.Content.OfString; s.Valid() {
		return s.Value
	}
	return ""
}

// SpawnSubagent 启动子代理处理子任务，返回最终摘要文本。
// 实现 tools.SubagentSpawner 接口：spawn_subagent 工具经此端口调用子代理。
// ctx 由调用方回合传入，Stop / 删除定时任务 / 超时都能中断子代理。
func (a *Agent) SpawnSubagent(ctx context.Context, description string) string {
	if ctx == nil {
		ctx = a.auxCtx()
	}
	return a.spawnSubagent(ctx, description)
}

// defaultSubagentDef 把配置中的默认子代理可编辑项（描述、提示、工具白名单、轮次上限）
// 转成运行时定义；未配置配置中心时返回 nil，由运行时按默认工具集回退。
func (a *Agent) defaultSubagentDef() *SubagentDef {
	if a.cfg == nil {
		return nil
	}
	d := a.cfg.DefaultSubagent()
	return &SubagentDef{
		Type:        config.DefaultSubagentName,
		Description: d.Description,
		Tools:       append([]string(nil), d.Tools...),
		Prompt:      d.Prompt,
		MaxTurns:    d.MaxTurns,
	}
}

// SpawnNamedSubagent 按具名子代理类型启动子任务（插件 agents/*.md 定义）。
// 类型未知时返回错误文本而不启动子代理。
func (a *Agent) SpawnNamedSubagent(ctx context.Context, agentType, description string) string {
	if ctx == nil {
		ctx = a.auxCtx()
	}
	if a.subagents == nil {
		return fmt.Sprintf("Error: unknown subagent_type %q", agentType)
	}
	def, ok := a.subagents.ResolveSubagent(agentType)
	if !ok || def.Type == "" {
		return fmt.Sprintf("Error: unknown subagent_type %q", agentType)
	}
	if def.Type == config.DefaultSubagentName || strings.TrimSpace(agentType) == config.DefaultSubagentName {
		return a.spawnSubagentWithDef(ctx, a.defaultSubagentDef(), description)
	}
	return a.spawnSubagentWithDef(ctx, &def, description)
}

// subagentSystemPrompt 组装默认子代理系统提示：固定身份 +
// 时间工具使用说明（仅在工具可用时注入，避免下达无法执行的指令）。
func (a *Agent) subagentSystemPrompt() string {
	return a.subagentSystemPromptFor(a.defaultSubagentDef())
}

// subagentHasTimeTool 判断子代理当前是否可调用 get_current_time：
// 工具已注册且未被设置页禁用。
func (a *Agent) subagentHasTimeTool() bool {
	return a.subTools != nil && a.subTools.Get("get_current_time") != nil && a.toolEnabled("get_current_time")
}

// resolveSubagentLLM 返回一轮子代理调用的 LLM 客户端、模型名与模型配置：
//   - def.Model 非空：按名称在配置的模型列表中查找，使用该模型独立的 BaseURL/APIKey
//     （未配置该名称时报错，而不是把名字硬塞给当前端点的 client）；
//   - 默认子代理（def 为 nil 或 Type 为 default）且未指定模型：使用配置的默认子代理模型，
//     未配置时跟随设置中的默认模型（不跟随会话级模型覆盖）；
//   - 自定义具名子代理未指定模型：跟随设置中的默认模型（不跟随会话级模型覆盖，
//     也不继承默认子代理模型）。
func (a *Agent) resolveSubagentLLM(def *SubagentDef) (openai.Client, string, *config.ModelConfig, error) {
	isDefault := def == nil || def.Type == config.DefaultSubagentName
	if a.cfg == nil {
		client, model := a.llm.Snapshot()
		if def != nil && strings.TrimSpace(def.Model) != "" {
			return client, strings.TrimSpace(def.Model), nil, nil
		}
		return client, model, nil, nil
	}
	target := ""
	if def != nil {
		target = strings.TrimSpace(def.Model)
	}
	if target == "" && isDefault {
		target = strings.TrimSpace(a.cfg.ModelRoutingInfo().SubagentModel)
	}
	if target != "" {
		info := a.cfg.LLMInfo()
		for i := range info.Models {
			if info.Models[i].Name == target && !info.Models[i].Disabled {
				m := info.Models[i]
				return NewModelClient(m), m.Name, &m, nil
			}
		}
		if def != nil && strings.TrimSpace(def.Model) != "" {
			names := make([]string, 0, len(info.Models))
			for _, m := range info.Models {
				names = append(names, m.Name)
			}
			return openai.Client{}, "", nil, fmt.Errorf("unknown model %q (configured: %s)", target, strings.Join(names, ", "))
		}
	}
	// 未指定模型时统一跟随设置中的默认模型（不跟随当前会话的模型覆盖）。
	info := a.cfg.LLMInfo()
	m := info.Active
	return NewModelClient(m), m.Name, &m, nil
}

// spawnSubagent 启动子代理处理子任务，返回最终摘要文本。
// 子代理拥有独立的对话历史和工具集（不含 spawn_subagent/todo_write），默认最多 30 轮，
// 具名子代理可通过 SubagentDef.MaxTurns 覆盖。
// 每一步经 sub_* 事件上报：前端在父 spawn_subagent 卡下展开子步骤，运行中即时可见。
func (a *Agent) spawnSubagent(ctx context.Context, description string) string {
	return a.spawnSubagentWithDef(ctx, a.defaultSubagentDef(), description)
}

// effectiveSubagentMaxTurns 返回子代理实际轮次上限：0 使用默认值，并防御性夹在 1-最大轮次之间。
func effectiveSubagentMaxTurns(def *SubagentDef) int {
	limit := config.DefaultSubagentMaxTurns
	if def != nil && def.MaxTurns > 0 {
		limit = def.MaxTurns
	}
	if limit > config.MaxSubagentMaxTurns {
		limit = config.MaxSubagentMaxTurns
	}
	if limit < 1 {
		limit = 1
	}
	return limit
}

// spawnSubagentWithDef 按可选具名子代理定义启动子任务；
// def 为 nil 时为默认通用子代理。
func (a *Agent) spawnSubagentWithDef(ctx context.Context, def *SubagentDef, description string) string {
	runID := fmt.Sprintf("sub-%d", a.subRunSeq.Add(1))
	parentCallID := callIDFromContext(ctx)
	agentType := "subagent"
	detailType := ""
	if def != nil {
		agentType = def.Type
		detailType = def.Type
	}
	a.Emit(AgentEvent{Kind: EventSubStart, Tool: "spawn_subagent", RunID: runID, CallID: parentCallID,
		Text: textutil.TruncateStr(description, 160), Detail: detailType})
	a.logger().Info("subagent: spawned", "run", runID, "type", detailType)

	// 收尾统一发 sub_end：无论正常/出错/撞顶/取消，前端都能收敛子步骤。
	// SubagentStop 在正常给出最终答案时内联触发（可返回反馈继续）；
	// 异常/取消/撞顶路径由 defer 兜底触发一次，避免漏事件。
	endStatus := toolEndCompleted
	endText := ""
	stopNags := 0
	stopTriggered := false
	lastAssistantMessage := ""
	defer func() {
		if !stopTriggered && a.hooks != nil {
			stopTriggered = true
			if feedback := a.triggerSubagentStop(ctx, runID, agentType, lastAssistantMessage, false); feedback != "" {
				a.logger().Warn("subagent: SubagentStop feedback ignored on terminal path",
					"run", runID, "feedback", textutil.TruncateStr(feedback, 120))
			}
		}
		if endText == "" {
			endText = "子代理已结束"
		}
		a.Emit(AgentEvent{Kind: EventSubEnd, Tool: "spawn_subagent", RunID: runID, CallID: parentCallID,
			Status: endStatus, Text: endText})
		a.logger().Info("subagent: done", "run", runID, "status", endStatus)
	}()

	subSystem := a.subagentSystemPromptFor(def)
	toolDefs, toolReg, mcpHandlers := a.subagentRuntime(def)
	allowTools := subagentToolPolicy(def)

	subMessages := []openai.ChatCompletionMessageParamUnion{
		openai.SystemMessage(subSystem),
		openai.UserMessage(description),
	}

	// 取消检查点落在工具间隙：工具同步执行无法打断，但 Stop / 任务删除
	// 不必等满轮次上限。ctx 来自调用方回合，绝不能回退到 Background。
	cancelled := func() bool {
		if ctx.Err() != nil {
			endStatus, endText = toolEndCancelled, "子代理已被用户中断"
			return true
		}
		return false
	}
	cancelledResult := func() string {
		endStatus, endText = toolEndCancelled, "子代理已被用户中断"
		return "Subagent cancelled by user."
	}

	// 默认最多 30 轮（具名子代理可配置）；每轮取 LLM 客户端/模型快照（配置热切换下一轮生效）
	maxTurns := effectiveSubagentMaxTurns(def)
	reachedLimit := true
	escalated := false
	maxTokens := int64(8000)
	continuations := 0
	promptTrimmed := false
	for turn := 0; turn < maxTurns; turn++ {
		if cancelled() {
			return cancelledResult()
		}
		client, model, modelCfg, llmErr := a.resolveSubagentLLM(def)
		if llmErr != nil {
			a.logger().Warn("subagent: resolve model failed", "err", llmErr)
			endStatus, endText = toolEndError, "子代理模型配置错误: "+llmErr.Error()
			return "Subagent error: " + llmErr.Error()
		}
		if modelCfg != nil {
			if !escalated && modelCfg.MaxTokens != nil && *modelCfg.MaxTokens > 0 {
				maxTokens = int64(*modelCfg.MaxTokens)
			}
			if escalated && maxTokens < recovery.EscalatedMaxTokens {
				maxTokens = recovery.EscalatedMaxTokens
			}
			subMessages = trimSubagentMessages(subMessages, *modelCfg)
		}
		roundTools := toolDefs
		if modelCfg != nil && !modelCfg.SupportsToolCalls() {
			roundTools = nil
		}
		params := openai.ChatCompletionNewParams{
			Model:     openai.ChatModel(subagentRequestModel(model, modelCfg)),
			Messages:  subMessages,
			Tools:     roundTools,
			MaxTokens: openai.Int(maxTokens),
		}
		reqOpts := reasoningSuppressOpts()
		if modelCfg != nil {
			applyModelParams(&params, *modelCfg)
			if strings.TrimSpace(modelCfg.ReasoningEffort) != "" {
				reqOpts = modelRequestOptions(*modelCfg, len(roundTools) > 0)
			} else {
				reqOpts = append(reasoningSuppressOpts(), modelRequestOptions(*modelCfg, len(roundTools) > 0)...)
			}
		}
		limit := 0
		if modelCfg != nil {
			limit = modelCfg.MaxConcurrency
		}
		release, lerr := a.limiter.acquire(ctx, model, limit)
		if lerr != nil {
			return cancelledResult()
		}
		subCtx := ctx
		// 与主循环同款重试防护：429/5xx/超时需指数退避，单次瞬态错误不该失败整个子任务。
		var resp *openai.ChatCompletion
		var err error
		kind := ""
		if modelCfg != nil {
			kind = strings.ToLower(strings.TrimSpace(modelCfg.APIKind))
		}
		if modelCfg != nil && (kind == config.APIKindAnthropic || kind == config.APIKindResponses) {
			resp, err = recovery.WithRetry(subCtx, func() (*openai.ChatCompletion, error) {
				// subMessages 首条已是 SystemMessage；raw 适配器会从消息中提取
				// system，再传 subSystem 会造成系统提示重复两次。
				return callRawModel(subCtx, *modelCfg, "", subMessages, roundTools, maxTokens)
			})
		} else {
			resp, err = recovery.WithRetry(subCtx, func() (*openai.ChatCompletion, error) {
				return client.Chat.Completions.New(subCtx, params, reqOpts...)
			})
		}
		release()
		if err != nil {
			if cancelled() {
				return cancelledResult()
			}
			// 与主循环同口径：API 明确报 prompt 超长时先强制裁剪中段旧消息重试一次，
			// 仍失败才按出错终止（子代理不做 LLM 摘要式压缩，保持轻量）。
			if !promptTrimmed && recovery.IsPromptTooLongErr(err) && len(subMessages) > 3 {
				if trimmed := forceTrimSubagentMessages(subMessages); len(trimmed) < len(subMessages) {
					a.logger().Warn("subagent: prompt too long, trimmed old context and retrying", "run", runID)
					subMessages = trimmed
					promptTrimmed = true
					turn-- // 同请求重试，不消耗轮次额度
					continue
				}
			}
			a.logger().Warn("subagent: error", "err", err)
			endStatus, endText = toolEndError, fmt.Sprintf("子代理出错: %v", err)
			return fmt.Sprintf("Subagent error: %v", err)
		}
		a.recordUsageFor(model, resp)
		if len(resp.Choices) == 0 {
			endStatus, endText = toolEndError, "子代理出错: 响应无有效内容"
			return "Subagent error: empty choices in response"
		}

		msg := resp.Choices[0].Message
		ctxTokens := (compact.EstimateSize(subMessages) + 3) / 4
		limitNote := ""
		if modelCfg != nil && modelCfg.ContextWindow > 0 {
			limitNote = fmt.Sprintf(" / %dk", modelCfg.ContextWindow/1000)
		}
		a.Emit(AgentEvent{Kind: EventSubTurn, Tool: "spawn_subagent", RunID: runID, CallID: parentCallID,
			Text:   textutil.TruncateStr(msg.Content, 160),
			Detail: fmt.Sprintf("第 %d/%d 轮 · 上下文约 %d%s tokens", turn+1, maxTurns, ctxTokens, limitNote)})
		if resp.Choices[0].FinishReason == "length" {
			// 撞输出上限：先升级 max_tokens 重试原请求（不保留截断输出）；
			// 升级后仍截断则保留可续写正文并注入续写提示（丢弃损坏的 tool_calls），
			// 续写额度耗尽按明确失败结束，不把半截文本当最终结论。
			if !escalated {
				escalated = true
				after := int64(recovery.EscalatedMaxTokens)
				if modelCfg != nil {
					after = requestMaxTokens(*modelCfg, true)
				}
				if after > maxTokens {
					maxTokens = after
					turn-- // 同请求重试，不消耗轮次额度
					continue
				}
			}
			if msg.Content != "" {
				lastAssistantMessage = msg.Content
				subMessages = append(subMessages, openai.AssistantMessage(msg.Content))
			}
			if msg.Content != "" && continuations < recovery.MaxRecoveryRetries {
				appendSubagentContinuation(&subMessages)
				continuations++
				turn--
				continue
			}
			a.logger().Warn("subagent: max_tokens recovery limit reached", "run", runID)
			endStatus, endText = toolEndError, "子代理输出达到 max_tokens 上限"
			return "Subagent error: max_tokens limit reached without final answer"
		}
		if msg.Content != "" {
			lastAssistantMessage = msg.Content
		}
		if msg.Content != "" || len(msg.ToolCalls) > 0 {
			subMessages = append(subMessages, assistantMessageParam(msg))
		}

		if len(msg.ToolCalls) == 0 {
			// SubagentStop：可返回反馈要求子代理继续（带次数上限避免死循环）。
			stopTriggered = true
			feedback := a.triggerSubagentStop(subCtx, runID, agentType, msg.Content, stopNags > 0)
			if subCtx.Err() != nil {
				// 取消落在 hook 期间：按中断终结，不能当作正常完成。
				return cancelledResult()
			}
			if feedback == "" {
				reachedLimit = false // 模型给出了最终答复，不是撞轮数上限
				break
			}
			if stopNags >= maxSubagentStopNags {
				a.logger().Warn("subagent: SubagentStop feedback limit reached",
					"run", runID, "feedback", textutil.TruncateStr(feedback, 120))
				reachedLimit = false
				break
			}
			stopNags++
			stopTriggered = false
			subMessages = append(subMessages, openai.UserMessage("SubagentStop hook feedback: "+feedback))
			a.logger().Info("subagent: continuing after SubagentStop hook", "run", runID, "nag", stopNags)
			// 本回合的反馈推进耗尽最后一轮时保持 reachedLimit=true，
			// 循环退出后按 max_turns 上报，而不是把反馈前的说明当最终结论。
			continue
		}

		for _, tc := range msg.ToolCalls {
			if cancelled() {
				return cancelledResult()
			}
			// 每个 tool_call 都必须回填配对 result（含非 function 类型的错误结果），
			// 否则孤儿 tool_use 会让下一轮请求被 API 拒绝。
			subMessages = append(subMessages, openai.ToolMessage(
				a.runSubagentToolCall(withCallID(subCtx, parentCallID), runID, tc, toolReg, mcpHandlers, allowTools), tc.ID))
		}
	}

	// 从后往前找最后一条 assistant 文本作为结论。
	result := ""
	for i := len(subMessages) - 1; i >= 0; i-- {
		if text := extractAssistantText(subMessages[i]); text != "" {
			result = text
			break
		}
	}
	if reachedLimit {
		// 跑满轮次上限必须报 max_turns：中途的一句说明不是最终结论，
		// 若存在则显式标注为进度说明，避免被当成结果。
		endStatus = "max_turns"
		if result == "" {
			result = fmt.Sprintf("Subagent stopped after %d turns without final answer.", maxTurns)
		} else {
			result = fmt.Sprintf("[Subagent hit the %d-turn limit; last progress note, not a final answer]\n%s", maxTurns, result)
		}
	} else if result == "" {
		result = "Subagent finished without a final answer."
		endStatus = toolEndError
	}
	if !stopTriggered {
		stopTriggered = true
		if feedback := a.triggerSubagentStop(ctx, runID, agentType, result, false); feedback != "" {
			a.logger().Warn("subagent: SubagentStop feedback ignored after turn limit/empty result",
				"run", runID, "feedback", textutil.TruncateStr(feedback, 120))
		}
	}
	endText = textutil.TruncateStr(result, 160)

	return result // 只返回摘要，整个子消息历史丢弃
}

// appendSubagentContinuation 追加 max_tokens 续写提示：末尾是 user 消息时复用主循环的
// appendUserMessageText 合并文本部分（兼容纯文本与 content parts），避免给部分兼容端点
// 发送连续两条 user 消息；否则追加一条新的 user 消息。
func appendSubagentContinuation(msgs *[]openai.ChatCompletionMessageParamUnion) {
	if n := len(*msgs); n > 0 {
		if merged, ok := appendUserMessageText((*msgs)[n-1], recovery.ContinuationPrompt); ok {
			(*msgs)[n-1] = merged
			return
		}
	}
	*msgs = append(*msgs, openai.UserMessage(recovery.ContinuationPrompt))
}

// runSubagentToolCall 执行子代理的一次工具调用，返回要回填给模型的 tool 结果。
// 任何 tool_call 都必须产生结果文本以保证协议配对（非 function 调用回填错误结果）。
// subCtx 由调用方每轮取一次并传入，保证同一轮的 hook 与工具共用同一个 ctx。
func (a *Agent) runSubagentToolCall(
	subCtx context.Context,
	runID string,
	tc openai.ChatCompletionMessageToolCallUnion,
	toolReg *tools.ToolRegistry,
	mcpHandlers map[string]func(ctx context.Context, args map[string]any) string,
	allowTools []string,
) string {
	if toolReg == nil {
		toolReg = a.subTools
	}
	if tc.Type != "function" {
		return fmt.Sprintf("Error: unsupported tool_call type %q", tc.Type)
	}
	// 子代理工具集固定，但执行层同样必须尊重设置页开关。
	if !a.toolEnabled(tc.Function.Name) {
		return disabledToolMessage(tc.Function.Name)
	}

	var args map[string]any
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		return fmt.Sprintf("Error parsing arguments: %v", err)
	}

	tcc := &hooks.ToolCallCtx{ID: tc.ID, Name: tc.Function.Name, Input: args, Cwd: a.currentWorkDir(),
		Ctx: subCtx, Unattended: a.unattended}
	parentCallID := callIDFromContext(subCtx)
	a.Emit(AgentEvent{Kind: EventSubToolStart, Tool: "spawn_subagent", RunID: runID, CallID: parentCallID,
		Detail: fmt.Sprintf("%s %s", tcc.Name,
			textutil.TruncateStr(textutil.RedactSecrets(tc.Function.Arguments), 160))})
	// 工具白名单先于任何 hook 判定：白名单外调用直接拒绝，不弹审批、不执行脚本。
	if !toolAllowed(allowTools, tcc.Name) {
		msg := fmt.Sprintf("Error: tool %q is not available to this subagent", tcc.Name)
		a.Emit(AgentEvent{Kind: EventSubToolEnd, Tool: "spawn_subagent", RunID: runID, CallID: parentCallID,
			Status: toolEndDenied, Text: msg})
		return msg
	}

	if a.hooks != nil {
		if blocked := a.hooks.TriggerPreToolUse(tcc); blocked != "" {
			a.Emit(AgentEvent{Kind: EventSubToolEnd, Tool: "spawn_subagent", RunID: runID,
				Status: toolEndDenied, Text: blocked})
			return blocked
		}
	}
	if subCtx != nil && subCtx.Err() != nil {
		msg := "Error: subagent cancelled before tool execution"
		a.Emit(AgentEvent{Kind: EventSubToolEnd, Tool: "spawn_subagent", RunID: runID, CallID: parentCallID,
			Status: toolEndCancelled, Text: msg})
		return msg
	}

	argsJSON := tc.Function.Arguments
	if tcc.InputUpdated {
		encoded, err := json.Marshal(tcc.Input)
		if err != nil {
			msg := fmt.Sprintf("Error encoding updated arguments: %v", err)
			a.Emit(AgentEvent{Kind: EventSubToolEnd, Tool: "spawn_subagent", RunID: runID, CallID: parentCallID,
				Status: toolEndError, Text: msg})
			return msg
		}
		argsJSON = string(encoded)
		args = tcc.Input
	}
	tool := toolReg.Get(tcc.Name)
	var status tools.ToolStatus
	var output string
	if tool != nil {
		// 状态码不丢弃：子代理工具失败必须与主循环同口径直达事件，不得伪装成功
		output, status = tools.ExecuteTool(subCtx, tool, argsJSON, tcc.OutsideApproved)
	} else if h, ok := mcpHandlers[tcc.Name]; ok {
		output = h(subCtx, args)
		status = mcpOutputStatus(output)
	} else {
		output, status = fmt.Sprintf("Unknown: %s", tcc.Name), tools.ToolStatusError
	}

	output = a.applyPostToolUseHooks(tcc, output)
	if a.toolResultsDir != "" {
		output = compact.PersistLargeOutput(a.toolResultsDir, tc.ID, output, a.logger())
	}

	// 输出预览：日志与事件共用同一份脱敏+截断，避免 UI 与日志口径不一致。
	preview := textutil.RedactSecrets(textutil.TruncateStr(output, 160))
	a.logger().Info("subagent: tool call", "tool", tcc.Name, "output", preview)
	// 工具状态直达 sub_tool_end 事件，失败如实标记为 error（与主循环同口径）。
	a.Emit(AgentEvent{Kind: EventSubToolEnd, Tool: "spawn_subagent", RunID: runID, CallID: parentCallID,
		Status: toolEventStatus(status), Text: preview})
	return output
}

// subagentRequestModel 返回子代理请求使用的 API 模型 ID。
func subagentRequestModel(name string, cfg *config.ModelConfig) string {
	if cfg != nil {
		return cfg.RequestModel()
	}
	return name
}

// trimSubagentMessages 在子代理上下文超过模型窗口 60% 时裁剪旧消息：
// 保留 system 与首条 user 消息，丢弃中间旧对话，只保留最近若干条，
// 裁剪起点落在非 tool 消息上，避免产生孤儿 tool result。
func trimSubagentMessages(msgs []openai.ChatCompletionMessageParamUnion, cfg config.ModelConfig) []openai.ChatCompletionMessageParamUnion {
	if cfg.ContextWindow <= 0 {
		return msgs
	}
	limit := int(int64(cfg.ContextWindow) * 4 * 60 / 100)
	if compact.EstimateSize(msgs) <= limit {
		return msgs
	}
	return cutSubagentMessages(msgs, 6)
}

// forceTrimSubagentMessages 是 API 明确报 prompt 超长后的强制裁剪（不看上下文占比）：
// 直接丢弃中段旧消息，只保留 system、首条 user 与最近两条。
func forceTrimSubagentMessages(msgs []openai.ChatCompletionMessageParamUnion) []openai.ChatCompletionMessageParamUnion {
	return cutSubagentMessages(msgs, 2)
}

// cutSubagentMessages 保留 head（system + 首条 user）与最近 keepTail 条消息，
// 中段用一行说明占位；裁剪起点落在非 tool 消息上，避免产生孤儿 tool result。
func cutSubagentMessages(msgs []openai.ChatCompletionMessageParamUnion, keepTail int) []openai.ChatCompletionMessageParamUnion {
	if len(msgs) <= 5 {
		return msgs
	}
	cut := len(msgs) - keepTail
	if cut < 2 {
		cut = 2
	}
	for cut < len(msgs) && msgs[cut].OfTool != nil {
		cut++
	}
	if cut >= len(msgs)-1 {
		return msgs
	}
	out := make([]openai.ChatCompletionMessageParamUnion, 0, len(msgs)-cut+3)
	out = append(out, msgs[0], msgs[1])
	out = append(out, openai.UserMessage("[earlier subagent context trimmed to fit the model context window]"))
	out = append(out, msgs[cut:]...)
	return out
}
