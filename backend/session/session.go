package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/plan"

	"github.com/openai/openai-go/v3"
)

// TurnStep 是回合内一次工具调用的持久化摘要（重启后恢复工具卡）。
// Status 与 AgentEvent.Status 同口径：completed / denied / error / cancelled。
type TurnStep struct {
	Action string `json:"action"`
	Detail string `json:"detail,omitempty"`
	Output string `json:"output,omitempty"`
	Status string `json:"status"`
}

// TurnItem 是回合时间线中的一项，按实际发生/生效顺序排列。
// Kind 决定使用 Text（用户原始输入/助手中间答复/系统提示）还是 Step（工具步骤）。
type TurnItem struct {
	Kind string    `json:"kind"`           // user / assistant / tool / notice
	Text string    `json:"text,omitempty"` // 用户原始输入、助手中间答复或系统提示
	Step *TurnStep `json:"step,omitempty"` // 工具调用步骤（含输出与状态）
}

const (
	TurnItemKindUser      = "user"
	TurnItemKindAssistant = "assistant"
	TurnItemKindTool      = "tool"
	TurnItemKindNotice    = "notice"
)

// TurnSummary 是一个已完成回合的持久化摘要（UI 重启恢复对话展示）。
// Items 按时间顺序保存本回合的用户输入、助手中间答复、工具步骤与系统提示；
// 运行中补充在模型实际消费它的安全点写入时间线，前端按同一顺序分段渲染。
// 最终答复保存在 Final。
// Final 是 UI 展示主字段，Result/Error 记录回合结束状态。
// Todos 是回合结束时的计划快照，用于会话切换与重启后恢复待办条。
// 不用 omitempty，空切片必须落盘，切到空计划会话时才能清掉上次的待办条。
type TurnSummary struct {
	Items       []TurnItem `json:"items"`                 // 回合有序时间线（不含附件展示标记；注入来源回合为来源标记）
	Attachments []string   `json:"attachments,omitempty"` // 本回合图片附件原始文件路径（供重试恢复与文件名展示）

	Final    string      `json:"final"`              // 最后一条助手文本
	Result   string      `json:"result,omitempty"`   // 回合结束状态：done / error / cancelled / max_tokens
	Error    string      `json:"error,omitempty"`    // 错误信息（成功为空）
	Thinking string      `json:"thinking,omitempty"` // 回合内模型输出的思考内容（各轮以空行连接）
	Todos    []plan.Todo `json:"todos"`              // 回合结束时的计划快照（空数组表示计划已清空）
}

// UserTexts 按时间线顺序返回本回合的全部用户原始输入。
func (t TurnSummary) UserTexts() []string {
	out := make([]string, 0, len(t.Items))
	for _, it := range t.Items {
		if it.Kind == TurnItemKindUser {
			out = append(out, it.Text)
		}
	}
	return out
}

// ToolSteps 按时间线顺序返回本回合的工具步骤。
func (t TurnSummary) ToolSteps() []TurnStep {
	out := make([]TurnStep, 0, len(t.Items))
	for _, it := range t.Items {
		if it.Kind == TurnItemKindTool && it.Step != nil {
			out = append(out, *it.Step)
		}
	}
	return out
}

// NoticeTexts 按时间线顺序返回本回合的系统提示行。
func (t TurnSummary) NoticeTexts() []string {
	out := make([]string, 0, len(t.Items))
	for _, it := range t.Items {
		if it.Kind == TurnItemKindNotice {
			out = append(out, it.Text)
		}
	}
	return out
}

// SessionMeta 是会话索引中的一项：ID、标题与最后更新时间。
type SessionMeta struct {
	ID          string `json:"id"`                    // 会话唯一标识
	Title       string `json:"title"`                 // 会话标题（首个回合 prompt 截断，或用户手动重命名）
	TitleManual bool   `json:"titleManual,omitempty"` // 用户手动重命名过：自动标题更新不再覆盖
	UpdatedAt   int64  `json:"updatedAt"`             // 最后更新时间（Unix 秒）
}

const (
	// sessionLogName 是增量日志文件；每行一条 message 或 turn 记录。
	sessionLogName = "session.jsonl"

	recordTypeMessage = "message"
	recordTypeTurn    = "turn"
)

