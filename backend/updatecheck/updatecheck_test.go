package updatecheck

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0},
		{"v1.2.3", "1.2.3", 0},
		{"1.2.3", "1.2.4", -1},
		{"1.3.0", "1.2.9", 1},
		{"0.1.0", "0.2.0", -1},
		{"1.2", "1.2.0", 0},
		{"1.10.0", "1.9.0", 1},
		{"2.0", "10.0", -1},
		{"1.2.3-beta", "1.2.3-rc1", -1},
		{"1.2.3-beta", "1.2.3", -1},
		{"1.2.3", "1.2.3-beta", 1},
		{"1.2.3-alpha", "1.2.3-beta", -1},
		{"1.2.3-beta.2", "1.2.3-beta.1", 1},
		{"1.2.3-beta.1", "1.2.3-beta", 1},
		{"1.2.3+build1", "1.2.3", 0},
		{"1.2.4-beta", "1.2.3", 1},
		{"", "0.0.1", -1},
		{"V2.0.0", "v1.9.9", 1},
		{"1.00.01", "1.0.1", 0},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCheckWithClientGitHubRelease(t *testing.T) {
	const digest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if got := r.Header.Get("User-Agent"); got == "" {
			t.Error("缺少 User-Agent")
		}
		if got := r.Header.Get("Accept"); !strings.Contains(got, "json") {
			t.Errorf("Accept = %q, 应包含 json", got)
		}
		w.Header().Set("Content-Type", "application/json")
		assetName := fmt.Sprintf("desktop-agent-0.2.0-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
		fmt.Fprintf(w, `{
			"tag_name": "v0.2.0",
			"html_url": "https://example.com/releases/v0.2.0",
			"body": "修复若干问题",
			"assets": [
				{"name": "checksums.txt"},
				{"name": "%s", "digest": "sha256:%s"}
			]
		}`, assetName, digest)
	}))
	defer srv.Close()

	info, err := CheckWithClient(context.Background(), "0.1.0", srv.URL, srv.Client())
	if err != nil {
		t.Fatalf("CheckWithClient: %v", err)
	}
	if info.Current != "0.1.0" || info.Latest != "v0.2.0" {
		t.Errorf("版本字段不对: %+v", info)
	}
	if !info.HasUpdate {
		t.Error("HasUpdate 应为 true")
	}
	if info.URL != "https://example.com/releases/v0.2.0" || info.Notes != "修复若干问题" {
		t.Errorf("URL/Notes 不对: %+v", info)
	}
	if info.SHA256 != digest {
		t.Errorf("SHA256 = %q, want %q", info.SHA256, digest)
	}
}

func TestCheckWithClientGenericAndNoUpdate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{
			"version": "0.2.0",
			"url": "https://example.com/download/app.bin",
			"notes": "新版本",
			"sha256": "ABCDEF"
		}`)
	}))
	defer srv.Close()

	// 通用格式字段不完整也要正常解析；版本相同不提示更新。
	info, err := CheckWithClient(context.Background(), "v0.2.0", srv.URL, srv.Client())
	if err != nil {
		t.Fatalf("CheckWithClient: %v", err)
	}
	if info.Latest != "0.2.0" || info.URL != "https://example.com/download/app.bin" || info.Notes != "新版本" {
		t.Errorf("解析结果不对: %+v", info)
	}
	if info.HasUpdate {
		t.Error("版本相同 / 当前更新时 HasUpdate 应为 false")
	}

	info, err = CheckWithClient(context.Background(), "0.1.0", srv.URL, srv.Client())
	if err != nil {
		t.Fatalf("CheckWithClient: %v", err)
	}
	if !info.HasUpdate {
		t.Error("0.1.0 -> 0.2.0 应提示更新")
	}
}

func TestCheckWithClientDevNeverUpdates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"version":"9.9.9","url":"https://example.com/app","notes":"","sha256":""}`)
	}))
	defer srv.Close()

	info, err := CheckWithClient(context.Background(), "dev", srv.URL, srv.Client())
	if err != nil {
		t.Fatalf("CheckWithClient: %v", err)
	}
	if info.HasUpdate {
		t.Error("dev 版本不应提示更新")
	}
	if info.Latest != "9.9.9" {
		t.Errorf("Latest = %q, want 9.9.9", info.Latest)
	}
	if info.Current != "dev" {
		t.Errorf("Current = %q, want dev", info.Current)
	}
}

