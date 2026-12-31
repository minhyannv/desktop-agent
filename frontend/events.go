package frontend

import (
	"fmt"

	"github.com/oneo-me/onevra/source/components/chat"

	"desktop-agent/backend"
)

// liveTurn 返回事件应归属的当前回合。
// 优先用显式引用 currentTurn：它在 EventTurnEnd 才清空，失败或取消后收尾事件仍能归属。
// 引用缺失时倒序扫描并跳过系统提示行，把找到的回合缓存为当前引用。
func (a *chatApp) liveTurn() *turnRecord {
	if a.currentTurn != nil {
		return a.currentTurn
	}
	for i := len(a.entries) - 1; i >= 0; i-- {
		tr := a.entries[i].turn
		if tr == nil {
			continue // 系统提示行不参与回合归属
		}
		if tr.status == chat.Running || tr.status == chat.Waiting {
			a.currentTurn = tr
			return tr
		}
		return nil // 最近的回合已结束：后续事件属于尚未创建的新回合
	}
	return nil
}

// runningNow 报告回合是否进行中：从 currentTurn 引用派生（send/EventTurnStart
// 经 appendTurn 置引用、EventTurnEnd 清引用）。
func (a *chatApp) runningNow() bool { return a.currentTurn != nil }

// appendTurn 追加一个回合并设为当前活跃回合。
// 三处共用：send() 预建（用户输入）、EventTurnStart 无前置卡片时补建、
// restoreHistory 恢复历史，避免各自维护 ID 分配与引用。
func (a *chatApp) appendTurn(prompt string, status chat.Status) *turnRecord {
	a.nextTurn++
	tr := &turnRecord{
		id:     fmt.Sprintf("turn-%d", a.nextTurn),
		items:  []turnItem{{kind: backend.TurnItemKindUser, text: prompt}},
		status: status,
	}
	a.entries = append(a.entries, convEntry{turn: tr})
	a.currentTurn = tr
	return tr
}

// appendHandoffTurn 展示点击「立即发送」的新回合，但不抢占 currentTurn：
// 旧回合的取消/结束事件仍须归属旧卡片，等旧回合 TurnEnd 后再接管事件流。
func (a *chatApp) appendHandoffTurn(prompt string) *turnRecord {
	a.nextTurn++
	tr := &turnRecord{
		id:     fmt.Sprintf("turn-%d", a.nextTurn),
		items:  []turnItem{{kind: backend.TurnItemKindUser, text: prompt}},
		status: chat.Waiting,
	}
	a.entries = append(a.entries, convEntry{turn: tr})
	a.handoffTurn = tr
	return tr
}

// promoteHandoffTurn 在旧回合结束后把立即发送的新回合设为当前活跃回合。
func (a *chatApp) promoteHandoffTurn() {
	if a.handoffTurn == nil {
		return
	}
	a.currentTurn = a.handoffTurn
	a.handoffTurn = nil
}

// promoteFinalToAssistant 把已定稿、但后续还有工具调用/用户插话的助手文本
// 固定为时间线中的中间助手答复，避免下一段最终回复覆盖它。
func promoteFinalToAssistant(tr *turnRecord) {
	if tr == nil || tr.final == "" {
		return
	}
	tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindAssistant, text: tr.final})
	tr.final = ""
}

// handleEvent 处理一个后端事件（主线程）：按事件类型路由到
// 回合 / 定时任务 / 子代理 / 系统提示四个处理器，自身只做一次分派。
// 所有已知类型都显式列在 case 里，新增事件必须在这里接线；
// 落到 default 的未知类型记 warn，绝不静默丢弃整个事件流。
func (a *chatApp) handleEvent(ev backend.AgentEvent) {
	switch ev.Kind {
	case backend.EventTurnStart, backend.EventTurnInput, backend.EventToolStart, backend.EventToolEnd,
		backend.EventTextDelta, backend.EventTextCommit,
		backend.EventReasoningDelta, backend.EventReasoningCommit,
		backend.EventError, backend.EventTurnCancel, backend.EventTurnEnd:
		a.handleTurnEvent(ev)
	case backend.EventCronFire, backend.EventCronEnd:
		a.handleCronEvent(ev)
	case backend.EventSubStart, backend.EventSubTurn, backend.EventSubToolStart,
		backend.EventSubToolEnd, backend.EventSubEnd:
		a.handleSubEvent(ev)
	case backend.EventCompactStart, backend.EventCompactEnd:
		a.handleNoticeEvent(ev)
	default:
		a.logger().Warn("frontend: unhandled agent event", "kind", ev.Kind, "tool", ev.Tool)
	}
}

