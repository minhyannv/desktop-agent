package mcp

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"desktop-agent/backend/config"
)

// abortBound 是「取消后在飞连接返回」的时间上界断言。
// 握手超时是 30s；对端「接受连接却永不应答」时 SDK 的取消路径实测约 5s 才返回
// （对端拒绝/不通则立即返回），故以 10s 为界：证明是取消生效而不是等到握手超时。
const abortBound = 10 * time.Second

// hangListener 起一个只接受连接、永不应答的 TCP 监听：
// 指向它的 http 传输在 initialize 握手上一直挂起，直到 ctx 取消。
func hangListener(t *testing.T) net.Addr {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(io.Discard, conn) }() // 挂住连接：读完即丢，不回任何字节
		}
	}()
	return ln.Addr()
}

// newHangManager 构造一个配置了「握手永不应答」服务器 hang 的管理器，
// root 为其生命周期 ctx。
func newHangManager(t *testing.T, root context.Context) *MCPManager {
	t.Helper()
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	sc := config.MCPServerConfig{Transport: config.TransportHTTP, URL: "http://" + hangListener(t).String(), Enabled: true}
	if err := cfg.SetMCPServer("hang", sc); err != nil {
		t.Fatalf("SetMCPServer: %v", err)
	}
	return NewMCPManager(cfg, root)
}

// startConnect 后台发起连接，并等到它确实进入在飞状态（connecting 标记已置位）。
func startConnect(t *testing.T, m *MCPManager) <-chan string {
	t.Helper()
	done := make(chan string, 1)
	go func() { done <- m.Connect("hang") }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		inFlight := m.connecting["hang"] != nil
		m.mu.Unlock()
		if inFlight {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("连接未进入在飞状态")
		}
		select {
		case msg := <-done:
			t.Fatalf("连接提前返回：%q（服务器应挂住握手）", msg)
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	return done
}

// 根 ctx 取消（Shutdown 的第一步）必须中止在飞连接的握手，不等 30s 超时；
// 此后的连接尝试同样快速失败。
func TestConnectAbortedByRootCancel(t *testing.T) {
	root, cancel := context.WithCancel(context.Background())
	m := newHangManager(t, root)

	done := startConnect(t, m)
	start := time.Now()
	cancel()

	select {
	case msg := <-done:
		if elapsed := time.Since(start); elapsed > abortBound {
			t.Errorf("根 ctx 取消后握手应在 %v 内中止（握手超时为 30s），实际耗时 %v", abortBound, elapsed)
		}
		if !strings.Contains(msg, "hang") || strings.Contains(msg, "Discovered") {
			t.Errorf("中止后应返回连接失败信息，got %q", msg)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("根 ctx 取消后在飞连接未中止（等到了握手超时）")
	}
	for _, st := range m.ServerStatuses() {
		if st.Name == "hang" && st.Connected {
			t.Error("中止的连接不应被登记为已连接")
		}
	}

	m.CloseAll()
	if msg := m.Connect("hang"); !strings.Contains(msg, "Shutting down") {
		t.Errorf("CloseAll 后应拒绝新连接，got %q", msg)
	}
	m.mu.Lock()
	connecting := m.connecting["hang"] != nil
	m.mu.Unlock()
	if connecting {
		t.Error("被拒绝的连接不应残留 connecting 标记")
	}
}

// Disconnect 需取消正在进行的连接并立即可再次发起新连接，旧代际收尾不得删除新代际标记。
func TestDisconnectCancelsInFlightConnect(t *testing.T) {
	m := newHangManager(t, context.Background())
	defer m.CloseAll()

	done := startConnect(t, m)
	start := time.Now()
	if !m.Disconnect("hang") {
		t.Fatal("存在在飞连接时 Disconnect 应返回 true")
	}
	select {
	case msg := <-done:
		if elapsed := time.Since(start); elapsed > abortBound {
			t.Errorf("Disconnect 后握手应在 %v 内中止，实际 %v", abortBound, elapsed)
		}
		if !strings.Contains(msg, "hang") || strings.Contains(msg, "Discovered") {
			t.Errorf("中止后应返回失败信息，got %q", msg)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Disconnect 后未中止在飞连接")
	}
	m.mu.Lock()
	connecting := m.connecting["hang"] != nil
	m.mu.Unlock()
	if connecting {
		t.Error("被取消的连接收尾后不应残留 connecting 标记")
	}
	for _, st := range m.ServerStatuses() {
		if st.Name == "hang" && st.Connected {
			t.Error("被取消的连接不应登记为已连接")
		}
	}
	if m.Disconnect("hang") {
		t.Error("已取消且无连接的服务器再次 Disconnect 应返回 false")
	}
}

// CloseAll 必须等在飞连接收尾后才返回（Shutdown 末尾调用，返回时不留半开的连接），
// 并且自身即可中止在飞连接 —— 不依赖调用方先取消根 ctx。
func TestCloseAllWaitsForInFlightConnect(t *testing.T) {
	m := newHangManager(t, context.Background())

	done := startConnect(t, m)
	start := time.Now()
	m.CloseAll()
	if elapsed := time.Since(start); elapsed > abortBound {
		t.Errorf("CloseAll 应在 %v 内收尾在飞连接，实际耗时 %v", abortBound, elapsed)
	}

	select {
	case msg := <-done:
		if !strings.Contains(msg, "hang") {
			t.Errorf("在飞连接应以失败收尾，got %q", msg)
		}
	default:
		t.Fatal("CloseAll 返回时在飞连接仍未结束")
	}

	if msg := m.Connect("hang"); !strings.Contains(msg, "Shutting down") {
		t.Errorf("CloseAll 后应拒绝新连接，got %q", msg)
	}
	m.CloseAll() // 幂等：无在飞连接时立即返回
}

// 连接中止后失败原因照常落到状态快照，UI 轮询能看到。
func TestAbortedConnectRecordedOnStatus(t *testing.T) {
	m := newHangManager(t, context.Background())
	done := startConnect(t, m)
	m.CloseAll()
	<-done

	for _, st := range m.ServerStatuses() {
		if st.Name == "hang" {
			if st.Connected || st.LastError == "" {
				t.Errorf("中止的连接不应登记为已连接，且应记录失败原因: %+v", st)
			}
			return
		}
	}
	t.Fatal("状态快照里缺少服务器 hang")
}