func TestCheckWithClientErrors(t *testing.T) {
	if _, err := CheckWithClient(context.Background(), "1.0.0", "", nil); err == nil || !strings.Contains(err.Error(), "更新源地址为空") {
		t.Errorf("空地址错误 = %v, 期望中文错误", err)
	}
	if _, err := CheckWithClient(context.Background(), "1.0.0", "ftp://example.com/a", nil); err == nil {
		t.Error("非法协议应报错")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/badjson":
			io.WriteString(w, `{not-json`)
		default:
			io.WriteString(w, `{"foo":"bar"}`)
		}
	}))
	defer srv.Close()

	for _, path := range []string{"/500", "/badjson", "/unknown"} {
		if _, err := CheckWithClient(context.Background(), "1.0.0", srv.URL+path, srv.Client()); err == nil {
			t.Errorf("%s 应返回错误", path)
		}
	}
}

func TestCheckRejectsLoopbackViaNetguard(t *testing.T) {
	_, err := Check(context.Background(), "1.0.0", "http://127.0.0.1/update.json")
	if err == nil {
		t.Fatal("netguard 应拒绝回环地址")
	}
}

func TestDownloadWithClientSuccessAndSHA256(t *testing.T) {
	content := []byte("安装包内容-0123456789")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if !strings.Contains(r.Header.Get("Accept"), "octet-stream") {
			t.Errorf("Accept = %q", r.Header.Get("Accept"))
		}
		w.Write(content)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "sub", "app.bin")
	if err := DownloadWithClient(context.Background(), srv.URL, dest, strings.ToUpper(digest), srv.Client()); err != nil {
		t.Fatalf("DownloadWithClient: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("读取下载文件: %v", err)
	}
	if string(got) != string(content) {
		t.Errorf("内容 = %q, want %q", got, content)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dest)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("权限 = %o, want 600", info.Mode().Perm())
		}
	}
	assertNoTempFiles(t, filepath.Dir(dest))
}

func TestDownloadWithClientSHA256MismatchCleansUp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "actual content")
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "app.bin")
	wrong := strings.Repeat("0", 64)
	err := DownloadWithClient(context.Background(), srv.URL, dest, wrong, srv.Client())
	if err == nil || !strings.Contains(err.Error(), "SHA256 校验失败") {
		t.Fatalf("期望 SHA256 校验错误，got %v", err)
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Errorf("校验失败后不应留下目标文件，stat err = %v", statErr)
	}
	assertNoTempFiles(t, dir)
}

func TestDownloadWithClientFailuresCleanUp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/notfound" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		io.WriteString(w, "data")
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "app.bin")
	validDigest := strings.Repeat("0", 64)

	if err := DownloadWithClient(context.Background(), srv.URL+"/notfound", dest, validDigest, srv.Client()); err == nil {
		t.Error("404 应报错")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Error("404 后不应留下目标文件")
	}
	assertNoTempFiles(t, dir)

	// 未提供摘要必须在发起请求前直接拒绝。
	if err := DownloadWithClient(context.Background(), srv.URL, dest, "", srv.Client()); err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Errorf("缺少 SHA256 应拒绝下载，got %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Error("缺少摘要拒绝后不应留下目标文件")
	}

	// 非法期望摘要应在发起下载前报错。
	if err := DownloadWithClient(context.Background(), srv.URL, dest, "xyz", srv.Client()); err == nil {
		t.Error("非法 SHA256 格式应报错")
	}

	// 流式读取中途失败：清理临时文件，不留下半成品目标。
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(&errAfterReader{data: []byte("partial")}),
			Header:     make(http.Header),
			Request:    req,
		}, nil
	})}
	if err := DownloadWithClient(context.Background(), srv.URL, dest, validDigest, client); err == nil {
		t.Error("读取中断应报错")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Error("读取中断后不应留下目标文件")
	}
	assertNoTempFiles(t, dir)
}

