package safeenv

import (
	"slices"
	"testing"
)

func TestFilter(t *testing.T) {
	env := []string{
		"PATH=/usr/local/bin:/usr/bin",
		"HOME=/home/user",
		"SystemRoot=C:\\Windows",
		"AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI",
		"aws_session_token=AQoDYXdzEPT",
		"GH_TOKEN=ghp_abc123",
		"OPENAI_API_KEY=sk-xxx",
		"MY_DB_PASSWORD=hunter2",
		"AZURE_CLIENT_SECRET=zzz",
		"HTTPS_PROXY=http://user:pass@proxy.corp:8080",
		"HTTPS_PROXY_CLEAN=http://proxy.corp:8080",
		"MYSQL_PWD=supersecret123",
		"DATABASE_URL=postgres://admin:hunter2@db.internal:5432/app",
		"NO_PROXY=localhost",
		"LANG=zh_CN.UTF-8",
		"MALFORMED_NO_EQUALS",
	}
	clean, stripped := Filter(env)

	// 系统变量与普通变量必须保留且顺序不变。
	wantKeep := []string{
		"PATH=/usr/local/bin:/usr/bin",
		"HOME=/home/user",
		"SystemRoot=C:\\Windows",
		"HTTPS_PROXY_CLEAN=http://proxy.corp:8080",
		"NO_PROXY=localhost",
		"LANG=zh_CN.UTF-8",
		"MALFORMED_NO_EQUALS",
	}
	for _, w := range wantKeep {
		if !slices.Contains(clean, w) {
			t.Errorf("expected %q preserved, got %v", w, clean)
		}
	}

	// 凭据类与内嵌凭据的代理地址必须剥离。
	wantStrip := []string{
		"AWS_SECRET_ACCESS_KEY",
		"aws_session_token",
		"GH_TOKEN",
		"OPENAI_API_KEY",
		"MY_DB_PASSWORD",
		"AZURE_CLIENT_SECRET",
		"HTTPS_PROXY",
		"MYSQL_PWD",
		"DATABASE_URL",
	}
	if len(stripped) != len(wantStrip) {
		t.Fatalf("stripped = %v, want %v", stripped, wantStrip)
	}
	for _, w := range wantStrip {
		if !slices.Contains(stripped, w) {
			t.Errorf("expected %q stripped, got %v", w, stripped)
		}
		if slices.ContainsFunc(clean, func(e string) bool { return len(e) > len(w) && e[:len(w)] == w+"=" }) {
			t.Errorf("%q should not appear in clean env", w)
		}
	}
}

func TestFilterEmpty(t *testing.T) {
	clean, stripped := Filter(nil)
	if len(clean) != 0 || len(stripped) != 0 {
		t.Errorf("Filter(nil) = %v, %v; want empty, empty", clean, stripped)
	}
}
