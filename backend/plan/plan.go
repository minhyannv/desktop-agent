// Package plan 提供 todo 计划的数据类型与外部可读存储。
// todo_write 工具写入本存储，会话摘要落盘计划快照，UI 计划面板轮询读取。
// 该包不依赖任何领域包，作为 plan 类型的唯一归属地，避免持久化层反向依赖工具实现。
package plan

import "sync"

// Todo 表示一个待办事项。
type Todo struct {
	Content string `json:"content"` // 待办内容
	Status  string `json:"status"`  // 状态：pending / in_progress / completed
}

// Store 是 todo 列表的外部可读存储（跨回合留存）：
// todo_write 工具写入，UI 计划面板轮询读取快照。
type Store struct {
	mu    sync.Mutex
	todos []Todo
}

// NewStore 创建空计划存储。
func NewStore() *Store { return &Store{} }

// Set 覆盖整个 todo 列表。
func (s *Store) Set(todos []Todo) {
	s.mu.Lock()
	s.todos = todos
	s.mu.Unlock()
}

// Snapshot 返回 todo 列表的只读快照。
func (s *Store) Snapshot() []Todo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Todo, len(s.todos))
	copy(out, s.todos)
	return out
}
