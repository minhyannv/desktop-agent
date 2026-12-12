// Package session 实现多会话持久化。
//
// .sessions/<id>/session.json 是一个会话的权威整体快照：
//   - messages：完整对话历史，恢复 agent 上下文；
//   - turns：回合摘要（用户输入 + 最终回复 + 结束状态 + 工具步骤 +
//     系统提示行 + 计划快照），恢复 UI 对话展示与待办条。
//
// .sessions/index.json 是会话索引（id/标题/更新时间），标题取首回合
// prompt 截断 ~40 字符。
//
// 每回合结束整体重写当前会话文件（临时文件 + 原子替换，幂等；崩溃最多丢当前回合）。
// messages 与 turns 写在同一文件里一次原子替换，杜绝分别写导致的
// 崩溃半写与模型上下文/UI 摘要错位。
//
// 并发约束：index.json 是跨 Agent 共享文件（主 Agent 与每个 cron 任务
// Agent 并发维护），读-改-写序列由 Store.mu 互斥，防止互相覆盖丢条目；
// 全部 Agent 共享同一 Store 实例（组装根构造后经 Params 注入）。
package session

import (
	"desktop-agent/backend/fileutil"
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
// Prompt/Final 是 UI 对话展示的主字段；Result/Error 记录回合结束状态。
// Steps/Notices 还原工具步骤与回合内系统提示行；Todos 是该回合结束时的
// 计划快照，用于会话切换与重启后恢复待办条（不用 omitempty：空切片必须
// 落盘，切到空计划会话时才能清掉上次的待办条）。
type TurnSummary struct {
	Prompt  string      `json:"prompt"`            // 本回合用户输入（或注入来源标记）
	Final   string      `json:"final"`             // 最后一条助手文本
	Result  string      `json:"result,omitempty"`  // 回合结束状态：done / error / cancelled / max_tokens
	Error   string      `json:"error,omitempty"`   // 错误信息（成功为空）
	Steps   []TurnStep  `json:"steps,omitempty"`   // 工具调用步骤（按发生顺序）
	Notices []string    `json:"notices,omitempty"` // 回合内产生的系统提示行（如压缩说明）
	Todos   []plan.Todo `json:"todos"`             // 回合结束时的计划快照（空数组表示计划已清空）
}

// SessionMeta 是会话索引中的一项：ID、标题与最后更新时间。
type SessionMeta struct {
	ID        string `json:"id"`        // 会话唯一标识
	Title     string `json:"title"`     // 会话标题（首回合 prompt 截断）
	UpdatedAt int64  `json:"updatedAt"` // 最后更新时间（Unix 秒）
}

// snapshot 是「消息 + 回合摘要」的整体落盘格式。
type snapshot struct {
	Messages []openai.ChatCompletionMessageParamUnion `json:"messages"`
	Turns    []TurnSummary                            `json:"turns"`
}

// Store 管理多会话持久化（.sessions/ 根目录）。
// 全部 Agent 共享同一实例：mu 保护 index.json 的跨 Agent 读-改-写。
type Store struct {
	dir string
	mu  sync.Mutex
	// index 是 index.json 的内存快照。UI 每 2 秒轮询会话列表，
	// 每次读文件既慢又会与写侧争用；写入成功后同步更新缓存。
	index       []SessionMeta
	indexLoaded bool
	// 加载失败/损坏时内存里是空状态，写回去等于覆盖用户原有数据：
	// 置降级标志禁止相应的 Save / writeIndex，直到 Recover* 成功。
	indexDegraded   bool
	sessionDegraded map[string]bool
}

// NewStore 创建会话存储。
func NewStore(dir string) *Store {
	return &Store{dir: dir, sessionDegraded: make(map[string]bool)}
}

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
	slog.Error("session: load degraded, refuse to overwrite file", "id", id, "reason", reason)
}

// NewSessionID 生成唯一会话 ID（时间戳纳秒）。
func NewSessionID() string {
	return fmt.Sprintf("s-%d", time.Now().UnixNano())
}

// Title 取首回合 prompt 截断 ~40 字符作为会话标题。
func Title(prompt string) string {
	r := []rune(strings.TrimSpace(prompt))
	if len(r) > 40 {
		r = r[:40]
	}
	return string(r)
}