func TestDownloadRejectsLoopbackViaNetguard(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "app.bin")
	if err := Download(context.Background(), "http://127.0.0.1/app.bin", dest, strings.Repeat("0", 64)); err == nil {
		t.Fatal("netguard 应拒绝回环地址")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Error("被拒绝后不应创建目标文件")
	}
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取目录 %s: %v", dir, err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("残留临时文件: %s", e.Name())
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// errAfterReader 先返回数据，随后返回读取错误，模拟网络中断。
type errAfterReader struct {
	data []byte
	done bool
}

func (r *errAfterReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, errors.New("模拟连接中断")
	}
	r.done = true
	n := copy(p, r.data)
	return n, nil
}

func TestExtractGithubSHA256SelectsPlatformAsset(t *testing.T) {
	digest := func(c byte) string { return strings.Repeat(string(c), 64) }
	assets := []githubAsset{
		{Name: "checksums.txt"},
		{Name: "desktop-agent-0.2.0-linux-amd64.tar.gz", Digest: "sha256:" + digest('a')},
		{Name: "desktop-agent-0.2.0-darwin-arm64.dmg", Digest: "sha256:" + digest('b')},
		{Name: "desktop-agent-setup-0.2.0-amd64.exe", Digest: "sha256:" + digest('c')},
	}
	cases := []struct {
		goos, goarch, want string
	}{
		{"linux", "amd64", digest('a')},
		{"darwin", "arm64", digest('b')},
		{"windows", "amd64", digest('c')},
	}
	for _, tc := range cases {
		if got := extractGithubSHA256For(assets, tc.goos, tc.goarch); got != tc.want {
			t.Errorf("extractGithubSHA256For(%s/%s) = %s, want %s", tc.goos, tc.goarch, got, tc.want)
		}
	}
	// 未知平台没有匹配资产时不得使用其它平台的摘要。
	if got := extractGithubSHA256For(assets, "plan9", "mips"); got != "" {
		t.Errorf("未知平台 digest = %q, want empty", got)
	}
	// 无平台命名的通用资产不匹配当前平台。
	generic := []githubAsset{{Name: "app.zip", Digest: "sha256:" + digest('d')}}
	if got := extractGithubSHA256For(generic, "linux", "amd64"); got != "" {
		t.Errorf("无平台命名资产的 digest = %q, want empty", got)
	}
	// x86_64 命名应被视为 amd64，而不是被下划线分词漏判。
	x86 := []githubAsset{{Name: "desktop-agent-0.2.0-linux-x86_64.tar.gz", Digest: "sha256:" + digest('e')}}
	if got := extractGithubSHA256For(x86, "linux", "amd64"); got != digest('e') {
		t.Errorf("x86_64 digest = %s", got)
	}
	if assetMatchesPlatform("desktop-agent-0.2.0-linux-x86_64.tar.gz", "linux", "arm64") {
		t.Error("arm64 不应匹配 x86_64 资产")
	}
	// macOS arm64 专用 dmg 不应被 amd64 误匹配，无架构标记的 universal dmg 才同时匹配。
	if assetMatchesPlatform("desktop-agent-0.2.0-arm64.dmg", "darwin", "amd64") {
		t.Error("darwin/amd64 不应匹配 arm64 专用 dmg")
	}
	if !assetMatchesPlatform("desktop-agent-0.2.0-arm64.dmg", "darwin", "arm64") {
		t.Error("darwin/arm64 应匹配 arm64 dmg")
	}
	if !assetMatchesPlatform("desktop-agent-0.2.0.dmg", "darwin", "amd64") ||
		!assetMatchesPlatform("desktop-agent-0.2.0.dmg", "darwin", "arm64") {
		t.Error("无架构标记的 universal dmg 应匹配 arm64/amd64")
	}
	// 当前平台资产缺少摘要时不得回退到其他平台资产的摘要。
	mixed := []githubAsset{
		{Name: "desktop-agent-0.2.0-linux-amd64.tar.gz"},
		{Name: "desktop-agent-0.2.0-darwin-arm64.dmg", Digest: "sha256:" + digest('f')},
	}
	if got := extractGithubSHA256For(mixed, "linux", "amd64"); got != "" {
		t.Errorf("匹配平台缺摘要时不应回退其它平台摘要: %s", got)
	}
}

