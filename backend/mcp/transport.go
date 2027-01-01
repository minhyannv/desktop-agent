package mcp

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"

	"desktop-agent/backend/config"
	"desktop-agent/backend/errcode"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/safeenv"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// stderrCap 是 stdio 子进程 stderr 有界缓冲的上限：超限丢头部保尾部
// （尾部通常是崩溃前的最后几行诊断）。
const stderrCap = 8 * 1024

// stderrBuf 是 stdio MCP 子进程 stderr 的有界缓冲。
// 服务器启动失败时，Node/Python 等运行时的诊断信息全部写往 stderr，
// 不接管就全部被丢弃，UI 只能看到 SDK 的「连接失败」，无法排障。
type stderrBuf struct {
	mu   sync.Mutex
	data []byte
}

// Write 实现 io.Writer（exec.Command.Stderr）。
func (b *stderrBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if len(b.data) > stderrCap {
		b.data = b.data[len(b.data)-stderrCap:]
	}
	return len(p), nil
}

// tail 返回缓冲内容（已是最近 stderrCap 字节）；nil 接收者返回空串。
func (b *stderrBuf) tail() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
}

// buildTransport 按配置构建 MCP 传输层（stdio / sse / http 三分支），返回传输、stderr 缓冲与错误。
// stdio 分支接管子进程 stderr 用于失败诊断，父环境打底后合并用户配置环境变量。
// sse / http 分支经 RoundTripper 把配置的 Headers 注入每个请求，无 stderr 缓冲。
// ctx 为管理器生命周期 ctx（非握手超时）：ctx 结束时回收 stdio 子进程，避免父进程退出后遗留孤儿。
func buildTransport(ctx context.Context, cfg config.MCPServerConfig, name string, loggers ...*slog.Logger) (mcp.Transport, *stderrBuf, error) {
	if config.NormalizeMCPAuthType(cfg.AuthType) == config.MCPAuthOAuth {
		return nil, nil, errcode.Errorf(errcode.ErrMcpServerOAuthRequiresHandler, name)
	}
	return buildTransportWithOAuth(ctx, cfg, name, nil, loggers...)
}

// buildTransportWithOAuth 与 buildTransport 相同，但允许为远程传输注入 OAuth 处理器：
// http 使用 StreamableClientTransport 自带的 OAuthHandler；sse 通过 oauthRoundTripper
// 注入 Bearer 并在 401/403 后授权重试一次。
func buildTransportWithOAuth(ctx context.Context, cfg config.MCPServerConfig, name string, oauth *mcpOAuth, loggers ...*slog.Logger) (mcp.Transport, *stderrBuf, error) {
	log := logkit.Or(loggers...)
	switch cfg.Transport {
	case config.TransportSSE:
		if cfg.URL == "" {
			return nil, nil, errcode.Errorf(errcode.ErrMcpSseHasNoUrlConfigured, name)
		}
		client := httpClientWithHeaders(cfg.Headers)
		if oauth != nil {
			client = httpClientWithOAuth(client, oauth)
		}
		return &mcp.SSEClientTransport{
			Endpoint:   cfg.URL,
			HTTPClient: client,
		}, nil, nil
	case config.TransportHTTP:
		if cfg.URL == "" {
			return nil, nil, errcode.Errorf(errcode.ErrMcpHttpHasNoUrlConfigured, name)
		}
		tr := &mcp.StreamableClientTransport{
			Endpoint:   cfg.URL,
			HTTPClient: httpClientWithHeaders(cfg.Headers),
		}
		if oauth != nil {
			tr.OAuthHandler = oauth
		}
		return tr, nil, nil
	case config.TransportStdio:
		if oauth != nil {
			return nil, nil, errcode.Errorf(errcode.ErrMcpStdioDoesNotSupportOAuth, name)
		}
		if cfg.Command == "" {
			return nil, nil, errcode.Errorf(errcode.ErrMcpStdioHasNoCommandConfigured, name)
		}
		cmd := exec.CommandContext(ctx, cfg.Command, cfg.Args...)
		// 父环境打底、用户配置覆盖：cmd.Env 非 nil 即整体替换，只写 cfg.Env 会丢 PATH/HOME 等。
		// 打底前剥离主机凭据（AWS_SECRET_ACCESS_KEY / GH_TOKEN 等），无论 cfg.Env 是否为空都执行，
		// 否则子进程会继承父进程全部秘密。
		// 用户为服务器显式配置的 cfg.Env 属有意授权（常含该服务器自己的 API key），不做过滤。
		base, stripped := safeenv.Filter(os.Environ())
		if len(stripped) > 0 {
			log.Debug("mcp: stripped sensitive env vars for stdio server",
				"server", name, "keys", stripped)
		}
		cmd.Env = append(base, cfg.Env...)
		stderr := &stderrBuf{}
		cmd.Stderr = stderr
		configureStdioProcess(cmd) // 设置进程组/进程树取消与 WaitDelay，杜绝孙进程孤儿
		return &mcp.CommandTransport{Command: cmd}, stderr, nil
	}
	return nil, nil, errcode.Errorf(errcode.ErrMcpServerUsesUnsupportedTransport, name, cfg.Transport)
}

// headerRoundTripper 在请求上补注入配置的 HTTP 头（Authorization、X-Api-Key 等）。
// originHost 锁住首次请求主机：跨主机重定向不注入，并主动删除这些头。
// 初始请求可能已由 SDK 或调用方带上同名头，Go 仅剥离少数敏感头，故主动删除才是确定的保证。
type headerRoundTripper struct {
	base         http.RoundTripper
	headers      map[string]string
	mu           sync.Mutex
	originHost   string
	originScheme string
}

func (t *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	// RoundTripper 不应原地改写调用方请求：克隆后改头，避免 SDK 重试或并发复用同一请求模板时串头/竞态。
	out := req.Clone(req.Context())
	if t.sameOrigin(out.URL) {
		for k, v := range t.headers {
			out.Header.Set(k, v)
		}
	} else {
		for k := range t.headers {
			out.Header.Del(k)
		}
	}
	return t.base.RoundTrip(out)
}

// sameOrigin 以首次请求的 scheme+host 为准：同主机换路径或 http→https 升级
// 保留自定义头；跨主机或 https→http 降级（会把凭据发到明文连接）剥离全部自定义头。
func (t *headerRoundTripper) sameOrigin(u *url.URL) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	scheme := strings.ToLower(u.Scheme)
	if t.originHost == "" {
		t.originHost = u.Host
		t.originScheme = scheme
		return true
	}
	if t.originHost != u.Host {
		return false
	}
	if t.originScheme == "https" && scheme == "http" {
		return false
	}
	return true
}

// httpClientWithHeaders 返回带受约束传输层的 HTTP 客户端，并按需附加自定义头。
// 即使没有自定义头也必须返回非 nil 客户端，避免 SDK 回退到 http.DefaultTransport 绕过 MCP 网络策略。
func httpClientWithHeaders(headers map[string]string) *http.Client {
	return &http.Client{
		Transport: &headerRoundTripper{
			base:    newMCPTransport(),
			headers: headers,
		},
		CheckRedirect: checkMCPRedirect,
	}
}

// failWithStderr 拼接失败消息与 stdio 子进程的 stderr 尾部诊断
// （非 stdio 传输或无输出时原样返回 base）。
func failWithStderr(base string, stderr *stderrBuf) string {
	if tail := stderr.tail(); tail != "" {
		return base + "\nServer stderr:\n" + tail
	}
	return base
}
