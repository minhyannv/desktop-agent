package errcode

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// 每个错误码都必须有非空中英文模板，且两种语言的占位符数量、动词顺序完全一致。
func TestCatalogComplete(t *testing.T) {
	if len(catalogCodes) != len(catalog) {
		t.Fatalf("catalogCodes 数量 %d 与 catalog 条目数 %d 不一致（可能存在重复错误码）", len(catalogCodes), len(catalog))
	}
	seen := map[Code]bool{}
	for _, e := range catalogCodes {
		seen[e] = true
	}
	for code, msg := range catalog {
		if !seen[code] {
			t.Errorf("错误码 %q 未出现在 catalogCodes 列表中", code)
		}
		if strings.TrimSpace(msg.zh) == "" || strings.TrimSpace(msg.en) == "" {
			t.Errorf("错误码 %q 缺少中文或英文模板", code)
			continue
		}
		zhVerbs, enVerbs := templateVerbs(msg.zh), templateVerbs(msg.en)
		if string(zhVerbs) != string(enVerbs) {
			t.Errorf("错误码 %q 中英文占位符不一致：zh=%q en=%q", code, zhVerbs, enVerbs)
		}
		if strings.Contains(msg.zh, "%[") || strings.Contains(msg.zh, "%*") ||
			strings.Contains(msg.en, "%[") || strings.Contains(msg.en, "%*") {
			t.Errorf("错误码 %q 使用了不支持的显式索引或 * 宽度", code)
		}
		// 同一模板内 %w 只能出现一次（Error.Unwrap 只保存一个 cause）。
		if strings.Count(msg.zh, "%w") > 1 || strings.Count(msg.en, "%w") > 1 {
			t.Errorf("错误码 %q 含多个 %%w", code)
		}
	}
	for _, e := range catalogCodes {
		if _, ok := catalog[e]; !ok {
			t.Errorf("catalogCodes 中的错误码 %q 在 catalog 中缺少模板", e)
		}
	}
}

func TestRenderAndLocalize(t *testing.T) {
	err := Errorf(ErrFailedToWriteBackupFile, errors.New("disk full"))
	if got := err.Error(); got != "写入备份文件失败：disk full" {
		t.Fatalf("中文渲染 = %q", got)
	}
	if got := err.Localize("en"); got != "Failed to write backup file: disk full" {
		t.Fatalf("英文渲染 = %q", got)
	}
	if got := Message(err, "en"); got != "Failed to write backup file: disk full" {
		t.Fatalf("Message = %q", got)
	}
	// errors.Is / As 依赖 Unwrap。
	sentinel := errors.New("boom")
	wrapped := Errorf(ErrFailedToWriteBackupFile, sentinel)
	if !errors.Is(wrapped, sentinel) {
		t.Fatal("Errorf 应通过 %w 保留下层错误")
	}
	var ce *Error
	if !errors.As(wrapped, &ce) || ce.Code() != ErrFailedToWriteBackupFile {
		t.Fatalf("应能 As 出错误码：%#v", ce)
	}

	// 占位符渲染。
	quote := Errorf(ErrASkillWithTheSameNameAlreadyExists, "demo")
	if got := Message(quote, "en"); got != "A skill with the same name already exists: demo" {
		t.Fatalf("英文占位符渲染 = %q", got)
	}
	// 嵌套错误码递归本地化。
	inner := New(ErrThePreviousTurnIsStillRunningOrTheAppIsShuttingDownPleaseTryAgainLater)
	outer := Errorf(ErrFailedToWriteBackupFile, inner)
	if got := Message(outer, "en"); got != "Failed to write backup file: The previous turn is still running or the app is shutting down; please try again later" {
		t.Fatalf("嵌套错误本地化 = %q", got)
	}

	// 普通错误保持原文；未知错误码回退为错误码本身。
	if got := Message(errors.New("dial tcp: connection refused"), "en"); got != "dial tcp: connection refused" {
		t.Fatalf("普通错误不应改写：%q", got)
	}
	if got := Message(New(Code("unknown.code")), "en"); got != "unknown.code" {
		t.Fatalf("未知错误码回退 = %q", got)
	}
	if got := Message(nil, "en"); got != "" {
		t.Fatalf("nil 错误 = %q", got)
	}
}

// 守护：除 errcode 包自身与测试外，backend 中不应再出现中文字面量的 fmt.Errorf/errors.New。
// 用 AST 解析以覆盖跨行、拼接与文件内常量，避免只靠字符串搜索漏检。
func TestNoRawChineseErrorsInBackend(t *testing.T) {
	root := filepath.Join("..", "..", "backend")
	errcodeDir := filepath.Join(root, "errcode")
	var seen []string
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if filepath.Clean(path) == errcodeDir || strings.HasPrefix(filepath.Clean(path), errcodeDir+string(filepath.Separator)) {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		consts := map[string]string{}
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					if s, ok := evalErrTestString(vs.Values[i], consts); ok {
						consts[name.Name] = s
					}
				}
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			isErrCall := (pkg.Name == "errors" && sel.Sel.Name == "New") ||
				(pkg.Name == "fmt" && sel.Sel.Name == "Errorf")
			if !isErrCall {
				return true
			}
			if lit, ok := evalErrTestString(call.Args[0], consts); ok && containsHan(lit) {
				seen = append(seen, fmt.Sprintf("%s: %q", path, lit))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 backend 失败: %v", err)
	}
	for _, s := range seen {
		t.Errorf("存在中文字面量错误，应改用 errcode：%s", s)
	}
}

func evalErrTestString(expr ast.Expr, consts map[string]string) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(e.Value)
		return v, err == nil
	case *ast.ParenExpr:
		return evalErrTestString(e.X, consts)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		l, ok1 := evalErrTestString(e.X, consts)
		r, ok2 := evalErrTestString(e.Y, consts)
		return l + r, ok1 && ok2
	case *ast.Ident:
		v, ok := consts[e.Name]
		return v, ok
	}
	return "", false
}

func containsHan(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}