// logRecord 是 session.jsonl 的一行：Data 保留原始 JSON，避免消息往返时丢扩展字段。
type logRecord struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// parsedSessionLog 是日志文件的一次完整解析结果。
// messages/turns 保留逐条原始 JSON 供增量前缀比对，turnSummaries 供调用方直接使用。
type parsedSessionLog struct {
	messages      []string
	turns         []string
	turnSummaries []TurnSummary
	needsRewrite  bool // 尾行不完整或缺少换行：下次写入整文件重写清理
}

// sessionCache 是某个会话已落盘内容的内存基线，用于判断下一次 Save 能否只追加增量。
type sessionCache struct {
	messages     []string
	turns        []string
	needsRewrite bool
}

// writeLogRecord 把一条记录编码为单行 JSONL 追加到 buf。
func writeLogRecord(buf *bytes.Buffer, typ, raw string) {
	buf.WriteString(`{"type":"`)
	buf.WriteString(typ)
	buf.WriteString(`","data":`)
	buf.WriteString(raw)
	buf.WriteString("}\n")
}

// parseSessionLog 逐行解析日志。崩溃可能留下没有换行的半行尾记录：
// 只容忍最后一行缺换行的解析失败并将其忽略（保留此前完整记录），
// 同时置 needsRewrite 让下次 Save 整文件重写清理；其余任何损坏都返回错误。
func parseSessionLog(data []byte) (parsedSessionLog, error) {
	var out parsedSessionLog
	rest := data
	for len(rest) > 0 {
		nl := bytes.IndexByte(rest, '\n')
		hasNewline := nl >= 0
		var line []byte
		if hasNewline {
			line = rest[:nl]
		} else {
			line = rest
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			if !hasNewline {
				out.needsRewrite = true
				break
			}
			rest = rest[nl+1:]
			continue
		}
		var rec logRecord
		perr := json.Unmarshal(trimmed, &rec)
		var turn TurnSummary
		if perr == nil {
			switch rec.Type {
			case recordTypeMessage:
				if len(rec.Data) == 0 || !json.Valid(rec.Data) {
					perr = errcode.Errorf(errcode.ErrMessageRecordIsMissingValidData)
				}
			case recordTypeTurn:
				if len(rec.Data) == 0 {
					perr = errcode.Errorf(errcode.ErrTurnRecordIsMissingData)
				} else {
					perr = json.Unmarshal(rec.Data, &turn)
				}
			default:
				perr = errcode.Errorf(errcode.ErrUnknownRecordType, rec.Type)
			}
		}
		if perr != nil {
			if !hasNewline {
				out.needsRewrite = true
				break
			}
			return parsedSessionLog{}, perr
		}
		switch rec.Type {
		case recordTypeMessage:
			out.messages = append(out.messages, string(rec.Data))
		case recordTypeTurn:
			out.turns = append(out.turns, string(rec.Data))
			out.turnSummaries = append(out.turnSummaries, turn)
		}
		if !hasNewline {
			// 最后一行内容完整但缺少换行：先纳入，下次写入重写补换行，避免追加粘行。
			out.needsRewrite = true
			break
		}
		rest = rest[nl+1:]
	}
	return out, nil
}

// decodeLoggedMessages 把日志里的消息 JSON 解码为 SDK 消息并保留扩展字段。
func decodeLoggedMessages(rawJSON []string) ([]openai.ChatCompletionMessageParamUnion, error) {
	if rawJSON == nil {
		return nil, nil
	}
	raws := make([]json.RawMessage, len(rawJSON))
	for i, raw := range rawJSON {
		raws[i] = json.RawMessage(raw)
	}
	return decodeSessionMessages(raws)
}

// isPrefixExtension 判断 next 是否只是在 prev 之后追加，没有改写或截断已有条目。
func isPrefixExtension(prev, next []string) bool {
	if len(next) < len(prev) {
		return false
	}
	for i := range prev {
		if prev[i] != next[i] {
			return false
		}
	}
	return true
}

