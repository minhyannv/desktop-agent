package frontend

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

// TestConversationWheelUpFromBottomNotDelayed 覆盖对话跟随底部的滚轮/流式交互：
// 底部上滑不被跟随逻辑抢回；阅读旧内容时增长不移动视口；回到底部后恢复跟随；
// 流式增长同时滚轮上滑也能正常退出跟随。
func TestConversationWheelUpFromBottomNotDelayed(t *testing.T) {
	app, _ := newTestApp("chat")
	height := float32(2000)
	content := func(c *ui.Context) {
		ui.Box(c).Height(height).Shrink(0)
		components.Text(c, "底部标记")
	}
	tt := ui.NewTester(func(c *ui.Context) {
		app.conversation(c, content)
	}, 300, 300)
	tt.Frame()
	tt.Frame()
	if tt.HasText("回到底部") {
		t.Fatal("初始贴底时不应显示回到底部按钮")
	}
	marker, ok := tt.Find("底部标记")
	if !ok {
		t.Fatalf("初始未渲染底部标记: %v", tt.Texts())
	}

	tt.Move(100, 100)
	tt.Wheel(100, 100, 0, -100)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if !tt.HasText("回到底部") {
		t.Fatal("离开底部后应显示回到底部按钮")
	}
	afterWheel, ok := tt.Find("底部标记")
	if !ok {
		t.Fatalf("滚轮上滑后找不到底部标记: %v", tt.Texts())
	}
	if afterWheel.Y <= marker.Y+40 {
		t.Fatalf("底部上滑应产生可见位移: before=%v after=%v", marker.Y, afterWheel.Y)
	}

	// 阅读旧内容时新增消息不改变当前视口位置（标记随内容下移约 200）。
	height += 200
	tt.Frame()
	tt.Advance(50 * time.Millisecond)
	grown, ok := tt.Find("底部标记")
	if !ok || grown.Y < afterWheel.Y+150 {
		t.Fatalf("阅读中内容增长不应把视口带回底部: before=%v after=%v", afterWheel.Y, grown.Y)
	}

	if err := tt.Click("回到底部"); err != nil {
		t.Fatalf("点击回到底部: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if tt.HasText("回到底部") {
		t.Fatal("点击回到底部后按钮应消失")
	}
	back, ok := tt.Find("底部标记")
	if !ok || back.Y < 200 {
		t.Fatalf("点击后应回到底部: %v", back)
	}

	// 跟随状态下流式增长继续贴底（标记位置基本不变）。
	height += 200
	tt.Frame()
	tt.Frame()
	staying, ok := tt.Find("底部标记")
	if !ok || staying.Y < back.Y-10 || staying.Y > back.Y+10 {
		t.Fatalf("跟随底部时内容增长应继续贴底: before=%v after=%v", back.Y, staying.Y)
	}

	// 流式增长同时上滑：应退出跟随并离开底部，而不是每帧被拉回。
	beforeStream := staying.Y
	for i := 0; i < 6; i++ {
		height += 80
		tt.Frame()
		tt.Wheel(100, 100, 0, -80)
		tt.Advance(30 * time.Millisecond)
	}
	tt.Frame()
	if !tt.HasText("回到底部") {
		t.Fatal("流式增长中上滑也应退出跟随")
	}
	scrolled, ok := tt.Find("底部标记")
	if !ok || scrolled.Y <= beforeStream+30 {
		t.Fatalf("流式增长中上滑应滚离底部: before=%v after=%v scroll=%+v", beforeStream, scrolled.Y, app.chat.conv.list)
	}
}
