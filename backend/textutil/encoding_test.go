package textutil

import (
	"io"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

func gbkBytes(t *testing.T, s string) []byte {
	t.Helper()
	out, err := io.ReadAll(transform.NewReader(strings.NewReader(s), simplifiedchinese.GB18030.NewEncoder()))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// 中文 Windows 的 GBK 命令输出与未声明编码的老页面都应按 GB18030 解码，
// 已经是 UTF-8 的内容不能被重复解码。
func TestDecodeText(t *testing.T) {
	cases := []struct {
		name, charset, want string
		input               []byte
	}{
		{"gbk declared", "GBK", "编译失败：中文输出", gbkBytes(t, "编译失败：中文输出")},
		{"gbk sniffed by default", "", "中文输出", gbkBytes(t, "中文输出")},
		{"utf8 untouched", "", "中文输出", []byte("中文输出")},
		{"utf8 declared", "utf-8", "中文输出", []byte("中文输出")},
		{"html meta", "", "中文输出", append([]byte(`<meta charset="gbk">`), gbkBytes(t, "中文输出")...)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DecodeText(tc.input, tc.charset)
			if !strings.Contains(got, tc.want) {
				t.Errorf("DecodeText = %q, want 含 %q", got, tc.want)
			}
		})
	}
}