func TestCheckGithubPrereleaseAndAssetURL(t *testing.T) {
	const digest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	assetName := fmt.Sprintf("desktop-agent-1.0.0-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{
			"tag_name": "v1.0.0-beta.1",
			"html_url": "https://example.com/releases/v1.0.0-beta.1",
			"prerelease": true,
			"assets": [{"name": "`+assetName+`", "digest": "sha256:`+digest+`"}]
		}`)
	}))
	defer srv.Close()
	info, err := CheckWithClient(context.Background(), "0.9.0", srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if info.HasUpdate {
		t.Errorf("GitHub prerelease 不应提示稳定版用户更新: %+v", info)
	}
	if info.Latest != "v1.0.0-beta.1" || info.SHA256 != digest {
		t.Errorf("info = %+v", info)
	}

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{
			"tag_name": "v1.0.0",
			"html_url": "https://example.com/releases/v1.0.0",
			"assets": [{"name": "`+assetName+`", "browser_download_url": "https://example.com/download/asset.tar.gz", "digest": "sha256:`+digest+`"}]
		}`)
	}))
	defer srv2.Close()
	info, err = CheckWithClient(context.Background(), "0.9.0", srv2.URL, srv2.Client())
	if err != nil {
		t.Fatal(err)
	}
	if info.URL != "https://example.com/download/asset.tar.gz" {
		t.Errorf("应优先使用匹配平台资产的下载地址: %q", info.URL)
	}
	if !info.HasUpdate {
		t.Error("正式版应提示更新")
	}
}

func TestAssetSelectionSkipsSidecarAndRejectsOtherArch(t *testing.T) {
	digestA := strings.Repeat("a", 64)
	digestB := strings.Repeat("b", 64)
	assets := []githubAsset{
		{Name: "desktop-agent-0.2.0-linux-amd64.tar.gz.sha256", BrowserDownloadURL: "https://example.com/a.sha256"},
		{Name: "checksums-linux-amd64.txt", BrowserDownloadURL: "https://example.com/checksums"},
		{Name: "desktop-agent-0.2.0-linux-amd64.tar.gz", BrowserDownloadURL: "https://example.com/a.tar.gz", Digest: "sha256:" + digestA},
		{Name: "desktop-agent-0.2.0-linux-riscv64.tar.gz", BrowserDownloadURL: "https://example.com/rv.tar.gz", Digest: "sha256:" + digestB},
	}
	selected, ok := selectGithubAsset(assets, "linux", "amd64")
	if !ok || selected.Name != "desktop-agent-0.2.0-linux-amd64.tar.gz" {
		t.Fatalf("selected = %+v, ok=%v", selected, ok)
	}
	if got := extractGithubSHA256For(assets, "linux", "amd64"); got != digestA {
		t.Fatalf("digest = %q, want %q", got, digestA)
	}
	if assetMatchesPlatform("desktop-agent-0.2.0-linux-riscv64.tar.gz", "linux", "amd64") {
		t.Fatal("amd64 不应匹配 riscv64 资产")
	}
}