func marshalMessages(msgs []openai.ChatCompletionMessageParamUnion) ([]string, error) {
	if msgs == nil {
		return nil, nil
	}
	out := make([]string, len(msgs))
	for i, m := range msgs {
		raw, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		out[i] = string(raw)
	}
	return out, nil
}

func marshalTurns(turns []TurnSummary) ([]string, error) {
	if turns == nil {
		return nil, nil
	}
	out := make([]string, len(turns))
	for i, t := range turns {
		raw, err := json.Marshal(t)
		if err != nil {
			return nil, err
		}
		out[i] = string(raw)
	}
	return out, nil
}

// isAssistantParamKnownField 列出 SDK ChatCompletionAssistantMessageParam 已建模字段。
func isAssistantParamKnownField(key string) bool {
	switch key {
	case "role", "content", "refusal", "name", "audio", "function_call", "tool_calls":
		return false
	default:
		return true
	}
}

// decodeSessionMessages 解码会话消息并保留 assistant 消息的未知扩展字段
// （如 Anthropic thinking block signature），避免保存-恢复后丢失。
func decodeSessionMessages(raws []json.RawMessage) ([]openai.ChatCompletionMessageParamUnion, error) {
	if raws == nil {
		return nil, nil
	}
	out := make([]openai.ChatCompletionMessageParamUnion, 0, len(raws))
	for _, raw := range raws {
		var m openai.ChatCompletionMessageParamUnion
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		if m.OfAssistant != nil {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(raw, &obj); err == nil {
				extras := make(map[string]any)
				for k, v := range obj {
					if !isAssistantParamKnownField(k) {
						continue
					}
					var val any
					if err := json.Unmarshal(v, &val); err == nil {
						extras[k] = val
					}
				}
				if len(extras) > 0 {
					m.OfAssistant.SetExtraFields(extras)
				}
			}
		}
		out = append(out, m)
	}
	return out, nil
}

// Store 管理多会话持久化（.sessions/ 根目录）。
// 全部 Agent 共享同一实例，锁顺序严格单向：ioMu → mu（绝不反向）：
//   - ioMu：串行化 session.jsonl 读写/删除与增量基线缓存 cache；带 *IOMuLocked 后缀的方法要求已持 ioMu；
//     持 ioMu 的方法可通过 markSessionDegraded/degradedSession 短暂自取 s.mu。
//   - mu：保护 index.json 内存快照与降级标志（indexDegraded/sessionDegraded）；带 *MuLocked 后缀的方法
//     要求已持 s.mu 且绝不再获取 ioMu（索引文件小，原子写在 mu 内完成）。
type Store struct {
	dir  string
	mu   sync.Mutex
	ioMu sync.Mutex
	log  *slog.Logger // 注入日志器
	// index 是 index.json 的内存快照。UI 每 2 秒轮询会话列表，每次读文件既慢又会与写侧争用，写入成功后同步更新缓存。
	index       []SessionMeta
	indexLoaded bool
	// 加载失败、损坏时内存里是空状态，写回去等于覆盖用户原有数据。
	// 置降级标志禁止相应的 Save / writeIndex，直到 Recover* 成功。
	indexDegraded   bool
	sessionDegraded map[string]bool
	// cache 保存每个会话已落盘的逐条 JSON，供 Save 计算可追加前缀（仅由 ioMu 保护）。
	cache map[string]*sessionCache
}

// NewStore 创建会话存储。
func NewStore(dir string, loggers ...*slog.Logger) *Store {
	return &Store{
		dir:             dir,
		log:             logkit.Or(loggers...),
		sessionDegraded: make(map[string]bool),
		cache:           make(map[string]*sessionCache),
	}
}

// logger 返回注入的日志器；未注入时回退默认日志器。
func (s *Store) logger() *slog.Logger { return logkit.Or(s.log) }

// degradedSession 查询某会话快照是否处于加载降级状态。
func (s *Store) degradedSession(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionDegraded[id]
}

// markSessionDegraded 记录快照降级（调用方不得持有 s.mu）。
func (s *Store) markSessionDegraded(id, reason string) {
	s.mu.Lock()
	if s.sessionDegraded == nil {
		s.sessionDegraded = make(map[string]bool)
	}
	s.sessionDegraded[id] = true
	s.mu.Unlock()
	s.logger().Error("session: load degraded, refuse to overwrite file", "id", id, "reason", reason)
}

