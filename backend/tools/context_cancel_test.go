package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 编译期断言：5 个长耗时工具都实现 ContextTool，让 ExecuteTool 把回合 ctx 传下去。
var (
	_ ContextTool = (*WebFetchTool)(nil)
	_ ContextTool = (*WebSearchTool)(nil)
	_ ContextTool = (*GitStatusTool)(nil)
	_ ContextTool = (*GitDiffTool)(nil)
	_ ContextTool = (*GitLogTool)(nil)
)

func TestWebFetchExecuteWithContextCancelsImmediately(t *testing.T) {
	// 本地服务器挂起直到请求 ctx 取消：验证 ExecuteWithContext 走 ctx 立即返回，而非等满 10s 超时。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	wt := &WebFetchTool{client: srv.Client()}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		wt.ExecuteWithContext(ctx, `{"url":"`+srv.URL+`"}`)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("取消 ctx 后 web_fetch 未在 3s 内返回（应即时取消而非等 10s 超时）")
	}
}

func TestWebSearchExecuteWithContextCancelsImmediately(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	ws := &WebSearchTool{client: srv.Client(), ddgEndpoint: srv.URL}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ws.ExecuteWithContext(ctx, `{"query":"test"}`)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("取消 ctx 后 web_search 未在 3s 内返回")
	}
}

func TestGitToolsContextCancellation(t *testing.T) {
	g := &GitStatusTool{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, status := g.ExecuteWithContext(ctx, `{}`)
	if status != ToolStatusError || out == "" {
		t.Fatalf("已取消 ctx 下 git 应立即返回错误：out=%q status=%v", out, status)
	}
}
