package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"desktop-agent/backend/config"
	"desktop-agent/backend/errcode"
	"desktop-agent/backend/keychain"
	logkit "desktop-agent/backend/logger"
	"desktop-agent/backend/safego"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

const (
	// mcpOAuthAccountPrefix 是钥匙串中 OAuth 会话条目的前缀，后接配置里的 authKey。
	mcpOAuthAccountPrefix = "mcp-oauth:"
	oauthCallbackPath     = "/oauth/callback"
	// oauthInteractiveTimeout 是用户从 UI 触发 OAuth 授权连接时的握手超时：
	// 需给用户在浏览器中登录/确认留出足够时间（普通连接仍为 30 秒）。
	oauthInteractiveTimeout = 5 * time.Minute
)

// savingTokenSource 包装 oauth2.TokenSource：每次 access token 变化时把
// 配置与令牌写回持久化存储（对齐 SDK auth 示例中的保存模式）。
type savingTokenSource struct {
	mu          sync.Mutex
	src         oauth2.TokenSource
	saver       func(*oauth2.Config, *oauth2.Token) error
	config      *oauth2.Config
	accessToken string
}

func newSavingTokenSource(wrapped oauth2.TokenSource, cfg *oauth2.Config, initial *oauth2.Token, saver func(*oauth2.Config, *oauth2.Token) error) oauth2.TokenSource {
	if wrapped == nil || saver == nil {
		return wrapped
	}
	var accessToken string
	if initial != nil {
		accessToken = initial.AccessToken
	}
	return &savingTokenSource{src: wrapped, saver: saver, config: cfg, accessToken: accessToken}
}

func (s *savingTokenSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, err := s.src.Token()
	if err != nil {
		return nil, err
	}
	if s.config != nil && tok != nil && s.accessToken != tok.AccessToken {
		s.accessToken = tok.AccessToken
		// 落盘失败不阻断当前连接（下次仍可重试刷新），但调用方 saver 已记日志。
		_ = s.saver(s.config, tok)
	}
	return tok, nil
}

// oauthCallback 是本地临时回调服务收到的一次授权响应。
type oauthCallback struct {
	code  string
	state string
	iss   string
	err   error
}

// storedOAuthSession 是持久化到钥匙串的 OAuth 会话：客户端注册信息（含刷新令牌
// 所需的 token endpoint/client 凭据）与当前令牌。令牌只在钥匙串中保存，config.json
// 仅保存 authType 与 authKey 标识。
type storedOAuthSession struct {
	Config oauth2.Config `json:"config"`
	Token  oauth2.Token  `json:"token"`
}

// mcpOAuth 包装 SDK 的 AuthorizationCodeHandler，并实现 auth.OAuthHandler：
// 只有在交互式连接（用户从 UI 触发）期间才允许走浏览器授权；后台自动重连
// 仅使用已保存令牌或刷新令牌，缺少有效授权时直接返回可操作的错误提示。
type mcpOAuth struct {
	name        string
	handler     *auth.AuthorizationCodeHandler
	interactive atomic.Bool
	closeOnce   sync.Once
	closeFunc   func()
	log         *slog.Logger
}

func (o *mcpOAuth) TokenSource(ctx context.Context) (oauth2.TokenSource, error) {
	return o.handler.TokenSource(ctx)
}

func (o *mcpOAuth) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	if !o.interactive.Load() {
		if resp != nil && resp.Body != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		return errcode.Errorf(errcode.ErrMcpServerRequiresOAuthAuthorization, o.name)
	}
	return o.handler.Authorize(ctx, req, resp)
}

// Close 结束交互授权窗口并关闭本地回调监听（幂等）。
func (o *mcpOAuth) Close() {
	if o == nil {
		return
	}
	o.interactive.Store(false)
	o.closeOnce.Do(func() {
		if o.closeFunc != nil {
			o.closeFunc()
		}
	})
}

func oauthInteractionRequiredMessage(name string) string {
	return errcode.Errorf(errcode.ErrMcpServerRequiresOAuthAuthorization, name).Error()
}

