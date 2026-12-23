package session

import (
	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/plan"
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

// TurnSummary 是一个已完成回合的持久化摘要（UI 重启恢复对话展示）。
// Prompt/Final 是 UI 展示主字段，Result/Error 记录回合结束状态，Steps/Notices 还原工具步骤与系统提示行。
// Todos 是回合结束时的计划快照，用于会话切换与重启后恢复待办条。
// 不用 omitempty，空切片必须落盘，切到空计划会话时才能清掉上次的待办条。
type TurnSummary struct {
	Prompt   string      `json:"prompt"`             // 本回合用户输入（或注入来源标记）
	Final    string      `json:"final"`              // 最后一条助手文本
	Result   string      `json:"result,omitempty"`   // 回合结束状态：done / error / cancelled / max_tokens
	Error    string      `json:"error,omitempty"`    // 错误信息（成功为空）
	Thinking string      `json:"thinking,omitempty"` // 回合内模型输出的思考内容（各轮以空行连接）
	Steps    []TurnStep  `json:"steps,omitempty"`    // 工具调用步骤（按发生顺序）
	Notices  []string    `json:"notices,omitempty"`  // 回合内产生的系统提示行（如压缩说明）
	Steers   []string    `json:"steers,omitempty"`   // 回合运行中插入的引导消息（按插入顺序）
	Todos    []plan.Todo `json:"todos"`              // 回合结束时的计划快照（空数组表示计划已清空）
}

// SessionMeta 是会话索引中的一项：ID、标题与最后更新时间。
type SessionMeta struct {
	ID        string `json:"id"`        // 会话唯一标识
	Title     string `json:"title"`     // 会话标题（首回合 prompt 截断）
	UpdatedAt int64  `json:"updatedAt"` // 最后更新时间（Unix 秒）
}

// snapshot 是「消息 + 回合摘要」的整体落盘格式。
// Messages 保留原始 JSON，加载时按消息结构解码并回填 SDK 未建模的扩展字段
// （如 Anthropic thinking block signature），避免保存-恢复后丢失。
type snapshot struct {
	Messages []json.RawMessage `json:"messages"`
	Turns    []TurnSummary     `json:"turns"`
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

// decodeSnapshotMessages 解码会话消息并保留 assistant 消息的未知扩展字段。
func decodeSnapshotMessages(raws []json.RawMessage) ([]openai.ChatCompletionMessageParamUnion, error) {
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
// 全部 Agent 共享同一实例：mu 保护 index.json 的跨 Agent 读-改-写。
type Store struct {
	dir string
	mu  sync.Mutex
	log *slog.Logger // 注入日志器
	// index 是 index.json 的内存快照。UI 每 2 秒轮询会话列表，每次读文件既慢又会与写侧争用，写入成功后同步更新缓存。
	index       []SessionMeta
	indexLoaded bool
	// 加载失败、损坏时内存里是空状态，写回去等于覆盖用户原有数据。
	// 置降级标志禁止相应的 Save / writeIndex，直到 Recover* 成功。
	indexDegraded   bool
	sessionDegraded map[string]bool
}

// NewStore 创建会话存储。
func NewStore(dir string, loggers ...*slog.Logger) *Store {
	return &Store{dir: dir, log: logkit.Or(loggers...), sessionDegraded: make(map[string]bool)}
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
	return append([]SessionMeta(nil), s.loadIndexLocked()...)
}

func (s *Store) loadIndexLocked() []SessionMeta {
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

// writeIndexLocked 落盘会话索引（0600 + 原子写），成功后同步内存缓存。
// 写前按 UpdatedAt 倒序重排：索引约定最新会话在前（LoadIndex/恢复最近会话依赖顺序）。
// 写失败时保留旧缓存，下次读取仍反映磁盘上的真实内容。
func (s *Store) writeIndexLocked(metas []SessionMeta) {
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

// updateMetaLocked 查找并修改指定会话的索引元数据，找到即落盘。
// 调用方必须持有 s.mu。返回 false 表示索引中没有该会话。
func (s *Store) updateMetaLocked(id string, fn func(*SessionMeta)) bool {
	metas := append([]SessionMeta(nil), s.loadIndexLocked()...)
	for i := range metas {
		if metas[i].ID != id {
			continue
		}
		fn(&metas[i])
		s.writeIndexLocked(metas)
		return true
	}
	return false
}

// UpdateIndex 更新一个会话的标题、更新时间并落盘，索引缺失时补一条。
// 标题只在为空时写入（保持首回合标题不变）。
func (s *Store) UpdateIndex(id, title string) {
	if !validSessionID(id) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	if !s.updateMetaLocked(id, func(m *SessionMeta) {
		if title != "" && m.Title == "" {
			m.Title = title
		}
		m.UpdatedAt = now
	}) {
		metas := append(append([]SessionMeta(nil), s.loadIndexLocked()...),
			SessionMeta{ID: id, Title: title, UpdatedAt: now})
		s.writeIndexLocked(metas)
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
	return s.updateMetaLocked(id, func(m *SessionMeta) { m.Title = title })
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
	for _, m := range s.loadIndexLocked() {
		if m.ID == id {
			found = true
			continue
		}
		rest = append(rest, m)
	}
	if found {
		s.writeIndexLocked(rest)
	}
	return found
}

// Load 从目录读取会话历史（消息 + 回合摘要）。
// 只读整体快照 session.json，缺失、损坏时按空会话处理（不阻塞启动）。
func (s *Store) Load(id string) ([]openai.ChatCompletionMessageParamUnion, []TurnSummary) {
	if !validSessionID(id) {
		return nil, nil
	}
	path := filepath.Join(s.dir, id, "session.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.markSessionDegraded(id, fmt.Sprintf("会话文件读取失败（%v）", err))
		}
		return nil, nil
	}
	var snap snapshot
	var msgs []openai.ChatCompletionMessageParamUnion
	uerr := json.Unmarshal(data, &snap)
	if uerr == nil {
		msgs, uerr = decodeSnapshotMessages(snap.Messages)
	}
	if uerr != nil {
		reason := fmt.Sprintf("会话文件解析失败（%v）", uerr)
		if berr := fileutil.WriteFile(path+".corrupt", data); berr != nil {
			s.logger().Error("session: backup corrupt session failed", "path", path, "error", berr)
			reason += fmt.Sprintf("，且原文备份失败（%v）", berr)
		}
		s.markSessionDegraded(id, reason)
		return nil, nil
	}
	return msgs, snap.Turns
}

// Save 把会话历史整体写入目录（0600 + 原子替换）。
func (s *Store) Save(id string, msgs []openai.ChatCompletionMessageParamUnion, turns []TurnSummary) error {
	if !validSessionID(id) {
		return fmt.Errorf("会话 ID 非法：%q", id)
	}
	if s.degradedSession(id) {
		return fmt.Errorf("会话 %s 加载失败，已阻止写盘以免覆盖原文件", id)
	}
	var rawMsgs []json.RawMessage
	if msgs != nil {
		rawMsgs = make([]json.RawMessage, len(msgs))
		for i, m := range msgs {
			raw, err := json.Marshal(m)
			if err != nil {
				return err
			}
			rawMsgs[i] = raw
		}
	}
	data, err := json.Marshal(snapshot{Messages: rawMsgs, Turns: turns})
	if err != nil {
		return err
	}
	return fileutil.WriteFile(filepath.Join(s.dir, id, "session.json"), append(data, '\n'))
}

// RecoverSession 在用户修复会话文件后校验并解除降级，文件仍不可读时保持降级，保证 Save 继续被拒绝。
func (s *Store) RecoverSession(id string) error {
	if !validSessionID(id) {
		return fmt.Errorf("会话 ID 非法：%q", id)
	}
	data, err := os.ReadFile(filepath.Join(s.dir, id, "session.json"))
	if err != nil {
		return err
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	if _, err := decodeSnapshotMessages(snap.Messages); err != nil {
		return err
	}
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
	Field     string `json:"field"`     // prompt / final / error / thinking / tool / notice / steer / title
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
		_, turns := s.Load(meta.ID)
		for ti := len(turns) - 1; ti >= 0 && len(out) < limit; ti-- {
			t := turns[ti]
			type field struct{ name, text string }
			fields := []field{
				{"prompt", t.Prompt}, {"final", t.Final}, {"error", t.Error},
				{"thinking", t.Thinking},
			}
			for _, st := range t.Steers {
				fields = append(fields, field{"steer", st})
			}
			for _, n := range t.Notices {
				fields = append(fields, field{"notice", n})
			}
			for _, step := range t.Steps {
				fields = append(fields, field{"tool", step.Action + " " + step.Detail + "\n" + step.Output})
			}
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
