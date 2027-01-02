package plan

import "sync"

// Todo 表示一个待办事项。
type Todo struct {
	Content string `json:"content"` // 待办内容
	Status  string `json:"status"`  // 状态：pending / in_progress / completed
}

// Store 是 todo 列表的外部可读存储（跨回合留存）：
// todo_write 工具写入，UI 计划面板在工具完成事件后按需读取快照。
type Store struct {
	mu    sync.Mutex
	todos []Todo
}

// NewStore 创建空计划存储。
func NewStore() *Store { return &Store{} }

// Set 覆盖整个 todo 列表（保存副本，避免调用方后续改写底层数组）。
func (s *Store) Set(todos []Todo) {
	s.mu.Lock()
	s.todos = append([]Todo(nil), todos...)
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
