package skill

import (
	"strings"
	"testing"
)

// ParseSKILLMD：合规内容拆出 frontmatter 与正文。
func TestParseSKILLMD(t *testing.T) {
	content := "---\nname: demo\ndescription: 演示\n---\n\n# 标题\n\n正文"
	fm, body, err := ParseSKILLMD([]byte(content))
	if err != nil {
		t.Fatalf("ParseSKILLMD 失败: %v", err)
	}
	if fm.Name != "demo" || fm.Description != "演示" {
		t.Errorf("frontmatter 不符: %+v", fm)
	}
	if !strings.HasPrefix(body, "# 标题") {
		t.Errorf("正文不符: %q", body)
	}
}

// Windows 换行（\r\n）的 SKILL.md 同样可解析，正文去首尾空白。
func TestParseSKILLMDCRLF(t *testing.T) {
	content := "---\r\nname: demo\r\ndescription: d\r\n---\r\n\r\n正文"
	fm, body, err := ParseSKILLMD([]byte(content))
	if err != nil {
		t.Fatalf("CRLF 解析失败: %v", err)
	}
	if fm.Name != "demo" || body != "正文" {
		t.Errorf("字段不符: %+v %q", fm, body)
	}
}

// 可选字段（license/compatibility/metadata/allowed-tools）完整解析。
func TestParseSKILLMDOptionalFields(t *testing.T) {
	content := "---\n" +
		"name: demo\n" +
		"description: d\n" +
		"license: MIT\n" +
		"compatibility: \">=1.0\"\n" +
		"metadata:\n  author: someone\n" +
		"allowed-tools: Bash, Read(file.txt)\n" +
		"---\n\n正文"
	fm, _, err := ParseSKILLMD([]byte(content))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if fm.License != "MIT" || fm.Compatibility != ">=1.0" {
		t.Errorf("可选字段不符: %+v", fm)
	}
	if fm.Metadata["author"] != "someone" {
		t.Errorf("Metadata 不符: %v", fm.Metadata)
	}
	// allowed-tools 标量形态：括号表达式内的分隔符保留。
	if len(fm.AllowedTools) != 2 || fm.AllowedTools[0] != "Bash" || fm.AllowedTools[1] != "Read(file.txt)" {
		t.Errorf("AllowedTools 不符: %v", fm.AllowedTools)
	}
}

// allowed-tools 的 YAML 序列形态同样接受。
func TestParseSKILLMDAllowedToolsSequence(t *testing.T) {
	content := "---\nname: demo\ndescription: d\nallowed-tools:\n  - Bash\n  - Read\n---\n\n正文"
	fm, _, err := ParseSKILLMD([]byte(content))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(fm.AllowedTools) != 2 || fm.AllowedTools[0] != "Bash" {
		t.Errorf("AllowedTools 不符: %v", fm.AllowedTools)
	}
}

// 校验规则的边界用例。
func TestValidateFrontmatter(t *testing.T) {
	valid := &Frontmatter{Name: "a", Description: "d"}
	if err := ValidateFrontmatter(valid); err != nil {
		t.Fatalf("合法 frontmatter 不应报错: %v", err)
	}
	cases := []struct {
		name string
		fm   *Frontmatter
	}{
		{"nil", nil},
		{"空 name", &Frontmatter{Description: "d"}},
		{"超长 name", &Frontmatter{Name: strings.Repeat("a", 65), Description: "d"}},
		{"大写", &Frontmatter{Name: "Abc", Description: "d"}},
		{"下划线", &Frontmatter{Name: "a_b", Description: "d"}},
		{"首连字符", &Frontmatter{Name: "-a", Description: "d"}},
		{"尾连字符", &Frontmatter{Name: "a-", Description: "d"}},
		{"连续连字符", &Frontmatter{Name: "a--b", Description: "d"}},
		{"空 description", &Frontmatter{Name: "a"}},
		{"超长 compatibility", &Frontmatter{Name: "a", Description: "d", Compatibility: strings.Repeat("x", 501)}},
	}
	for _, tc := range cases {
		if err := ValidateFrontmatter(tc.fm); err == nil {
			t.Errorf("%s: 应报错", tc.name)
		}
	}
	// 64 字符 name 恰好合法。
	if err := ValidateFrontmatter(&Frontmatter{Name: strings.Repeat("a", 64), Description: "d"}); err != nil {
		t.Errorf("64 字符 name 应合法: %v", err)
	}
	// 1024 rune description 恰好合法（中文按 rune 计）。
	if err := ValidateFrontmatter(&Frontmatter{Name: "a", Description: strings.Repeat("中", 1024)}); err != nil {
		t.Errorf("1024 rune description 应合法: %v", err)
	}
	if err := ValidateFrontmatter(&Frontmatter{Name: "a", Description: strings.Repeat("中", 1025)}); err == nil {
		t.Error("1025 rune description 应报错")
	}
}
