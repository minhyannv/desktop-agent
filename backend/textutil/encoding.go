package textutil

import (
	"bytes"
	"io"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

// metaCharsetRe 从 HTML 的 <meta charset=...> / http-equiv 里嗅探编码。
var metaCharsetRe = regexp.MustCompile(`(?i)<meta[^>]*charset\s*=\s*["']?\s*([a-z0-9_\-]+)`)

// DecodeText 把字节按 charset（可空）解码为 UTF-8 文本。
// charset 为空时先嗅探 HTML meta，再识别 UTF-16（BOM / 零字节分布），最后以 GB18030 兜底，
// 无法解码时用替换字符兜底，绝不返回非法 UTF-8。
func DecodeText(b []byte, charset string) string {
	charset = strings.ToLower(strings.Trim(strings.TrimSpace(charset), `"'`))
	if charset == "" {
		if m := metaCharsetRe.FindSubmatch(b); len(m) > 0 {
			charset = strings.ToLower(string(m[1]))
		}
	}
	// UTF-16：wsl.exe、PowerShell 重定向、reg query、部分 Windows 工具直接输出 UTF-16。
	// BOM 永远可信；无 BOM 启发式只在未显式声明其它 charset 时启用。
	switch charset {
	case "utf-16", "utf16", "unicode":
		if s, ok := decodeUTF16(b, true); ok {
			return s
		}
		return decodeUTF16Units(b, false)
	case "utf-16le", "utf16le", "utf-16-le":
		return decodeUTF16Units(b, false)
	case "utf-16be", "utf16be", "utf-16-be":
		return decodeUTF16Units(b, true)
	}
	if s, ok := decodeUTF16(b, charset == "" || isUTF8(charset)); ok {
		return s
	}
	if isUTF8(charset) || utf8.Valid(b) {
		// 已声明 UTF-8，或内容本身已是合法 UTF-8，不要重复解码。
		return strings.ToValidUTF8(string(bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})), "\uFFFD")
	}
	enc := encodingFor(charset)
	if enc == nil {
		enc = simplifiedchinese.GB18030 // 中文 Windows 控制台、未声明编码的本地页面。
	}
	out, err := io.ReadAll(transform.NewReader(bytes.NewReader(b), enc.NewDecoder()))
	if err != nil || !utf8.Valid(out) {
		return strings.ToValidUTF8(string(b), "\uFFFD")
	}
	return string(out)
}

// decodeUTF16 识别 UTF-16 字节并解码：BOM（FF FE / FE FF）永远可信；
// allowHeuristic 时再按「NUL 字节集中在奇数位或偶数位」判断无 BOM 的 UTF-16LE/BE。
// 第二个返回值为 false 表示不是 UTF-16，调用方应继续按 charset/UTF-8/GB18030 解码。
func decodeUTF16(b []byte, allowHeuristic bool) (string, bool) {
	switch {
	case len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE:
		return decodeUTF16Units(b[2:], false), true
	case len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF:
		return decodeUTF16Units(b[2:], true), true
	}
	if !allowHeuristic || len(b) < 4 || len(b)%2 != 0 {
		return "", false
	}
	sample := b
	if len(sample) > 512 {
		sample = sample[:512]
	}
	evenZero, oddZero, evenTotal, oddTotal := 0, 0, 0, 0
	for i, c := range sample {
		if i%2 == 0 {
			evenTotal++
			if c == 0 {
				evenZero++
			}
		} else {
			oddTotal++
			if c == 0 {
				oddZero++
			}
		}
	}
	evenRatio := float64(evenZero) / float64(evenTotal)
	oddRatio := float64(oddZero) / float64(oddTotal)
	// 拉丁/ASCII 为主的 UTF-16 文本：高字节位大量为 0、低字节位几乎不为 0。
	switch {
	case oddRatio > 0.3 && evenRatio < 0.05:
		return decodeUTF16Units(b, false), true
	case evenRatio > 0.3 && oddRatio < 0.05:
		return decodeUTF16Units(b, true), true
	}
	return "", false
}

// decodeUTF16Units 按 UTF-16LE/BE 解码字节（长度按 2 截齐，孤立代理项替换为 U+FFFD）。
// 显式声明 utf-16le/be 时输入仍可能带 BOM，去掉开头的 U+FEFF 避免混进正文。
func decodeUTF16Units(b []byte, bigEndian bool) string {
	n := len(b) / 2
	units := make([]uint16, n)
	for i := 0; i < n; i++ {
		first, second := b[2*i], b[2*i+1]
		if bigEndian {
			units[i] = uint16(first)<<8 | uint16(second)
		} else {
			units[i] = uint16(second)<<8 | uint16(first)
		}
	}
	if len(units) > 0 && units[0] == 0xFEFF {
		units = units[1:]
	}
	return string(utf16.Decode(units))
}

func isUTF8(cs string) bool {
	return cs == "utf-8" || cs == "utf8" || cs == "utf_8"
}

// encodingFor 把常见 charset 名映射到 x/text 的解码器。
func encodingFor(cs string) encoding.Encoding {
	switch strings.ReplaceAll(cs, "_", "-") {
	case "gbk", "gb2312", "gb18030", "cp936", "ms936", "x-gbk":
		return simplifiedchinese.GB18030 // 超集，兼容 GBK、GB2312。
	case "big5", "cp950":
		return traditionalchinese.Big5
	case "shift-jis", "shiftjis", "sjis", "cp932":
		return japanese.ShiftJIS
	case "euc-jp":
		return japanese.EUCJP
	case "euc-kr", "cp949":
		return korean.EUCKR
	case "iso-8859-1", "latin1", "latin-1":
		return charmap.ISO8859_1
	}
	return nil
}
