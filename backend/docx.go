package backend

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// extractDocxText 从 .docx（OOXML）中提取 WordprocessingML 正文文本。
// 不解析嵌入图片/宏；解压后的 XML 与提取文本均受大小上限保护，避免 zip 炸弹。
func extractDocxText(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("不是有效的 Word 文档（%v）", err)
	}
	var doc *zip.File
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			doc = f
			break
		}
	}
	if doc == nil {
		return "", fmt.Errorf("缺少 word/document.xml 正文")
	}
	rc, err := doc.Open()
	if err != nil {
		return "", fmt.Errorf("打开正文失败（%v）", err)
	}
	defer rc.Close()

	const maxDocxXMLBytes = 4 << 20
	dec := xml.NewDecoder(io.LimitReader(rc, maxDocxXMLBytes+1))
	var b strings.Builder
	inText := false
	for {
		tok, terr := dec.Token()
		if terr == io.EOF {
			break
		}
		if terr != nil {
			return "", fmt.Errorf("解析正文失败（%v）", terr)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				b.WriteByte('\t')
			case "br", "cr":
				b.WriteByte('\n')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				b.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				b.Write(t)
			}
		}
		if b.Len() > maxTextAttach {
			return "", fmt.Errorf("文档正文超过 %d KB", maxTextAttach>>10)
		}
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		return "", fmt.Errorf("文档正文为空")
	}
	return text, nil
}