// handleTurnEvent 处理主对话回合事件：回合状态、工具步骤、流式文本与收尾。
func (a *chatApp) handleTurnEvent(ev backend.AgentEvent) {
	switch ev.Kind {
	case backend.EventTurnStart:
		if tr := a.liveTurn(); tr != nil && (tr.status == chat.Waiting || tr.status == chat.Running) {
			tr.status = chat.Running
		} else {
			// 无前置卡片的回合（测试直接注入事件等场景）按事件输入补建，
			// 否则工具步骤与最终回复均无处归属。
			// appendTurn 内部无条件重设 currentTurn，无需先清旧引用。
			a.appendTurn(ev.Text, chat.Running)
		}
	case backend.EventTurnInput:
		if tr := a.liveTurn(); tr != nil {
			// 后端在模型实际消费补充输入的安全点发出：先把上一段已定稿回复固定为
			// 中间助手答复，再从排队列表移除对应条目，把用户输入落到时间线当前位置。
			promoteFinalToAssistant(tr)
			tr.dequeueInput(ev.Text)
			tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindUser, text: ev.Text})
		}
	case backend.EventToolStart:
		if tr := a.liveTurn(); tr != nil {
			promoteFinalToAssistant(tr)
			a.nextTool++
			tr.tools = append(tr.tools, toolCall{
				id:     fmt.Sprintf("tool-%d", a.nextTool),
				callID: ev.CallID,
				action: ev.Tool,
				detail: ev.Detail, // 后端 ToolStart 把参数预览放 Detail（协议注释语义）
				status: chat.Running,
			})
			tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindTool, toolIndex: len(tr.tools) - 1})
		}
	case backend.EventToolEnd:
		if tr := a.liveTurn(); tr != nil {
			matched := false
			if ev.CallID != "" {
				for i := range tr.tools {
					if tr.tools[i].callID == ev.CallID && tr.tools[i].status == chat.Running {
						tr.tools[i].status = toolEndStatus(ev.Status)
						tr.tools[i].output = ev.Text
						tr.tools[i].fullOutput = ev.Detail
						matched = true
						break
					}
				}
			}
			if !matched {
				// 从后往前找同名且仍在运行的工具调用（同一工具可多次调用）。
				for i := len(tr.tools) - 1; i >= 0; i-- {
					if tr.tools[i].action == ev.Tool && tr.tools[i].status == chat.Running {
						tr.tools[i].status = toolEndStatus(ev.Status)
						tr.tools[i].output = ev.Text // 后端 ToolEnd 把输出预览放 Text（协议注释语义）
						// Detail 带本次完整输出，展开工具卡可看全文。
						tr.tools[i].fullOutput = ev.Detail
						break
					}
				}
			}
		}
		// todo_write 一完成就刷新计划：不等 2 秒轮询，避免「工具已完成、
		// 待办条仍显示旧状态」的错位。
		if ev.Tool == "todo_write" {
			a.snapshots.todos = a.backend.ListTodos()
		}
	case backend.EventTextDelta:
		if tr := a.liveTurn(); tr != nil {
			if tr.streamID != ev.StreamID {
				// 新一次 LLM 输出尝试：丢弃上一轮（可能是失败重试）的半截文本与思考。
				tr.stream = ""
				tr.reasoningStream = ""
				tr.streamID = ev.StreamID
			}
			tr.stream += ev.Text
		}
	case backend.EventReasoningDelta:
		if tr := a.liveTurn(); tr != nil {
			if tr.streamID != ev.StreamID {
				tr.stream = ""
				tr.reasoningStream = ""
				tr.streamID = ev.StreamID
			}
			tr.reasoningStream += ev.Text
		}
	case backend.EventReasoningCommit:
		if tr := a.liveTurn(); tr != nil {
			if ev.StreamID != "" && tr.streamID != ev.StreamID {
				tr.stream = ""
				tr.reasoningStream = ""
				tr.streamID = ev.StreamID
			} else {
				tr.reasoningStream = ""
			}
			if ev.Text != "" {
				if tr.thinking != "" {
					tr.thinking += "\n\n"
				}
				tr.thinking += ev.Text
			}
		}
	case backend.EventTextCommit:
		if tr := a.liveTurn(); tr != nil {
			// tr.final 对应持久化 TurnSummary.Final（只代表最终答复而非各轮中间讲解累加）：
			// 每次定稿替换为最新答复块，保证实时显示与切换/重启恢复后的展示一致。
			tr.final = ev.Text
			tr.stream = ""
			tr.reasoningStream = ""
			tr.streamID = ""
		}
	case backend.EventError:
		// 取消只认后端显式 EventTurnCancel：错误文本不再按关键字猜测，
		// 避免真实失败（如工具/网关报 context canceled）被误渲染成用户取消。
		if tr := a.liveTurn(); tr != nil {
			promoteFinalToAssistant(tr)
			tr.status = chat.Failed
			tr.errText = ev.Text
		}
	case backend.EventTurnCancel:
		// 用户主动停止：中性「已停止」，不是红色失败；引用仍在，TurnEnd 可正常收尾。
		// 已定稿的助手文本转为时间线中间答复，与后端非正常收尾落盘保持一致。
		if tr := a.liveTurn(); tr != nil {
			promoteFinalToAssistant(tr)
		}
		a.cancelLiveTurn(ev.Text)
	case backend.EventTurnEnd:
		tr := a.liveTurn()
		a.finishTurn()
		a.notifyTurnFinished(tr)
		a.promoteHandoffTurn()
	}
}

