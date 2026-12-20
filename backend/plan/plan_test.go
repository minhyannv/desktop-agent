package plan

import (
	"sync"
	"testing"
)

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

// TestStoreSetCopiesCallerSlice 断言 Set 保存副本：调用方后续修改切片不影响存储。
func TestStoreSetCopiesCallerSlice(t *testing.T) {
	s := NewStore()
	todos := []Todo{{Content: "原值", Status: "in_progress"}}
	s.Set(todos)

	todos[0].Status = "completed"
	if got := s.Snapshot()[0].Status; got != "in_progress" {
		t.Errorf("Set 后修改调用方切片不应影响存储，got %q, want in_progress", got)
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
				// 每次传新切片，避免测试自身对共享切片的写构成竞态。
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