// newMCPOAuth 按服务器配置构建 OAuth 处理器；非 OAuth 配置返回 (nil, nil)。
// 交互模式下启动 127.0.0.1 临时回调监听并在授权完成后关闭；后台模式不启动监听，
// 也不允许触发浏览器授权。
func newMCPOAuth(cfg config.MCPServerConfig, name string, store keychain.Store, openURL func(string), interactive bool, loggers ...*slog.Logger) (*mcpOAuth, error) {
	if config.NormalizeMCPAuthType(cfg.AuthType) != config.MCPAuthOAuth {
		return nil, nil
	}
	if store == nil {
		return nil, errcode.Errorf(errcode.ErrOauthForMcpServerRequiresSecretStorageWhichIsUnavailable, name)
	}
	authKey := strings.TrimSpace(cfg.AuthKey)
	if authKey == "" {
		return nil, errcode.Errorf(errcode.ErrMcpServerIsMissingAnOauthSecretId, name)
	}
	account := mcpOAuthAccountPrefix + authKey
	log := logkit.Or(loggers...)
	// OAuth 元数据/注册/换取/刷新令牌的请求统一走独立客户端并设超时；
	// MCP 连接本身可能长驻（SSE），不能混用带超时的客户端。
	// 与 MCP 数据连接共用受限传输层（禁代理、拦截链路本地/云元数据、校验重定向）。
	oauthHTTPClient := newMCPHTTPClient(30 * time.Second)

	redirectURL := "http://127.0.0.1" + oauthCallbackPath
	var closeFn func()
	var callbacks chan oauthCallback
	if interactive {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, errcode.Errorf(errcode.ErrFailedToStartOauthLocalCallbackListener, err)
		}
		redirectURL = (&url.URL{
			Scheme: "http",
			Host:   ln.Addr().String(),
			Path:   oauthCallbackPath,
		}).String()
		callbacks = make(chan oauthCallback, 1)
		mux := http.NewServeMux()
		mux.HandleFunc(oauthCallbackPath, func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			cb := oauthCallback{
				code:  q.Get("code"),
				state: q.Get("state"),
				iss:   q.Get("iss"),
			}
			if e := q.Get("error"); e != "" {
				if desc := q.Get("error_description"); desc != "" {
					cb.err = errcode.Errorf(errcode.ErrOauthAuthorizationFailed3, e, desc)
				} else {
					cb.err = errcode.Errorf(errcode.ErrOauthAuthorizationFailed, e)
				}
			}
			select {
			case callbacks <- cb:
			default:
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if cb.err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, "<!doctype html><meta charset=\"utf-8\"><title>OAuth 授权失败</title><p>OAuth 授权失败，请返回 Desktop Agent 查看详情。</p>")
				return
			}
			_, _ = io.WriteString(w, "<!doctype html><meta charset=\"utf-8\"><title>OAuth 授权完成</title><p>OAuth 授权完成，可以关闭此页面并返回 Desktop Agent。</p>")
		})
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		safego.Go("mcp.oauthCallback", func() {
			_ = srv.Serve(ln)
		})
		closeFn = func() { _ = srv.Close() }
	}

	o := &mcpOAuth{name: name, closeFunc: closeFn, log: log}
	o.interactive.Store(interactive)

	// 恢复已保存的 OAuth 会话；损坏的条目只记 warn 并视为无授权，允许重新授权覆盖。
	var initialTS oauth2.TokenSource
	if savedCfg, tok, err := loadOAuthSession(store, account); err != nil {
		log.Warn("mcp: failed to load oauth session", "server", name, "error", err)
	} else if savedCfg != nil && tok != nil {
		refreshCtx := context.WithValue(context.Background(), oauth2.HTTPClient, oauthHTTPClient)
		wrapped := savedCfg.TokenSource(refreshCtx, tok)
		initialTS = newSavingTokenSource(wrapped, savedCfg, tok, oauthSessionSaver(store, account, name, log))
	}

	fetcher := func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		if !o.interactive.Load() {
			return nil, errcode.Errorf(errcode.ErrMcpServerRequiresOAuthAuthorization, name)
		}
		if openURL == nil {
			return nil, errcode.Errorf(errcode.ErrCannotOpenABrowserForOauthAuthorizationOfMcpServerOpeningLinksIsNotSupportedHere, name)
		}
		if args == nil || strings.TrimSpace(args.URL) == "" {
			return nil, errcode.New(errcode.ErrOauthAuthorizationUrlIsEmpty)
		}
		parsed, err := url.Parse(args.URL)
		if err != nil {
			return nil, errcode.Errorf(errcode.ErrInvalidOauthAuthorizationUrl, err)
		}
		wantState := parsed.Query().Get("state")
		if wantState == "" {
			return nil, errcode.New(errcode.ErrOauthAuthorizationUrlIsMissingTheStateParameter)
		}
		openURL(args.URL)
		for {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case cb := <-callbacks:
				if cb.state != wantState {
					continue // 忽略与本次授权 state 不匹配的回调（防 CSRF / 旧回调）
				}
				if cb.err != nil {
					return nil, cb.err
				}
				if cb.code == "" {
					return nil, errcode.New(errcode.ErrOauthCallbackIsMissingTheAuthorizationCode)
				}
				return &auth.AuthorizationResult{Code: cb.code, State: cb.state, Iss: cb.iss}, nil
			}
		}
	}

	handlerCfg := &auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				RedirectURIs:  []string{redirectURL},
				GrantTypes:    []string{"authorization_code", "refresh_token"},
				ResponseTypes: []string{"code"},
				ClientName:    "Desktop Agent",
			},
		},
		RedirectURL:              redirectURL,
		AuthorizationCodeFetcher: fetcher,
		RequestRefreshToken:      true,
		Client:                   oauthHTTPClient,
		InitialTokenSource:       initialTS,
		NewTokenSource: func(ctx context.Context, cfg *oauth2.Config, token *oauth2.Token) (oauth2.TokenSource, error) {
			if err := saveOAuthSession(store, account, cfg, token); err != nil {
				return nil, err
			}
			return newSavingTokenSource(cfg.TokenSource(ctx, token), cfg, token, oauthSessionSaver(store, account, name, log)), nil
		},
	}
	handler, err := auth.NewAuthorizationCodeHandler(handlerCfg)
	if err != nil {
		o.Close()
		return nil, errcode.Errorf(errcode.ErrFailedToStartOauthAuthorization, err)
	}
	o.handler = handler
	return o, nil
}