// lastSessionNano 保证同一时钟滴答内连续生成的会话 ID 也不重复。
// Windows 时钟粒度较粗，纯时间戳在快速连续新建会话时会撞号。
var lastSessionNano atomic.Int64

// NewSessionID 生成唯一会话 ID（时间戳 + 进程内单调序列）。
func NewSessionID() string {
	for {
		now := time.Now().UnixNano()
		last := lastSessionNano.Load()
		if now <= last {
			now = last + 1
		}
		if lastSessionNano.CompareAndSwap(last, now) {
			return fmt.Sprintf("s-%d", now)
		}
	}
}

// Title 取首回合 prompt 截断 ~40 字符作为会话标题。
func Title(prompt string) string {
	r := []rune(strings.TrimSpace(prompt))
	if len(r) > 40 {
		r = r[:40]
	}
	return string(r)
}

// validSessionID 校验会话 ID 是单一路径段：拒绝空值、分隔符、. / ..、盘符与 NUL，
// 防止损坏/篡改的 index.json 借 ID 读写或删除数据目录之外的文件。
func validSessionID(id string) bool {
	if id == "" || id == "." || id == ".." || len(id) > 256 {
		return false
	}
	if filepath.VolumeName(id) != "" || filepath.IsAbs(id) || strings.ContainsAny(id, "/\\") || strings.ContainsRune(id, 0) {
		return false
	}
	return filepath.Base(id) == id
}

// filterValidSessionMetas 过滤非法/重复 ID 的索引条目（损坏索引不参与读写）。
func filterValidSessionMetas(metas []SessionMeta) []SessionMeta {
	out := make([]SessionMeta, 0, len(metas))
	seen := make(map[string]bool, len(metas))
	for _, m := range metas {
		if !validSessionID(m.ID) || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	return out
}

// LoadIndex 读取会话索引（按更新时间倒序，文件缺失、损坏时返回空）。
// 首次读取后走内存缓存，返回副本，调用方修改不会污染缓存。
func (s *Store) LoadIndex() []SessionMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SessionMeta(nil), s.loadIndexMuLocked()...)
}

func (s *Store) loadIndexMuLocked() []SessionMeta {
	if s.indexLoaded {
		return s.index
	}
	s.indexLoaded = true
	data, err := os.ReadFile(filepath.Join(s.dir, "index.json"))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			// 读不到原文，无法备份，保持现场不动，只置降级标志。
			s.indexDegraded = true
			s.logger().Error("session: index load degraded, refuse to overwrite", "error", err)
		}
		return nil
	}
	var metas []SessionMeta
	if uerr := json.Unmarshal(data, &metas); uerr != nil {
		// 备份失败要留日志：索引原文件是唯一副本，不能静默。
		if berr := fileutil.WriteFile(filepath.Join(s.dir, "index.json.corrupt"), data); berr != nil {
			s.logger().Error("session: backup corrupt index failed", "error", berr)
		}
		s.indexDegraded = true
		s.logger().Error("session: index load degraded, refuse to overwrite", "error", uerr)
		return nil
	}
	metas = filterValidSessionMetas(metas)
	sort.Slice(metas, func(i, j int) bool { return metas[i].UpdatedAt > metas[j].UpdatedAt })
	s.index = metas
	return s.index
}

// writeIndexMuLocked 落盘会话索引（0600 + 原子写），成功后同步内存缓存（调用方须持 s.mu，不得获取 ioMu）。
// 写前按 UpdatedAt 倒序重排：索引约定最新会话在前（LoadIndex/恢复最近会话依赖顺序）。
// 写失败时保留旧缓存，下次读取仍反映磁盘上的真实内容。
func (s *Store) writeIndexMuLocked(metas []SessionMeta) {
	if s.indexDegraded {
		s.logger().Error("session: index load degraded, refuse to overwrite index.json")
		return
	}
	sort.SliceStable(metas, func(i, j int) bool { return metas[i].UpdatedAt > metas[j].UpdatedAt })
	data, err := json.MarshalIndent(metas, "", "  ")
	if err != nil {
		return
	}
	if err := fileutil.WriteFile(filepath.Join(s.dir, "index.json"), data); err != nil {
		s.logger().Warn("session: index persist failed", "error", err)
		return
	}
	s.index = append([]SessionMeta(nil), metas...)
	s.indexLoaded = true
}

