package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"

	"desktop-agent/backend/config"
)

// memKeychain 是内存版 keychain.Store，用于隔离测试 OAuth 令牌持久化。
type memKeychain struct {
	mu   sync.Mutex
	data map[string]string
}

func newMemKeychain() *memKeychain { return &memKeychain{data: map[string]string{}} }

func (s *memKeychain) Get(account string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data[account], nil
}

func (s *memKeychain) Set(account, secret string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[account] = secret
	return nil
}

func (s *memKeychain) Delete(account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, account)
	return nil
}

func (s *memKeychain) Available() bool { return true }
func (s *memKeychain) Kind() string    { return "memory" }

type fakeOAuthCode struct {
	clientID    string
	redirectURI string
	challenge   string
}

// fakeOAuthServer 模拟 MCP 规范所需的 OAuth 授权服务器：元数据发现、动态客户端
// 注册、授权码 + PKCE 换取令牌与刷新令牌。openURL 模拟浏览器访问授权页并回调。
type fakeOAuthServer struct {
	t      *testing.T
	server *httptest.Server

	mu            sync.Mutex
	clients       map[string]string // client_id -> client_secret
	redirectURIs  []string
	codes         map[string]fakeOAuthCode
	accessTokens  map[string]bool
	refreshTokens map[string]bool
	seq           int
	expiresIn     int
	refreshCount  int
	registerCount int
}

func newFakeOAuthServer(t *testing.T, expiresIn int) *fakeOAuthServer {
	t.Helper()
	if expiresIn == 0 {
		expiresIn = 3600
	}
	a := &fakeOAuthServer{
		t:             t,
		clients:       map[string]string{},
		codes:         map[string]fakeOAuthCode{},
		accessTokens:  map[string]bool{},
		refreshTokens: map[string]bool{},
		expiresIn:     expiresIn,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-authorization-server", a.handleMetadata)
	mux.HandleFunc("/register", a.handleRegister)
	mux.HandleFunc("/token", a.handleToken)
	a.server = httptest.NewServer(mux)
	t.Cleanup(a.server.Close)
	return a
}

func (a *fakeOAuthServer) URL() string { return a.server.URL }

func (a *fakeOAuthServer) handleMetadata(w http.ResponseWriter, _ *http.Request) {
	meta := map[string]any{
		"issuer":                                         a.URL(),
		"authorization_endpoint":                         a.URL() + "/authorize",
		"token_endpoint":                                 a.URL() + "/token",
		"registration_endpoint":                          a.URL() + "/register",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"client_secret_post"},
		"authorization_response_iss_parameter_supported": true,
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(meta)
}

func (a *fakeOAuthServer) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var meta struct {
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(r.Body).Decode(&meta); err != nil || len(meta.RedirectURIs) == 0 {
		http.Error(w, "bad registration", http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	a.seq++
	clientID := fmt.Sprintf("client-%d", a.seq)
	secret := fmt.Sprintf("secret-%d", a.seq)
	for _, uri := range meta.RedirectURIs {
		a.redirectURIs = append(a.redirectURIs, uri)
	}
	a.clients[clientID] = secret
	a.registerCount++
	a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"client_id":                  clientID,
		"client_secret":              secret,
		"redirect_uris":              meta.RedirectURIs,
		"token_endpoint_auth_method": "client_secret_post",
	})
}

func (a *fakeOAuthServer) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "form", http.StatusBadRequest)
		return
	}
	clientID := r.Form.Get("client_id")
	clientSecret := r.Form.Get("client_secret")
	if u, p, ok := r.BasicAuth(); ok {
		clientID, clientSecret = u, p
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if secret, ok := a.clients[clientID]; !ok || secret != clientSecret {
		http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
		return
	}
	switch r.Form.Get("grant_type") {
	case "authorization_code":
		code := r.Form.Get("code")
		info, ok := a.codes[code]
		if !ok || info.clientID != clientID || r.Form.Get("redirect_uri") != info.redirectURI {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		verifier := r.Form.Get("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != info.challenge {
			http.Error(w, `{"error":"invalid_grant","error_description":"pkce"}`, http.StatusBadRequest)
			return
		}
		delete(a.codes, code)
		access, refresh := a.issueLocked()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  access,
			"refresh_token": refresh,
			"token_type":    "Bearer",
			"expires_in":    a.expiresIn,
		})
	case "refresh_token":
		rt := r.Form.Get("refresh_token")
		if !a.refreshTokens[rt] {
			http.Error(w, `{"error":"invalid_grant","error_description":"refresh"}`, http.StatusBadRequest)
			return
		}
		a.refreshCount++
		access, refresh := a.issueLocked()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  access,
			"refresh_token": refresh,
			"token_type":    "Bearer",
			"expires_in":    a.expiresIn,
		})
	default:
		http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
	}
}