func oauthSessionSaver(store keychain.Store, account, name string, log *slog.Logger) func(*oauth2.Config, *oauth2.Token) error {
	return func(cfg *oauth2.Config, token *oauth2.Token) error {
		if err := saveOAuthSession(store, account, cfg, token); err != nil {
			log.Warn("mcp: failed to save oauth session", "server", name, "error", err)
			return err
		}
		return nil
	}
}

func loadOAuthSession(store keychain.Store, account string) (*oauth2.Config, *oauth2.Token, error) {
	raw, err := store.Get(account)
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil, nil
	}
	var session storedOAuthSession
	if err := json.Unmarshal([]byte(raw), &session); err != nil {
		return nil, nil, errcode.Errorf(errcode.ErrFailedToParseOauthSession, err)
	}
	if session.Token.AccessToken == "" && session.Token.RefreshToken == "" {
		return nil, nil, nil
	}
	if session.Config.Endpoint.TokenURL == "" {
		return nil, nil, errcode.New(errcode.ErrOauthSessionIsMissingTheTokenEndpoint)
	}
	return &session.Config, &session.Token, nil
}

func saveOAuthSession(store keychain.Store, account string, cfg *oauth2.Config, token *oauth2.Token) error {
	if cfg == nil || token == nil {
		return errcode.New(errcode.ErrOauthSessionIsEmpty)
	}
	data, err := json.Marshal(storedOAuthSession{Config: *cfg, Token: *token})
	if err != nil {
		return errcode.Errorf(errcode.ErrFailedToSerializeOauthSession, err)
	}
	if err := store.Set(account, string(data)); err != nil {
		return errcode.Errorf(errcode.ErrFailedToSaveOauthToken, err)
	}
	return nil
}

// oauthRoundTripper 为不支持 OAuthHandler 的传输（SSE）提供 Bearer 注入与
// 401/403 后授权并重试一次的能力；仅对首次请求的 origin 附带令牌，跨主机
// 重定向时主动移除 Authorization，行为与 headerRoundTripper 的凭据保护一致。
type oauthRoundTripper struct {
	base         http.RoundTripper
	oauth        auth.OAuthHandler
	mu           sync.Mutex
	originHost   string
	originScheme string
}

func (t *oauthRoundTripper) sameOrigin(u *url.URL) bool {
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

func (t *oauthRoundTripper) setAuthorization(req *http.Request) error {
	if !t.sameOrigin(req.URL) {
		req.Header.Del("Authorization")
		return nil
	}
	ts, err := t.oauth.TokenSource(req.Context())
	if err != nil {
		return err
	}
	if ts == nil {
		return nil
	}
	token, err := ts.Token()
	if err != nil {
		var retrieveErr *oauth2.RetrieveError
		if errors.As(err, &retrieveErr) && retrieveErr.ErrorCode == "invalid_grant" {
			// 刷新令牌失效时跳过 Authorization，让服务端返回 401 以触发重新授权。
			req.Header.Del("Authorization")
			return nil
		}
		return err
	}
	if token != nil && token.AccessToken != "" {
		req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	}
	return nil
}

func (t *oauthRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	// 401/403 授权后需要重放请求：提前保存请求体，供第二次发送复用。
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	newRequest := func() (*http.Request, error) {
		out := req.Clone(req.Context())
		if body != nil {
			out.Body = io.NopCloser(bytes.NewReader(body))
			out.ContentLength = int64(len(body))
			out.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(body)), nil
			}
		}
		if err := t.setAuthorization(out); err != nil {
			return nil, err
		}
		return out, nil
	}
	out, err := newRequest()
	if err != nil {
		return nil, err
	}
	resp, err := t.base.RoundTrip(out)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		if err := t.oauth.Authorize(req.Context(), out, resp); err != nil {
			return nil, err
		}
		retry, err := newRequest()
		if err != nil {
			return nil, err
		}
		return t.base.RoundTrip(retry)
	}
	return resp, nil
}

// httpClientWithOAuth 在既有客户端（含自定义头保护）外再包一层 OAuth 传输。
func httpClientWithOAuth(base *http.Client, oauth auth.OAuthHandler) *http.Client {
	rt := http.RoundTripper(newMCPTransport())
	timeout := time.Duration(0)
	var checkRedirect func(*http.Request, []*http.Request) error = checkMCPRedirect
	if base != nil {
		if base.Transport != nil {
			rt = base.Transport
		}
		timeout = base.Timeout
		if base.CheckRedirect != nil {
			checkRedirect = base.CheckRedirect
		}
	}
	return &http.Client{
		Transport:     &oauthRoundTripper{base: rt, oauth: oauth},
		Timeout:       timeout,
		CheckRedirect: checkRedirect,
	}
}