// updateMetaMuLocked 查找并修改指定会话的索引元数据，找到即落盘。
// 调用方须持有 s.mu 且不得持有 ioMu。返回 false 表示索引中没有该会话。
func (s *Store) updateMetaMuLocked(id string, fn func(*SessionMeta)) bool {
	metas := append([]SessionMeta(nil), s.loadIndexMuLocked()...)
	for i := range metas {
		if metas[i].ID != id {
			continue
		}
		fn(&metas[i])
		s.writeIndexMuLocked(metas)
		return true
	}
	return false
}

// UpdateIndex 更新一个会话的标题、更新时间并落盘，索引缺失时补一条。
// 自动标题随首回合内容刷新，用户手动重命名过的标题保持不变。
func (s *Store) UpdateIndex(id, title string) {
	if !validSessionID(id) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	if !s.updateMetaMuLocked(id, func(m *SessionMeta) {
		if title != "" && !m.TitleManual {
			m.Title = title
		}
		m.UpdatedAt = now
	}) {
		metas := append(append([]SessionMeta(nil), s.loadIndexMuLocked()...),
			SessionMeta{ID: id, Title: title, UpdatedAt: now})
		s.writeIndexMuLocked(metas)
	}
}

// maxSessionTitleRunes 是用户自定义会话标题的长度上限（按字符计）。
// 首回合自动标题固定 40 字符（见 Title），重命名允许写得更具体。
const maxSessionTitleRunes = 100

