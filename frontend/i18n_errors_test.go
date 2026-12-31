package frontend

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	backendErrLiteral = regexp.MustCompile(`(?:errors\.New|fmt\.Errorf)\("((?:[^"\\]|\\.)*)"`)
	hanRune           = regexp.MustCompile(`\p{Han}`)
	placeholderRune   = regexp.MustCompile(`%[sdqvfw]`)
)

// 英文词典表只覆盖前端；后端中文错误由 backendErrEN 翻译。
// 这里扫描 backend 源码中的中文错误模板，保证后端新增文案时映射表同步补齐。
func TestBackendErrTableCoversBackendErrors(t *testing.T) {
	root := filepath.Join("..", "backend")
	seen := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range backendErrLiteral.FindAllStringSubmatch(string(raw), -1) {
			lit, err := strconv.Unquote(`"` + m[1] + `"`)
			if err != nil || !hanRune.MatchString(lit) {
				continue
			}
			seen[lit] = true
			en, ok := backendErrEN[lit]
			if !ok || strings.TrimSpace(en) == "" {
				t.Errorf("后端中文错误缺少英文翻译（%s）：%q", path, lit)
				continue
			}
			if len(placeholderRune.FindAllString(lit, -1)) != len(placeholderRune.FindAllString(en, -1)) {
				t.Errorf("英文模板占位符数量不一致（%s）：%q → %q", path, lit, en)
			}
		}
		// 跳过未写 path 的相对目录不会出现，继续遍历其他文件
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 backend 源码失败: %v", err)
	}
	if len(seen) == 0 {
		t.Fatal("未扫描到任何后端中文错误模板，测试路径可能失效")
	}
	for zh := range backendErrEN {
		if !seen[zh] {
			t.Errorf("backendErrEN 存在后端已不存在的过期词条：%q", zh)
		}
	}
}

// 每条映射都能按其模板实例化后翻成不含中文的英文，且翻译结果与原消息不同。
func TestBackendErrTableTranslatesSamples(t *testing.T) {
	for zh, en := range backendErrEN {
		sample := placeholderRune.ReplaceAllString(unescapePercent(zh), "x")
		got := translateBackendErr(sample)
		if got == sample {
			t.Errorf("模板未命中：%q → sample %q", zh, sample)
			continue
		}
		if hanRune.MatchString(got) {
			t.Errorf("翻译结果残留中文：%q → %q (en=%q)", zh, got, en)
		}
	}
}

func TestTrErrBehavior(t *testing.T) {
	t.Cleanup(func() { setUILang("zh") })

	setUILang("zh")
	busy := errors.New("上一回合尚未结束或应用正在关闭，请稍后再发送")
	if got := trErr(busy); got != busy.Error() {
		t.Fatalf("中文界面应原样返回错误：%q", got)
	}

	setUILang("en")
	if got := trErr(busy); got != "The previous turn is still running or the app is shutting down; please try again later" {
		t.Errorf("精确模板翻译 = %q", got)
	}
	// 带占位符与 %w 包装：占位符按序替换，包装错误原文附在末尾。
	wrapped := fmt.Errorf("写入备份文件失败：%w", errors.New("disk full"))
	if got := trErr(wrapped); got != "Failed to write backup file: disk full" {
		t.Errorf("包装错误翻译 = %q", got)
	}
	modelErr := fmt.Errorf("模型 %s 的 temperature 需为 0-2 的数字", "m1")
	if got := trErr(modelErr); got != "Model m1 temperature must be a number from 0 to 2" {
		t.Errorf("占位符错误翻译 = %q", got)
	}
	if got := trErr(errors.New("dial tcp: connection refused")); got != "dial tcp: connection refused" {
		t.Errorf("未收录错误应保持原文：%q", got)
	}
	if got := trErr(nil); got != "" {
		t.Errorf("nil 错误应返回空串：%q", got)
	}
}
