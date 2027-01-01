package skill

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"desktop-agent/backend/errcode"

	"gopkg.in/yaml.v3"
)

var (
	frontmatterSeparator    = []byte("---\n")
	frontmatterSeparatorWin = []byte("---\r\n")
)

// Frontmatter 是 SKILL.md 头部的 YAML 元数据。
// name 必须与技能目录名完全一致，name、description 必填。
type Frontmatter struct {
	Name          string            `yaml:"name"`
	Description   string            `yaml:"description"`
	License       string            `yaml:"license,omitempty"`
	Compatibility string            `yaml:"compatibility,omitempty"`
	Metadata      map[string]string `yaml:"metadata,omitempty"`
	AllowedTools  AllowedTools      `yaml:"allowed-tools,omitempty"`
}

// AllowedTools 是 allowed-tools 字段：spec 为空白或逗号分隔的标量字符串，
// 解码时拆分为工具列表（括号表达式内的分隔符保留）。
type AllowedTools []string

// UnmarshalYAML 解析 spec 的标量 allowed-tools。
func (a *AllowedTools) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return fmt.Errorf("allowed-tools must be a string")
	}
	if node.Tag == "!!null" {
		*a = nil
		return nil
	}
	if node.Tag != "!!str" {
		return fmt.Errorf("allowed-tools must be a string")
	}
	tools, err := splitAllowedTools(node.Value)
	if err != nil {
		return err
	}
	*a = tools
	return nil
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

// ParseFrontmatterStrict 从 reader 读取并严格校验 YAML frontmatter，成功后 reader 剩余内容即 markdown 指令正文。
// 首行必须是 "---"，YAML 未知字段视为错误。
func ParseFrontmatterStrict(r *bufio.Reader) (*Frontmatter, error) {
	line, err := r.ReadBytes('\n')
	if err != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToReadFirstLine, err)
	}
	if !bytes.Equal(line, frontmatterSeparator) && !bytes.Equal(line, frontmatterSeparatorWin) {
		return nil, errcode.Errorf(errcode.ErrFirstLineMustBeADelimiter)
	}

	var yamlBytes bytes.Buffer
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return nil, errcode.Errorf(errcode.ErrMissingClosingDelimiter)
		}
		if bytes.Equal(line, frontmatterSeparator) || bytes.Equal(line, frontmatterSeparatorWin) {
			break
		}
		yamlBytes.Write(line)
	}

	var fm Frontmatter
	decoder := yaml.NewDecoder(bytes.NewReader(yamlBytes.Bytes()))
	decoder.KnownFields(true)
	if err := decoder.Decode(&fm); err != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToParseFrontmatter, err)
	}
	if err := ValidateFrontmatter(&fm); err != nil {
		return nil, err
	}
	return &fm, nil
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
		return nil, "", errcode.Errorf(errcode.ErrFailedToReadBody, err)
	}
	return fm, strings.TrimSpace(body.String()), nil
}

// ValidateFrontmatter 按 spec 校验，name 为 1-64 位小写字母、数字、连字符（无连续连字符、首尾非连字符），
// description 为 1-1024 字符，compatibility 不超过 500 字符。
func ValidateFrontmatter(fm *Frontmatter) error {
	if fm == nil {
		return errcode.Errorf(errcode.ErrFrontmatterCannotBeEmpty)
	}
	if len(fm.Name) < 1 || len(fm.Name) > 64 {
		return errcode.Errorf(errcode.ErrNameMustBe164Characters)
	}
	if strings.HasPrefix(fm.Name, "-") || strings.HasSuffix(fm.Name, "-") {
		return errcode.Errorf(errcode.ErrNameMustNotStartOrEndWithAHyphen)
	}
	if strings.Contains(fm.Name, "--") {
		return errcode.Errorf(errcode.ErrNameMustNotContainConsecutiveHyphens)
	}
	for _, ch := range fm.Name {
		isLowerAlpha := ch >= 'a' && ch <= 'z'
		isNumeric := ch >= '0' && ch <= '9'
		isHyphen := ch == '-'
		if !isLowerAlpha && !isNumeric && !isHyphen {
			return errcode.Errorf(errcode.ErrNameMayOnlyContainLowercaseLettersAZDigits09AndHyphens)
		}
	}

	if fm.Description == "" || utf8.RuneCountInString(fm.Description) > 1024 {
		return errcode.Errorf(errcode.ErrDescriptionMustBe11024Characters)
	}

	if utf8.RuneCountInString(fm.Compatibility) > 500 {
		return errcode.Errorf(errcode.ErrCompatibilityCannotExceed500Characters)
	}

	return nil
}