// handleSubEvent 把子代理进度事件归到父 task 工具卡下（主线程）。
// sub_start 到达时父 task 卡已由 tool_start 创建：绑定最近一张尚未归属的
// 运行中 task 卡；后续事件按 RunID 定位，避免同回合多次 task 串号。
func (a *chatApp) handleSubEvent(ev backend.AgentEvent) {
	tr := a.liveTurn()
	if tr == nil {
		return
	}
	card := func() *toolCall {
		for i := range tr.tools {
			if tr.tools[i].runID == ev.RunID {
				return &tr.tools[i]
			}
		}
		if ev.CallID != "" {
			for i := range tr.tools {
				if tr.tools[i].callID == ev.CallID {
					tr.tools[i].runID = ev.RunID
					return &tr.tools[i]
				}
			}
		}
		return nil
	}
	switch ev.Kind {
	case backend.EventSubStart:
		// 优先按 CallID 精确绑定父卡（并行子代理）；否则回退取最后一张未绑定 task 卡。
		bind := func(tc *toolCall) {
			tc.runID = ev.RunID
			tc.subs = append(tc.subs, subStep{
				id: ev.RunID + "-start", kind: subStepKindSub, action: trText("子代理任务"),
				detail: ev.Text, status: chat.Running,
			})
			tc.state.Expanded = true
		}
		if ev.CallID != "" {
			for i := range tr.tools {
				if tr.tools[i].callID == ev.CallID && tr.tools[i].runID == "" {
					bind(&tr.tools[i])
					return
				}
			}
		}
		for i := len(tr.tools) - 1; i >= 0; i-- {
			tc := &tr.tools[i]
			if tc.action == "spawn_subagent" && tc.runID == "" && tc.status == chat.Running {
				bind(tc)
				return
			}
		}
	case backend.EventSubTurn:
		if tc := card(); tc != nil {
			tc.subs = append(tc.subs, subStep{
				id:     fmt.Sprintf("%s-turn-%d", ev.RunID, len(tc.subs)),
				kind:   subStepKindTurn,
				action: trText("轮次"), detail: ev.Detail + " " + ev.Text,
				status: chat.Completed,
			})
		}
	case backend.EventSubToolStart:
		if tc := card(); tc != nil {
			tc.subs = append(tc.subs, subStep{
				id:     fmt.Sprintf("%s-tool-%d", ev.RunID, len(tc.subs)),
				kind:   subStepKindTool,
				action: trText("工具调用"), detail: ev.Detail, status: chat.Running,
			})
		}
	case backend.EventSubToolEnd:
		if tc := card(); tc != nil {
			// 子代理工具串行执行：从后往前找最近一条仍在运行的工具行收敛。
			for i := len(tc.subs) - 1; i >= 0; i-- {
				if tc.subs[i].kind == subStepKindTool && tc.subs[i].status == chat.Running {
					tc.subs[i].status = subEndStatus(ev.Status)
					tc.subs[i].output = ev.Text
					break
				}
			}
		}
	case backend.EventSubEnd:
		if tc := card(); tc != nil {
			// 收敛起始行：子代理整体状态即 task 卡下的汇总状态。
			for i := range tc.subs {
				if tc.subs[i].kind == subStepKindSub {
					tc.subs[i].status = subEndStatus(ev.Status)
					tc.subs[i].output = ev.Text
					break
				}
			}
		}
	}
}

// subEndStatus 把子代理结束状态映射到 chat.Status（max_turns 视作失败）。
func subEndStatus(s string) chat.Status {
	switch s {
	case "cancelled":
		return chat.Cancelled
	case "error", "max_turns":
		return chat.Failed
	default: // completed / denied 等
		return chat.Completed
	}
}

