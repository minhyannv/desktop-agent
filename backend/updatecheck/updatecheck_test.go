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
		{"1.2.3-beta", "1.2.3-rc1", 0},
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
		fmt.Fprintf(w, `{
			"tag_name": "v0.2.0",
			"html_url": "https://example.com/releases/v0.2.0",
			"body": "修复若干问题",
			"assets": [
				{"name": "checksums.txt"},
				{"name": "app.zip", "digest": "sha256:%s"}
			]
		}`, digest)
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

	if err := DownloadWithClient(context.Background(), srv.URL+"/notfound", dest, "", srv.Client()); err == nil {
		t.Error("404 应报错")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Error("404 后不应留下目标文件")
	}
	assertNoTempFiles(t, dir)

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
	if err := DownloadWithClient(context.Background(), srv.URL, dest, "", client); err == nil {
		t.Error("读取中断应报错")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Error("读取中断后不应留下目标文件")
	}
	assertNoTempFiles(t, dir)
}

func TestDownloadRejectsLoopbackViaNetguard(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "app.bin")
	if err := Download(context.Background(), "http://127.0.0.1/app.bin", dest, ""); err == nil {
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
