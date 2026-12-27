package textutil

import (
	"io"
	"strings"
	"testing"
	"unicode/utf16"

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

// utf16Bytes 把字符串编码为 UTF-16LE/BE（可选 BOM），模拟 wsl.exe / PowerShell 重定向输出。
func utf16Bytes(s string, bigEndian, bom bool) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 0, len(units)*2+2)
	if bom {
		if bigEndian {
			out = append(out, 0xFE, 0xFF)
		} else {
			out = append(out, 0xFF, 0xFE)
		}
	}
	for _, u := range units {
		if bigEndian {
			out = append(out, byte(u>>8), byte(u))
		} else {
			out = append(out, byte(u), byte(u>>8))
		}
	}
	return out
}

// UTF-16 输出（带 BOM、无 BOM 的 ASCII 为主内容、显式 charset）都要还原为可读 UTF-8，
// 不能落入 GB18030 变成 \x00 交织的乱码。
func TestDecodeTextUTF16(t *testing.T) {
	cases := []struct {
		name, charset, want string
		input               []byte
	}{
		{"utf16le bom", "", "wsl: 检测到 localhost 代理配置", utf16Bytes("wsl: 检测到 localhost 代理配置", false, true)},
		{"utf16be bom", "", "hello world", utf16Bytes("hello world", true, true)},
		{"utf16le no bom heuristic", "", `C:\Users\Admin\project`, utf16Bytes(`C:\Users\Admin\project`, false, false)},
		{"utf16be no bom heuristic", "", "printf ok", utf16Bytes("printf ok", true, false)},
		{"utf16le declared", "utf-16le", "hello", utf16Bytes("hello", false, false)},
		{"utf16be declared", "utf-16be", "hello", utf16Bytes("hello", true, false)},
		{"utf16 declared with be bom", "utf-16", "你好", utf16Bytes("你好", true, true)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DecodeText(tc.input, tc.charset); got != tc.want {
				t.Errorf("DecodeText = %q, want %q", got, tc.want)
			}
		})
	}
	// 普通 GBK / UTF-8 内容不应被误判成 UTF-16。
	if got := DecodeText(gbkBytes(t, "中文输出"), ""); got != "中文输出" {
		t.Errorf("GBK 被误判: %q", got)
	}
}
