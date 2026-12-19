package agent

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"desktop-agent/backend/hooks"
)

// SessionStart 上下文按 source 分槽：多次 compact 只保留最近一次，startup 不受影响。
func TestSessionStartContextsReplaceBySource(t *testing.T) {
	h := hooks.NewHookSystem()
	compactN := 0
	h.RegisterSessionStart(func(ev hooks.SessionStartEvent) string {
		switch ev.Source {
		case "startup":
			return "startup-ctx"
		case "compact":
			compactN++
			return fmt.Sprintf("compact-ctx-%d", compactN)
		default:
			return ""
		}
	})
	a := &Agent{hooks: h}
	a.bindSession("s-test", nil, nil)

	a.triggerSessionStart("startup")
	for i := 0; i < 3; i++ {
		a.triggerSessionStart("compact")
	}
	got := a.requestHookContexts(nil)
	want := []string{"compact-ctx-3", "startup-ctx"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SessionStart 上下文 = %v, want %v", got, want)
	}
	for _, c := range got {
		if strings.Contains(c, "compact-ctx-1") || strings.Contains(c, "compact-ctx-2") {
			t.Fatalf("旧 compact 上下文未清除: %v", got)
		}
	}
}

// 本次 SessionStart 无输出时清掉该来源旧槽，不残留过期提示。
func TestSessionStartContextsEmptyResultClearsSlot(t *testing.T) {
	out := "first-compact"
	h := hooks.NewHookSystem()
	h.RegisterSessionStart(func(ev hooks.SessionStartEvent) string {
		if ev.Source == "compact" {
			return out
		}
		return ""
	})
	a := &Agent{hooks: h}
	a.bindSession("s-test", nil, nil)

	a.triggerSessionStart("compact")
	if got := a.requestHookContexts(nil); len(got) != 1 || got[0] != "first-compact" {
		t.Fatalf("首次 compact 上下文 = %v", got)
	}
	out = ""
	a.triggerSessionStart("compact")
	if got := a.requestHookContexts(nil); len(got) != 0 {
		t.Fatalf("空输出后应清空旧槽，got %v", got)
	}
}

// 总长度超预算时 compact 排在最前，保证最新压缩提示完整注入，startup 被截断。
func TestSessionStartContextsCompactPreferredUnderBudget(t *testing.T) {
	startup := "START-BEGIN-" + strings.Repeat("s", 8000) + "START-END"
	compact := "COMPACT-BEGIN-" + strings.Repeat("c", 3000) + "COMPACT-END"
	h := hooks.NewHookSystem()
	h.RegisterSessionStart(func(ev hooks.SessionStartEvent) string {
		if ev.Source == "compact" {
			return compact
		}
		return startup
	})
	a := &Agent{hooks: h}
	a.bindSession("s-test", nil, nil)

	a.triggerSessionStart("startup")
	a.triggerSessionStart("compact")
	block := hooks.SystemReminderBlocks(a.requestHookContexts(nil)...)
	if !strings.Contains(block, compact) {
		t.Fatal("compact 上下文应按顺序优先完整注入")
	}
	if !strings.Contains(block, "[hook context truncated]") {
		t.Fatal("超预算的 startup 上下文应被截断标注")
	}
	if strings.Contains(block, "START-END") {
		t.Fatal("startup 上下文尾部应已被截断")
	}
}

// 切换/新建会话清空所有 SessionStart 槽。
func TestSessionStartContextsClearedOnBindSession(t *testing.T) {
	h := hooks.NewHookSystem()
	h.RegisterSessionStart(func(ev hooks.SessionStartEvent) string {
		return "ctx-" + ev.Source
	})
	a := &Agent{hooks: h}
	a.bindSession("s-old", nil, nil)
	a.triggerSessionStart("startup")
	a.triggerSessionStart("compact")
	if got := a.requestHookContexts(nil); len(got) != 2 {
		t.Fatalf("绑定前上下文 = %v", got)
	}
	a.bindSession("s-new", nil, nil)
	if got := a.requestHookContexts(nil); len(got) != 0 {
		t.Fatalf("切换会话后应清空 SessionStart 上下文，got %v", got)
	}
}
