package textutil

// 编码归一：命令输出与网页正文可能来自 GBK/GB18030 等本地多字节编码
// （中文 Windows 控制台、老站点），直接 string(b) 会产生乱码并污染
// LLM 上下文与日志。统一转 UTF-8，已是合法 UTF-8 时原样返回。

import (
	"bytes"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

// metaCharsetRe 从 HTML 的 <meta charset=...> / http-equiv 里嗅探编码。
var metaCharsetRe = regexp.MustCompile(`(?i)<meta[^>]*charset\s*=\s*["']?\s*([a-z0-9_\-]+)`)

// DecodeText 把字节按 charset（可空）解码为 UTF-8 文本。
// charset 为空时先嗅探 HTML meta，再以中文环境常见的 GB18030 兜底；
// 无法解码时用替换字符兜底，绝不返回非法 UTF-8。
func DecodeText(b []byte, charset string) string {
	charset = strings.ToLower(strings.Trim(strings.TrimSpace(charset), `"'`))
	if charset == "" {
		if m := metaCharsetRe.FindSubmatch(b); len(m) > 0 {
			charset = string(m[1])
		}
	}
	if isUTF8(charset) || utf8.Valid(b) {
		// 已声明 UTF-8，或内容本身已是合法 UTF-8：不要重复解码。
		return strings.ToValidUTF8(string(b), "\uFFFD")
	}
	enc := encodingFor(charset)
	if enc == nil {
		enc = simplifiedchinese.GB18030 // 中文 Windows 控制台 / 未声明编码的本地页面
	}
	out, err := io.ReadAll(transform.NewReader(bytes.NewReader(b), enc.NewDecoder()))
	if err != nil || !utf8.Valid(out) {
		return strings.ToValidUTF8(string(b), "\uFFFD")
	}
	return string(out)
}

func isUTF8(cs string) bool {
	return cs == "utf-8" || cs == "utf8" || cs == "utf_8"
}

// encodingFor 把常见 charset 名映射到 x/text 的解码器。
func encodingFor(cs string) encoding.Encoding {
	switch strings.ReplaceAll(cs, "_", "-") {
	case "gbk", "gb2312", "gb18030", "cp936", "ms936", "x-gbk":
		return simplifiedchinese.GB18030 // 超集，兼容 GBK/GB2312
	case "big5", "cp950":
		return traditionalchinese.Big5
	case "shift-jis", "shiftjis", "sjis", "cp932":
		return japanese.ShiftJIS
	case "euc-jp":
		return japanese.EUCJP
	case "euc-kr", "cp949":
		return korean.EUCKR
	case "iso-8859-1", "latin1", "latin-1":
		return nil // 单字节编码：内容通常已合法，交给替换字符兜底
	}
	return nil
}
