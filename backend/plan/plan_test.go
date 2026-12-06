package plan

import (
	"sync"
	"testing"
)

// Store 是 todo_write 与 UI 计划面板之间的共享存储，这里锁住它的
// 读写契约与并发安全（go test -race 覆盖）。

func TestStoreSnapshotIsIndependentCopy(t *testing.T) {
	s := NewStore()
	if got := s.Snapshot(); len(got) != 0 {
		t.Fatalf("新 Store 快照长度=%d, want 0", len(got))
	}

	s.Set([]Todo{{Content: "写测试", Status: "pending"}})
	snap := s.Snapshot()
	if len(snap) != 1 || snap[0].Content != "写测试" {
		t.Fatalf("快照不符: %+v", snap)
	}

	snap[0].Content = "改坏了"
	if got := s.Snapshot()[0].Content; got != "写测试" {
		t.Errorf("改快照影响了存储: %q, want 写测试", got)
	}
	s.Set(nil)
	if got := s.Snapshot(); len(got) != 0 {
		t.Errorf("Set(nil) 后快照长度=%d, want 0", len(got))
	}
}

// Set 直接持有调用方切片的引用（不复制）。这不是理想语义，但当前实现如此：
// 若以后改成复制，这里会失败，正好提醒检查 todo_write 是否依赖了共享行为。
func TestStoreSetSharesCallerSlice(t *testing.T) {
	s := NewStore()
	todos := []Todo{{Content: "原值", Status: "in_progress"}}
	s.Set(todos)

	todos[0].Status = "completed"
	if got := s.Snapshot()[0].Status; got != "completed" {
		t.Errorf("Set 后修改调用方切片，存储读到 %q；当前实现共享底层数组，want completed", got)
	}
}

func TestStoreConcurrentSetSnapshot(t *testing.T) {
	s := NewStore()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				// 每次传新切片：避免测试自身对共享切片的写构成竞态
				s.Set([]Todo{{Content: "task", Status: "pending"}})
				_ = s.Snapshot()
			}
		}(i)
	}
	wg.Wait()
	if got := s.Snapshot(); len(got) != 1 {
		t.Errorf("并发读写后快照长度=%d, want 1", len(got))
	}
}