// SetTitle 覆盖指定会话的标题（用户重命名）。去首尾空白后为空则拒绝，
// 超长截断到 maxSessionTitleRunes；会话不在索引中返回 false。
// 只改索引元数据，不触碰会话内容，因此回合进行中也可调用。
func (s *Store) SetTitle(id, title string) bool {
	if !validSessionID(id) {
		return false
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return false
	}
	if r := []rune(title); len(r) > maxSessionTitleRunes {
		title = string(r[:maxSessionTitleRunes])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateMetaMuLocked(id, func(m *SessionMeta) {
		m.Title = title
		m.TitleManual = true
	})
}

// DeleteIndex 从索引移除一个会话条目并落盘，返回是否找到该 id。
func (s *Store) DeleteIndex(id string) bool {
	if !validSessionID(id) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	var rest []SessionMeta
	for _, m := range s.loadIndexMuLocked() {
		if m.ID == id {
			found = true
			continue
		}
		rest = append(rest, m)
	}
	if found {
		s.writeIndexMuLocked(rest)
	}
	return found
}

// handleCorruptSessionIOMuLocked 备份损坏原文并标记会话降级（调用方须持有 ioMu；内部短暂取 s.mu 置降级标志）。
func (s *Store) handleCorruptSessionIOMuLocked(id, path string, data []byte, cause error) {
	reason := fmt.Sprintf("会话文件解析失败（%v）", cause)
	if berr := fileutil.WriteFile(path+".corrupt", data); berr != nil {
		s.logger().Error("session: backup corrupt session failed", "path", path, "error", berr)
		reason += fmt.Sprintf("，且原文备份失败（%v）", berr)
	}
	delete(s.cache, id)
	s.markSessionDegraded(id, reason)
}

// Load 从目录读取会话历史（消息 + 回合摘要），只读取增量日志 session.jsonl。
// 缺失、损坏时按空会话处理（不阻塞启动），损坏时置降级阻止后续覆盖。
func (s *Store) Load(id string) ([]openai.ChatCompletionMessageParamUnion, []TurnSummary) {
	if !validSessionID(id) {
		return nil, nil
	}
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	return s.loadSessionIOMuLocked(id)
}

func (s *Store) loadSessionIOMuLocked(id string) ([]openai.ChatCompletionMessageParamUnion, []TurnSummary) {
	dir := filepath.Join(s.dir, id)
	logPath := filepath.Join(dir, sessionLogName)
	data, err := os.ReadFile(logPath)
	if err == nil {
		parsed, perr := parseSessionLog(data)
		if perr == nil {
			var msgs []openai.ChatCompletionMessageParamUnion
			msgs, perr = decodeLoggedMessages(parsed.messages)
			if perr == nil {
				s.putCacheLocked(id, &sessionCache{
					messages:     parsed.messages,
					turns:        parsed.turns,
					needsRewrite: parsed.needsRewrite,
				})
				return msgs, parsed.turnSummaries
			}
		}
		s.handleCorruptSessionIOMuLocked(id, logPath, data, perr)
		return nil, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		s.markSessionDegraded(id, fmt.Sprintf("会话文件读取失败（%v）", err))
		return nil, nil
	}
	delete(s.cache, id)
	return nil, nil
}

// maxCachedSessions 限制会话增量基线缓存的驻留数量（防止搜索/浏览大量历史会话后原始 JSON 无限驻留内存）。
const maxCachedSessions = 32

// putCacheLocked 写入缓存并在超出上限时淘汰一个非当前会话的条目（调用方须持 s.ioMu）。
func (s *Store) putCacheLocked(id string, c *sessionCache) {
	if s.cache == nil {
		s.cache = make(map[string]*sessionCache)
	}
	if _, exists := s.cache[id]; !exists && len(s.cache) >= maxCachedSessions {
		for k := range s.cache {
			if k != id {
				delete(s.cache, k)
				break
			}
		}
	}
	s.cache[id] = c
}

// Save 增量持久化会话历史。
// 以之前落盘的逐条 JSON 为基线：若本次只是在末尾追加消息/回合，则只把新增记录追加到 session.jsonl；
// 压缩改写前缀时整文件原子重写，避免日志无限膨胀或残留旧内容。
func (s *Store) Save(id string, msgs []openai.ChatCompletionMessageParamUnion, turns []TurnSummary) error {
	if !validSessionID(id) {
		return errcode.Errorf(errcode.ErrInvalidSessionId, id)
	}
	if s.degradedSession(id) {
		return errcode.Errorf(errcode.ErrFailedToLoadSessionWritesAreBlockedToAvoidOverwritingTheFile, id)
	}
	newMsgs, err := marshalMessages(msgs)
	if err != nil {
		return err
	}
	newTurns, err := marshalTurns(turns)
	if err != nil {
		return err
	}

	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	if s.degradedSession(id) {
		return errcode.Errorf(errcode.ErrFailedToLoadSessionWritesAreBlockedToAvoidOverwritingTheFile, id)
	}
	if s.cache == nil {
		s.cache = make(map[string]*sessionCache)
	}
	dir := filepath.Join(s.dir, id)
	logPath := filepath.Join(dir, sessionLogName)

	cache := s.cache[id]
	fileExists := false
	if cache != nil {
		if _, statErr := os.Stat(logPath); statErr == nil {
			fileExists = true
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			s.markSessionDegraded(id, fmt.Sprintf("会话文件读取失败（%v）", statErr))
			return errcode.Errorf(errcode.ErrFailedToReadSession, id, statErr)
		} else {
			delete(s.cache, id)
			cache = nil
		}
	}
	if !fileExists {
		data, readErr := os.ReadFile(logPath)
		if readErr == nil {
			fileExists = true
			if cache == nil {
				parsed, perr := parseSessionLog(data)
				if perr == nil {
					_, perr = decodeLoggedMessages(parsed.messages)
				}
				if perr != nil {
					s.handleCorruptSessionIOMuLocked(id, logPath, data, perr)
					return errcode.Errorf(errcode.ErrSessionIsCorruptedWritesAreBlockedToAvoidOverwritingTheFile, id)
				}
				cache = &sessionCache{
					messages:     parsed.messages,
					turns:        parsed.turns,
					needsRewrite: parsed.needsRewrite,
				}
				s.putCacheLocked(id, cache)
			}
		} else if !errors.Is(readErr, fs.ErrNotExist) {
			s.markSessionDegraded(id, fmt.Sprintf("会话文件读取失败（%v）", readErr))
			return errcode.Errorf(errcode.ErrFailedToReadSession, id, readErr)
		}
	}

	canAppend := fileExists && cache != nil && !cache.needsRewrite &&
		isPrefixExtension(cache.messages, newMsgs) && isPrefixExtension(cache.turns, newTurns)
	if canAppend {
		var buf bytes.Buffer
		for _, raw := range newMsgs[len(cache.messages):] {
			writeLogRecord(&buf, recordTypeMessage, raw)
		}
		for _, raw := range newTurns[len(cache.turns):] {
			writeLogRecord(&buf, recordTypeTurn, raw)
		}
		if buf.Len() == 0 {
			return nil
		}
		if err := fileutil.AppendFile(logPath, buf.Bytes()); err != nil {
			// 失败时丢弃基线，下次 Save 重新读盘判断是否需要修复尾行或整写。
			delete(s.cache, id)
			return err
		}
		s.putCacheLocked(id, &sessionCache{
			messages: append([]string(nil), newMsgs...),
			turns:    append([]string(nil), newTurns...),
		})
		return nil
	}

	var buf bytes.Buffer
	for _, raw := range newMsgs {
		writeLogRecord(&buf, recordTypeMessage, raw)
	}
	for _, raw := range newTurns {
		writeLogRecord(&buf, recordTypeTurn, raw)
	}
	if err := fileutil.WriteFile(logPath, buf.Bytes()); err != nil {
		return err
	}
	s.putCacheLocked(id, &sessionCache{
		messages: append([]string(nil), newMsgs...),
		turns:    append([]string(nil), newTurns...),
	})
	return nil
}

// RecoverSession 在用户修复会话文件后校验并解除降级，文件仍不可读时保持降级，保证 Save 继续被拒绝。
func (s *Store) RecoverSession(id string) error {
	if !validSessionID(id) {
		return errcode.Errorf(errcode.ErrInvalidSessionId, id)
	}
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	dir := filepath.Join(s.dir, id)
	logPath := filepath.Join(dir, sessionLogName)
	data, err := os.ReadFile(logPath)
	if err != nil {
		return err
	}
	parsed, perr := parseSessionLog(data)
	if perr == nil {
		_, perr = decodeLoggedMessages(parsed.messages)
	}
	if perr != nil {
		return perr
	}
	delete(s.cache, id)
	s.mu.Lock()
	delete(s.sessionDegraded, id)
	s.mu.Unlock()
	return nil
}

// RecoverIndex 校验索引文件后解除降级（调用方不得持有 s.mu）。
func (s *Store) RecoverIndex() error {
	data, err := os.ReadFile(filepath.Join(s.dir, "index.json"))
	if err != nil {
		return err
	}
	var metas []SessionMeta
	if err := json.Unmarshal(data, &metas); err != nil {
		return err
	}
	metas = filterValidSessionMetas(metas)
	sort.Slice(metas, func(i, j int) bool { return metas[i].UpdatedAt > metas[j].UpdatedAt })
	s.mu.Lock()
	defer s.mu.Unlock()
	s.indexDegraded = false
	s.index = metas
	s.indexLoaded = true
	return nil
}

// Remove 删除一个会话目录。
func (s *Store) Remove(id string) {
	if !validSessionID(id) {
		return
	}
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	delete(s.cache, id)
	s.mu.Lock()
	delete(s.sessionDegraded, id)
	s.mu.Unlock()
	_ = os.RemoveAll(filepath.Join(s.dir, id))
}

// SearchHit 是会话全文搜索的一条命中。
type SearchHit struct {
	SessionID string `json:"sessionId"`
	Title     string `json:"title"`
	UpdatedAt int64  `json:"updatedAt"`
	TurnIndex int    `json:"turnIndex"` // -1 表示命中标题
	Field     string `json:"field"`     // prompt / final / error / thinking / tool / notice / title
	Snippet   string `json:"snippet"`
}

// searchSnippet 在文本中查找 query（大小写不敏感），返回命中附近的 UTF-8 安全片段。
// 逐 rune 折叠大小写建立映射后再查找，避免 strings.ToLower 改变字节/rune 数量
// （如 'İ'）导致命中偏移切坏原文或错位。
func searchSnippet(text, lowerQuery string, maxRunes int) (string, bool) {
	if lowerQuery == "" {
		return "", false
	}
	runes := []rune(text)
	// 记录折叠后字符串每个 rune 起止位置映射，以及每个原 rune 是否参与折叠。
	foldedRunes := make([]rune, 0, len(runes))
	origIndex := make([]int, 0, len(runes)) // foldedRunes[i] → 原文 rune 索引
	for idx, r := range runes {
		lower := strings.ToLower(string(r))
		for _, lr := range lower {
			foldedRunes = append(foldedRunes, lr)
			origIndex = append(origIndex, idx)
		}
	}
	folded := string(foldedRunes)
	byteIdx := strings.Index(folded, lowerQuery)
	if byteIdx < 0 {
		return "", false
	}
	// 找到命中起点对应的原文 rune 索引。
	hitRune := 0
	seenBytes := 0
	for i, r := range foldedRunes {
		if seenBytes >= byteIdx {
			hitRune = origIndex[i]
			break
		}
		seenBytes += len(string(r))
	}
	start := hitRune - maxRunes/3
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
	}
	snippet := strings.TrimSpace(string(runes[start:end]))
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(runes) {
		snippet = snippet + "…"
	}
	return snippet, true
}

