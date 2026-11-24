package skill

// frontmatter.go：SKILL.md 严格 frontmatter 解析与校验，
// 规范对齐 agentskills.io spec（参考 adk-go skilltoolset/skill 实现）。

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

var (
	frontmatterSeparator    = []byte("---\n")
	frontmatterSeparatorWin = []byte("---\r\n")
)

// Frontmatter 是 SKILL.md 头部的 YAML 元数据。
// name 必须与技能目录名完全一致；name/description 必填。
type Frontmatter struct {
	Name          string            `yaml:"name"`
	Description   string            `yaml:"description"`
	License       string            `yaml:"license,omitempty"`
	Compatibility string            `yaml:"compatibility,omitempty"`
	Metadata      map[string]string `yaml:"metadata,omitempty"`
	AllowedTools  []string          `yaml:"allowed-tools,omitempty"`
}

// frontmatterYAML 兼容 spec 的标量 allowed-tools 与 YAML 序列两种形态，
// 对外保持 Frontmatter 表示稳定。
type frontmatterYAML struct {
	Name          string            `yaml:"name"`
	Description   string            `yaml:"description"`
	License       string            `yaml:"license,omitempty"`
	Compatibility string            `yaml:"compatibility,omitempty"`
	Metadata      map[string]string `yaml:"metadata,omitempty"`
	AllowedTools  allowedToolsYAML  `yaml:"allowed-tools,omitempty"`
}

type allowedToolsYAML []string

// UnmarshalYAML 接受字符串（空白/逗号分隔）或字符串序列两种写法；
// 括号表达式内的分隔符保留。
func (a *allowedToolsYAML) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.SequenceNode:
		var tools []string
		if err := node.Decode(&tools); err != nil {
			return err
		}
		*a = tools
		return nil
	case yaml.ScalarNode:
		if node.Tag == "!!null" {
			*a = nil
			return nil
		}
		if node.Tag != "!!str" {
			return fmt.Errorf("allowed-tools must be a string or a sequence of strings")
		}
		tools, err := splitAllowedTools(node.Value)
		if err != nil {
			return err
		}
		*a = tools
		return nil
	default:
		return fmt.Errorf("allowed-tools must be a string or a sequence of strings")
	}
}

// splitAllowedTools 按空白或逗号拆分工具名/表达式，括号内的分隔符保留。
func splitAllowedTools(value string) ([]string, error) {
	var tools []string
	var current strings.Builder
	depth := 0
	flush := func() {
		if current.Len() == 0 {
			return
		}
		tools = append(tools, current.String())
		current.Reset()
	}

	for _, r := range value {
		switch {
		case r == '(':
			depth++
			current.WriteRune(r)
		case r == ')':
			if depth == 0 {
				return nil, fmt.Errorf("allowed-tools: unexpected ')'")
			}
			depth--
			current.WriteRune(r)
		case depth == 0 && (unicode.IsSpace(r) || r == ','):
			flush()
		default:
			current.WriteRune(r)
		}
	}
	if depth != 0 {
		return nil, fmt.Errorf("allowed-tools: unclosed '('")
	}
	flush()
	return tools, nil
}

// ParseFrontmatterStrict 从 reader 读取并严格校验 YAML frontmatter；
// 成功后 reader 剩余内容即 markdown 指令正文。
// 首行必须是 "---"；YAML 未知字段视为错误。
func ParseFrontmatterStrict(r *bufio.Reader) (*Frontmatter, error) {
	line, err := r.ReadBytes('\n')
	if err != nil {
		return nil, fmt.Errorf("读取首行失败: %w", err)
	}
	if !bytes.Equal(line, frontmatterSeparator) && !bytes.Equal(line, frontmatterSeparatorWin) {
		return nil, fmt.Errorf("首行必须是 '---' 开头的分隔行")
	}

	var yamlBytes bytes.Buffer
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return nil, fmt.Errorf("缺少闭合分隔行 '---'")
		}
		if bytes.Equal(line, frontmatterSeparator) || bytes.Equal(line, frontmatterSeparatorWin) {
			break
		}
		yamlBytes.Write(line)
	}

	var fmYAML frontmatterYAML
	decoder := yaml.NewDecoder(bytes.NewReader(yamlBytes.Bytes()))
	decoder.KnownFields(true)
	if err := decoder.Decode(&fmYAML); err != nil {
		return nil, fmt.Errorf("解析 frontmatter: %w", err)
	}
	fm := &Frontmatter{
		Name:          fmYAML.Name,
		Description:   fmYAML.Description,
		License:       fmYAML.License,
		Compatibility: fmYAML.Compatibility,
		Metadata:      fmYAML.Metadata,
		AllowedTools:  []string(fmYAML.AllowedTools),
	}
	if err := ValidateFrontmatter(fm); err != nil {
		return nil, err
	}
	return fm, nil
}

// ParseSKILLMD 解析完整 SKILL.md 内容，返回 frontmatter 与指令正文。
// 正文去除首尾空白，保证注入提示词的 instructions 干净。
func ParseSKILLMD(content []byte) (*Frontmatter, string, error) {
	reader := bufio.NewReader(bytes.NewReader(content))
	fm, err := ParseFrontmatterStrict(reader)
	if err != nil {
		return nil, "", err
	}
	var body bytes.Buffer
	if _, err := body.ReadFrom(reader); err != nil {
		return nil, "", fmt.Errorf("读取正文失败: %w", err)
	}
	return fm, strings.TrimSpace(body.String()), nil
}

// ValidateFrontmatter 按 spec 校验：name 为 1-64 位小写字母/数字/连字符
// （无连续连字符、首尾非连字符），description 为 1-1024 字符，
// compatibility 不超过 500 字符。
func ValidateFrontmatter(fm *Frontmatter) error {
	if fm == nil {
		return fmt.Errorf("frontmatter 不能为空")
	}
	if len(fm.Name) < 1 || len(fm.Name) > 64 {
		return fmt.Errorf("name 长度必须是 1-64 个字符")
	}
	if strings.HasPrefix(fm.Name, "-") || strings.HasSuffix(fm.Name, "-") {
		return fmt.Errorf("name 不能以连字符开头或结尾")
	}
	if strings.Contains(fm.Name, "--") {
		return fmt.Errorf("name 不能包含连续连字符")
	}
	for _, ch := range fm.Name {
		isLowerAlpha := ch >= 'a' && ch <= 'z'
		isNumeric := ch >= '0' && ch <= '9'
		isHyphen := ch == '-'
		if !isLowerAlpha && !isNumeric && !isHyphen {
			return fmt.Errorf("name 只能包含小写字母（a-z）、数字（0-9）与连字符")
		}
	}

	if fm.Description == "" || utf8.RuneCountInString(fm.Description) > 1024 {
		return fmt.Errorf("description 长度必须是 1-1024 个字符")
	}

	if utf8.RuneCountInString(fm.Compatibility) > 500 {
		return fmt.Errorf("compatibility 不能超过 500 个字符")
	}

	return nil
}