func (a *fakeOAuthServer) issueLocked() (access, refresh string) {
	a.seq++
	access = fmt.Sprintf("access-%d", a.seq)
	refresh = fmt.Sprintf("refresh-%d", a.seq)
	a.accessTokens[access] = true
	a.refreshTokens[refresh] = true
	return access, refresh
}

func (a *fakeOAuthServer) validToken(tok string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.accessTokens[tok]
}

func (a *fakeOAuthServer) invalidateAll() {
	a.mu.Lock()
	a.accessTokens = map[string]bool{}
	a.mu.Unlock()
}

func (a *fakeOAuthServer) refreshes() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.refreshCount
}

func (a *fakeOAuthServer) registrations() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.registerCount
}

// browserOpener 返回模拟浏览器的打开链接回调：校验授权 URL 参数后直接请求本地
// 回调地址完成授权码发放。
func (a *fakeOAuthServer) browserOpener(opened *atomic.Int32) func(string) {
	return func(raw string) {
		if opened != nil {
			opened.Add(1)
		}
		u, err := url.Parse(raw)
		if err != nil {
			a.t.Errorf("授权 URL 解析失败: %v", err)
			return
		}
		q := u.Query()
		clientID := q.Get("client_id")
		redirectURI := q.Get("redirect_uri")
		state := q.Get("state")
		challenge := q.Get("code_challenge")
		a.mu.Lock()
		_, clientOK := a.clients[clientID]
		redirectOK := false
		for _, uri := range a.redirectURIs {
			if uri == redirectURI {
				redirectOK = true
				break
			}
		}
		code := fmt.Sprintf("code-%d-%d", a.seq, len(a.codes)+1)
		if clientOK && redirectOK && challenge != "" && state != "" {
			a.codes[code] = fakeOAuthCode{clientID: clientID, redirectURI: redirectURI, challenge: challenge}
		}
		a.mu.Unlock()
		if !clientOK || !redirectOK || challenge == "" || state == "" {
			a.t.Errorf("授权请求参数非法: client=%q redirect=%q challenge=%q state=%q", clientID, redirectURI, challenge, state)
			return
		}
		callback := redirectURI + "?code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(state) +
			"&iss=" + url.QueryEscape(a.URL())
		resp, err := http.Get(callback)
		if err != nil {
			a.t.Errorf("请求回调地址失败: %v", err)
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			a.t.Errorf("回调响应状态 = %d, want 200", resp.StatusCode)
		}
	}
}

func newProtectedStreamableServer(t *testing.T, as *fakeOAuthServer) *httptest.Server {
	t.Helper()
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "protected-streamable", Version: "1"}, nil)
	mcpHandler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return server }, nil)
	var ts *httptest.Server
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/oauth-protected-resource" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource":              ts.URL + "/mcp",
				"authorization_servers": []string{as.URL()},
			})
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/mcp") {
			http.NotFound(w, r)
			return
		}
		const prefix = "Bearer "
		authz := r.Header.Get("Authorization")
		if !strings.HasPrefix(authz, prefix) || !as.validToken(strings.TrimPrefix(authz, prefix)) {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, ts.URL))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mcpHandler.ServeHTTP(w, r)
	})
	ts = httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts
}