// Search 在全部会话的标题与回合内容中做大小写不敏感的全文搜索，
// 返回按会话更新时间倒序排列的命中（最多 limit 条，limit<=0 时默认 50）。
// turnsForSearch 只读取并解析会话的回合摘要，不反序列化全部 messages（可能含大量工具输出与 base64 图片），
// 也不写入 s.cache：全文检索不应为读 turns 付出解码全部消息和撑爆缓存的代价；偶发读失败只跳过该会话、不标记降级。
func (s *Store) turnsForSearch(id string) []TurnSummary {
	if !validSessionID(id) || s.degradedSession(id) {
		return nil
	}
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	data, err := os.ReadFile(filepath.Join(s.dir, id, sessionLogName))
	if err != nil {
		return nil
	}
	parsed, err := parseSessionLog(data)
	if err != nil {
		return nil
	}
	return parsed.turnSummaries
}

func (s *Store) Search(query string, limit int) []SearchHit {
	query = strings.TrimSpace(query)
	if query == "" {
		return []SearchHit{}
	}
	if limit <= 0 {
		limit = 50
	}
	lowerQuery := strings.ToLower(query)
	metas := s.LoadIndex()
	out := make([]SearchHit, 0)
	for _, meta := range metas {
		if len(out) >= limit {
			break
		}
		if snippet, ok := searchSnippet(meta.Title, lowerQuery, 80); ok {
			out = append(out, SearchHit{SessionID: meta.ID, Title: meta.Title, UpdatedAt: meta.UpdatedAt, TurnIndex: -1, Field: "title", Snippet: snippet})
			if len(out) >= limit {
				break
			}
		}
		turns := s.turnsForSearch(meta.ID)
		for ti := len(turns) - 1; ti >= 0 && len(out) < limit; ti-- {
			t := turns[ti]
			type field struct{ name, text string }
			fields := make([]field, 0, 4+len(t.Items))
			for _, it := range t.Items {
				switch it.Kind {
				case TurnItemKindUser:
					fields = append(fields, field{"prompt", it.Text})
				case TurnItemKindAssistant:
					fields = append(fields, field{"assistant", it.Text})
				case TurnItemKindNotice:
					fields = append(fields, field{"notice", it.Text})
				case TurnItemKindTool:
					if it.Step != nil {
						fields = append(fields, field{"tool", it.Step.Action + " " + it.Step.Detail + "\n" + it.Step.Output})
					}
				}
			}
			fields = append(fields, field{"final", t.Final}, field{"error", t.Error}, field{"thinking", t.Thinking})
			for _, f := range fields {
				if snippet, ok := searchSnippet(f.text, lowerQuery, 80); ok {
					out = append(out, SearchHit{SessionID: meta.ID, Title: meta.Title, UpdatedAt: meta.UpdatedAt, TurnIndex: ti, Field: f.name, Snippet: snippet})
					if len(out) >= limit {
						break
					}
				}
			}
		}
	}
	return out
}