// cancelLiveTurn 把当前回合渲染为用户中断：中性状态、清空未定稿流式文本。
func (a *chatApp) cancelLiveTurn(note string) {
	tr := a.liveTurn()
	if tr == nil {
		return
	}
	tr.status = chat.Cancelled
	tr.stopNote = note
	if tr.stopNote == "" {
		tr.stopNote = trText("回合已被用户中断")
	}
	tr.stream = ""
	tr.reasoningStream = ""
	tr.streamID = ""
}

// emptyTurnFinalText 是完成回合没有产生任何回复时的占位文案（实时收尾与历史恢复共用）。
const emptyTurnFinalText = "（本回合没有产生回复）"

// finishTurn 收尾当前回合：兜底收敛漏发 ToolEnd 的工具卡、补齐空回复、
// 清空活跃引用。压缩标志一并复位（回合结束不可能仍在压缩）。
func (a *chatApp) finishTurn() {
	if tr := a.liveTurn(); tr != nil {
		// 兜底：后端任何漏发的 ToolEnd 都不能让工具卡永久停在「运行中」。
		for i := range tr.tools {
			if tr.tools[i].status == chat.Running {
				tr.tools[i].status = chat.Cancelled
				tr.tools[i].output = trText("回合已结束，工具未返回结果")
			}
			// 子步骤同样收敛：Stop/异常结束时不能让进度行永久转圈。
			for j := range tr.tools[i].subs {
				if tr.tools[i].subs[j].status == chat.Running {
					tr.tools[i].subs[j].status = chat.Cancelled
				}
			}
		}
		// 兜底：回合结束前仍留在排队区的输入按顺序落到时间线末尾（后端收尾时也会补发事件）。
		for _, q := range tr.queued {
			tr.items = append(tr.items, turnItem{kind: backend.TurnItemKindUser, text: q})
		}
		tr.queued = nil
		if tr.status == chat.Running || tr.status == chat.Waiting {
			tr.status = chat.Completed
			// 绝不借用 LastAssistantText：模型返回空内容或回合刚起就被停止时，
			// 那是上一回合的回复，显示成当前回复会误导用户。空回复用明确占位。
			if tr.final == "" {
				tr.final = trText(emptyTurnFinalText)
			}
		}
		tr.stream = ""
		tr.reasoningStream = ""
		tr.streamID = ""
		a.currentTurn = nil
	}
	a.compactingNow = false
}

// versionForEvent 返回事件对应的服务端状态版本；测试直接注入未带版本的事件时回退当前版本。
func (a *chatApp) versionForEvent(ev backend.AgentEvent) uint64 {
	if ev.Version != 0 {
		return ev.Version
	}
	return a.backend.StateVersion()
}

// handleCronEvent 处理定时任务事件（主线程）：只更新纯内存运行态，
// 运行历史与任务列表经统一快照通道后台刷新（pollSnapshotsAsync），
// 不在 UI 主线程做磁盘 IO；事件更新与轮询更新收敛到同一路径。
func (a *chatApp) handleCronEvent(ev backend.AgentEvent) {
	switch ev.Kind {
	case backend.EventCronFire:
		// 触发即置运行态并记录事件服务端版本：版本低于事件版本的在途快照不得回写旧运行态。
		a.cron.running[ev.Tool] = true
		a.domains.running.markCommitted(a.versionForEvent(ev))
		a.pollSnapshotsAsync()
	case backend.EventCronEnd:
		// 后端在发 EventCronEnd 前已释放 r.running，故版本 >= 事件版本的快照不再包含本任务运行态。
		delete(a.cron.running, ev.Tool)
		a.domains.running.markCommitted(a.versionForEvent(ev))
		// 结果即时落地：运行历史、运行次数经快照通道刷新。
		// 定时任务不发桌面系统通知，用户直接在定时任务页查看结果与历史。
		a.pollSnapshotsAsync()
	}
}

// handleNoticeEvent 处理对话流中的系统提示事件：上下文压缩。
// 压缩是回合内静默的 LLM 调用，落系统行让用户知道「正在转圈」的原因。
func (a *chatApp) handleNoticeEvent(ev backend.AgentEvent) {
	switch ev.Kind {
	case backend.EventCompactStart:
		a.compactingNow = true
		a.entries = append(a.entries, convEntry{system: trText("正在压缩上下文…")})
	case backend.EventCompactEnd:
		a.compactingNow = false
		a.entries = append(a.entries, convEntry{system: trText("上下文已压缩")})
	}
}

// toolEndStatus 把后端 tool_end 的结果状态映射为活动卡状态。
// 参数解析失败与权限拒绝不是「成功完成」；取消也不是失败。
func toolEndStatus(s string) chat.Status {
	switch s {
	case "denied", "error":
		return chat.Failed
	case "cancelled":
		return chat.Cancelled
	default:
		return chat.Completed
	}
}