func newProtectedSSEServer(t *testing.T, as *fakeOAuthServer) *httptest.Server {
	t.Helper()
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "protected-sse", Version: "1"}, nil)
	sseHandler := mcpsdk.NewSSEHandler(func(*http.Request) *mcpsdk.Server { return server }, nil)
	var ts *httptest.Server
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/oauth-protected-resource" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource":              ts.URL + "/sse",
				"authorization_servers": []string{as.URL()},
			})
			return
		}
		const prefix = "Bearer "
		authz := r.Header.Get("Authorization")
		if !strings.HasPrefix(authz, prefix) || !as.validToken(strings.TrimPrefix(authz, prefix)) {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, ts.URL))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		sseHandler.ServeHTTP(w, r)
	})
	ts = httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts
}

func oauthTestConfig(t *testing.T, transport, endpoint string) *config.Config {
	t.Helper()
	cfg := config.LoadConfigFrom(filepath.Join(t.TempDir(), "config.json"))
	if err := cfg.SetMCPServer("srv", config.MCPServerConfig{
		Transport: transport,
		URL:       endpoint,
		AuthType:  config.MCPAuthOAuth,
	}); err != nil {
		t.Fatalf("SetMCPServer: %v", err)
	}
	return cfg
}

func storedToken(t *testing.T, store *memKeychain, authKey string) storedOAuthSession {
	t.Helper()
	raw, err := store.Get(mcpOAuthAccountPrefix + authKey)
	if err != nil || raw == "" {
		t.Fatalf("钥匙串未保存 OAuth 会话: raw=%q err=%v", raw, err)
	}
	var session storedOAuthSession
	if err := json.Unmarshal([]byte(raw), &session); err != nil {
		t.Fatalf("解析已保存会话失败: %v", err)
	}
	return session
}