// LoadIndex 读取会话索引（按更新时间倒序；文件缺失/损坏时返回空）。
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
			// 读不到原文，无法备份：保持现场不动，只置降级标志。
			s.indexDegraded = true
			slog.Error("session: index load degraded, refuse to overwrite", "error", err)
		}
		return nil
	}
	var metas []SessionMeta
	if uerr := json.Unmarshal(data, &metas); uerr != nil {
		_ = fileutil.WriteFile(filepath.Join(s.dir, "index.json.corrupt"), data)
		s.indexDegraded = true
		slog.Error("session: index load degraded, refuse to overwrite", "error", uerr)
		return nil
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].UpdatedAt > metas[j].UpdatedAt })
	s.index = metas
	return s.index
}

// writeIndexLocked 落盘会话索引（0600 + 原子写），成功后同步内存缓存。
// 写失败时保留旧缓存，下次读取仍反映磁盘上的真实内容。
func (s *Store) writeIndexLocked(metas []SessionMeta) {
	if s.indexDegraded {
		slog.Error("session: index load degraded, refuse to overwrite index.json")
		return
	}
	data, err := json.MarshalIndent(metas, "", "  ")
	if err != nil {
		return
	}
	if err := fileutil.WriteFile(filepath.Join(s.dir, "index.json"), data); err != nil {
		slog.Warn("session: index persist failed", "error", err)
		return
	}
	s.index = append([]SessionMeta(nil), metas...)
	s.indexLoaded = true
}

// UpdateIndex 更新一个会话的标题/更新时间并落盘；索引缺失时补一条。
// 标题只在为空时写入（保持首回合标题不变）。
func (s *Store) UpdateIndex(id, title string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	metas := append([]SessionMeta(nil), s.loadIndexLocked()...)
	for i := range metas {
		if metas[i].ID != id {
			continue
		}
		if title != "" && metas[i].Title == "" {
			metas[i].Title = title
		}
		metas[i].UpdatedAt = time.Now().Unix()
		s.writeIndexLocked(metas)
		return
	}
	s.writeIndexLocked(append(metas, SessionMeta{ID: id, Title: title, UpdatedAt: time.Now().Unix()}))
}

// DeleteIndex 从索引移除一个会话条目并落盘，返回是否找到该 id。
func (s *Store) DeleteIndex(id string) bool {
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
// 只读整体快照 session.json；缺失/损坏时按空会话处理（不阻塞启动）。
func (s *Store) Load(id string) ([]openai.ChatCompletionMessageParamUnion, []TurnSummary) {
	path := filepath.Join(s.dir, id, "session.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.markSessionDegraded(id, fmt.Sprintf("会话文件读取失败（%v）", err))
		}
		return nil, nil
	}
	var snap snapshot
	if uerr := json.Unmarshal(data, &snap); uerr != nil {
		_ = fileutil.WriteFile(path+".corrupt", data)
		s.markSessionDegraded(id, fmt.Sprintf("会话文件解析失败（%v）", uerr))
		return nil, nil
	}
	return snap.Messages, snap.Turns
}

// Save 把会话历史整体写入目录（0600 + 原子替换）。
func (s *Store) Save(id string, msgs []openai.ChatCompletionMessageParamUnion, turns []TurnSummary) error {
	if s.degradedSession(id) {
		return fmt.Errorf("会话 %s 加载失败，已阻止写盘以免覆盖原文件", id)
	}
	data, err := json.Marshal(snapshot{Messages: msgs, Turns: turns})
	if err != nil {
		return err
	}
	return fileutil.WriteFile(filepath.Join(s.dir, id, "session.json"), append(data, '\n'))
}

// RecoverSession 在用户修复会话文件后校验并解除降级；
// 文件仍不可读时保持降级，保证 Save 继续被拒绝。
func (s *Store) RecoverSession(id string) error {
	data, err := os.ReadFile(filepath.Join(s.dir, id, "session.json"))
	if err != nil {
		return err
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.sessionDegraded, id)
	s.mu.Unlock()
	return nil
}

// RecoverIndex 校验索引文件后解除降级（调用方须已持 s.mu 之外）。
func (s *Store) RecoverIndex() error {
	data, err := os.ReadFile(filepath.Join(s.dir, "index.json"))
	if err != nil {
		return err
	}
	var metas []SessionMeta
	if err := json.Unmarshal(data, &metas); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.indexDegraded = false
	s.index = metas
	s.indexLoaded = true
	return nil
}

// Remove 删除一个会话目录。
func (s *Store) Remove(id string) {
	s.mu.Lock()
	delete(s.sessionDegraded, id)
	s.mu.Unlock()
	_ = os.RemoveAll(filepath.Join(s.dir, id))
}