// 首次交互式连接完成 OAuth 授权并保存令牌；重启后（新管理器、非交互）直接用
// 已保存令牌连接，不再触发浏览器；令牌过期经刷新后更新钥匙串。
func TestMCPOAuthInteractiveRestoreAndRefresh(t *testing.T) {
	as := newFakeOAuthServer(t, 3600)
	mcpTS := newProtectedStreamableServer(t, as)
	cfg := oauthTestConfig(t, config.TransportHTTP, mcpTS.URL+"/mcp")
	authKey := cfg.MCPServerConfigs()["srv"].AuthKey
	if authKey == "" {
		t.Fatal("OAuth 配置应生成 authKey")
	}
	store := newMemKeychain()

	var opened atomic.Int32
	m1 := NewMCPManager(cfg, context.Background())
	m1.SetSecretStore(store)
	m1.SetURLOpener(as.browserOpener(&opened))
	if msg := m1.ConnectInteractive("srv"); msg != "" {
		t.Fatalf("首次交互连接失败: %s", msg)
	}
	if opened.Load() != 1 {
		t.Fatalf("首次交互连接应打开浏览器一次, got %d", opened.Load())
	}
	session := storedToken(t, store, authKey)
	if session.Token.AccessToken == "" || session.Token.RefreshToken == "" || session.Config.Endpoint.TokenURL == "" {
		t.Fatalf("已保存会话不完整: %+v", session)
	}
	m1.CloseAll()

	// 重启恢复：非交互连接不得打开浏览器，也不应重新动态注册客户端。
	beforeReg := as.registrations()
	var noBrowser atomic.Int32
	m2 := NewMCPManager(cfg, context.Background())
	m2.SetSecretStore(store)
	m2.SetURLOpener(func(string) { noBrowser.Add(1) })
	if msg := m2.Connect("srv"); msg != "" {
		t.Fatalf("重启后使用已保存令牌连接失败: %s", msg)
	}
	if noBrowser.Load() != 0 {
		t.Fatalf("已保存令牌连接不应打开浏览器, got %d", noBrowser.Load())
	}
	if as.registrations() != beforeReg {
		t.Fatalf("恢复会话不应重新注册客户端: before=%d after=%d", beforeReg, as.registrations())
	}
	m2.CloseAll()

	// 模拟磁盘令牌过期：非交互连接应使用 refresh_token 刷新，并把新令牌写回钥匙串。
	session.Token.AccessToken = "expired-access"
	session.Token.Expiry = time.Now().Add(-time.Hour)
	raw, _ := json.Marshal(session)
	if err := store.Set(mcpOAuthAccountPrefix+authKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	as.invalidateAll()
	m3 := NewMCPManager(cfg, context.Background())
	m3.SetSecretStore(store)
	m3.SetURLOpener(func(string) { t.Error("刷新令牌不应要求浏览器授权") })
	if msg := m3.Connect("srv"); msg != "" {
		t.Fatalf("刷新令牌后连接失败: %s", msg)
	}
	if as.refreshes() != 1 {
		t.Fatalf("应执行一次刷新, got %d", as.refreshes())
	}
	refreshed := storedToken(t, store, authKey)
	if refreshed.Token.AccessToken == "" || refreshed.Token.AccessToken == "expired-access" || !as.validToken(refreshed.Token.AccessToken) {
		t.Fatalf("刷新后钥匙串令牌未更新: %+v", refreshed.Token)
	}
	m3.CloseAll()
}

// 后台/非交互连接遇到未授权 OAuth 服务器时不得弹浏览器，返回可操作提示。
func TestMCPOAuthNonInteractiveRequiresUserAction(t *testing.T) {
	as := newFakeOAuthServer(t, 3600)
	mcpTS := newProtectedStreamableServer(t, as)
	cfg := oauthTestConfig(t, config.TransportHTTP, mcpTS.URL+"/mcp")
	store := newMemKeychain()

	var opened atomic.Int32
	m := NewMCPManager(cfg, context.Background())
	m.SetSecretStore(store)
	m.SetURLOpener(func(u string) { opened.Add(1) })
	defer m.CloseAll()
	msg := m.Connect("srv")
	if msg == "" || !strings.Contains(msg, "授权并连接") {
		t.Fatalf("非交互未授权应提示用户授权, got %q", msg)
	}
	if opened.Load() != 0 {
		t.Fatalf("非交互连接不得弹浏览器, got %d", opened.Load())
	}
	if as.registrations() != 0 {
		t.Fatalf("非交互未授权不应触发动态注册, got %d", as.registrations())
	}
	statuses := m.ServerStatuses()
	if len(statuses) != 1 || statuses[0].AuthType != config.MCPAuthOAuth || !strings.Contains(statuses[0].LastError, "授权并连接") {
		t.Fatalf("状态快照应暴露 OAuth 类型与可操作错误: %+v", statuses)
	}
}

// 缺少密钥存储或密钥标识时 OAuth 连接明确失败，而不是静默降级为无认证。
func TestMCPOAuthRequiresSecretStore(t *testing.T) {
	as := newFakeOAuthServer(t, 3600)
	mcpTS := newProtectedStreamableServer(t, as)
	cfg := oauthTestConfig(t, config.TransportHTTP, mcpTS.URL+"/mcp")
	m := NewMCPManager(cfg, context.Background())
	defer m.CloseAll()
	msg := m.ConnectInteractive("srv")
	if !strings.Contains(msg, "密钥存储") {
		t.Fatalf("缺少密钥存储应明确报错, got %q", msg)
	}
}

// SSE 传输经 oauthRoundTripper 注入 Bearer；首次交互授权后可连接并发现工具，
// 重启后非交互复用已保存令牌。
func TestMCPOAuthSSEInteractiveAndRestore(t *testing.T) {
	as := newFakeOAuthServer(t, 3600)
	sseTS := newProtectedSSEServer(t, as)
	cfg := oauthTestConfig(t, config.TransportSSE, sseTS.URL+"/sse")
	store := newMemKeychain()

	var opened atomic.Int32
	m1 := NewMCPManager(cfg, context.Background())
	m1.SetSecretStore(store)
	m1.SetURLOpener(as.browserOpener(&opened))
	if msg := m1.ConnectInteractive("srv"); msg != "" {
		t.Fatalf("SSE 交互连接失败: %s", msg)
	}
	if opened.Load() != 1 {
		t.Fatalf("SSE 交互连接应打开浏览器一次, got %d", opened.Load())
	}
	if !m1.ServerStatuses()[0].Connected {
		t.Fatal("SSE 服务器应已连接")
	}
	m1.CloseAll()

	m2 := NewMCPManager(cfg, context.Background())
	m2.SetSecretStore(store)
	m2.SetURLOpener(func(string) { t.Error("SSE 已保存令牌不应打开浏览器") })
	defer m2.CloseAll()
	if msg := m2.Connect("srv"); msg != "" {
		t.Fatalf("SSE 使用已保存令牌连接失败: %s", msg)
	}
}

// oauthRoundTripper：遇 401 调 Authorize 授权并重试一次；跨主机重定向剥离 Authorization。
func TestOAuthRoundTripperRetryAndStripAuthorization(t *testing.T) {
	var authorized atomic.Int32
	handler := &stubOAuthHandler{
		token: "old-token",
		authorize: func(resp *http.Response) error {
			authorized.Add(1)
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			return nil
		},
	}
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer new-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer mcpSrv.Close()
	handler.afterAuthorize = "new-token"

	client := httpClientWithOAuth(nil, handler)
	resp, err := client.Get(mcpSrv.URL + "/mcp")
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("授权重试后应成功: status=%d body=%q", resp.StatusCode, body)
	}
	if authorized.Load() != 1 {
		t.Fatalf("401 后应调用一次 Authorize, got %d", authorized.Load())
	}

	// POST 请求体在 401 授权重试后必须完整重放（SSE 的 JSON-RPC POST 依赖此行为）。
	handler.token = "old-token"
	handler.afterAuthorize = "body-token"
	handler.authorize = func(resp *http.Response) error {
		authorized.Add(1)
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.Body.Close()
	}
	var gotBody string
	postSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer body-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		data, _ := io.ReadAll(r.Body)
		gotBody = string(data)
		_, _ = io.WriteString(w, "posted")
	}))
	defer postSrv.Close()
	postClient := httpClientWithOAuth(nil, handler)
	postResp, err := postClient.Post(postSrv.URL+"/messages", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1}`))
	if err != nil {
		t.Fatalf("POST 请求失败: %v", err)
	}
	postBody, _ := io.ReadAll(postResp.Body)
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK || string(postBody) != "posted" || gotBody != `{"jsonrpc":"2.0","id":1}` {
		t.Fatalf("授权重试后 POST 请求体应完整重放: status=%d body=%q sent=%q", postResp.StatusCode, postBody, gotBody)
	}

	// 跨主机重定向：目标主机不得收到 Authorization。
	var gotAuth string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/next", http.StatusFound)
	}))
	defer origin.Close()
	handler.token = "new-token"
	handler.afterAuthorize = "new-token"
	crossClient := httpClientWithOAuth(nil, handler)
	resp2, err := crossClient.Get(origin.URL + "/start")
	if err != nil {
		t.Fatalf("跨主机请求失败: %v", err)
	}
	_ = resp2.Body.Close()
	if gotAuth != "" {
		t.Fatalf("跨主机重定向后不得携带 Authorization, got %q", gotAuth)
	}
}

type stubOAuthHandler struct {
	mu             sync.Mutex
	token          string
	afterAuthorize string
	authorize      func(*http.Response) error
}

func (h *stubOAuthHandler) TokenSource(context.Context) (oauth2.TokenSource, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: h.token}), nil
}

func (h *stubOAuthHandler) Authorize(_ context.Context, _ *http.Request, resp *http.Response) error {
	if h.authorize == nil {
		return nil
	}
	if err := h.authorize(resp); err != nil {
		return err
	}
	h.mu.Lock()
	if h.afterAuthorize != "" {
		h.token = h.afterAuthorize
	}
	h.mu.Unlock()
	return nil
}
