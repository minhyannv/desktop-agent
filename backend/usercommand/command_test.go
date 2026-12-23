package usercommand

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestListParsesFrontmatterAndDefaultsName(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "review.md", "---\nname: code-review\ndescription: 代码审查\nargument-hint: \"<path> [focus]\"\n---\n审查 $1 的重点 $2")
	writeFile(t, dir, "plain.md", "---\ndescription: 无 name\n---\n正文内容")
	writeFile(t, dir, "ignored.txt", "---\nname: nope\n---\nbody")

	cat := NewCatalog(dir, discardLogger())
	cmds := cat.List()
	if len(cmds) != 2 {
		t.Fatalf("List = %+v", cmds)
	}
	// 按 Name 排序：code-review 在前，plain 在后。
	if cmds[0].Name != "code-review" || cmds[0].Description != "代码审查" ||
		cmds[0].ArgumentHint != "<path> [focus]" {
		t.Errorf("cmds[0] = %+v", cmds[0])
	}
	if cmds[0].Body != "审查 $1 的重点 $2" {
		t.Errorf("Body = %q", cmds[0].Body)
	}
	if !strings.Contains(cmds[0].Content, "name: code-review") {
		t.Errorf("Content 应保留完整文件内容: %q", cmds[0].Content)
	}
	if cmds[1].Name != "plain" || cmds[1].Description != "无 name" {
		t.Errorf("cmds[1] = %+v", cmds[1])
	}
	if got, ok := cat.Get("plain"); !ok || got.Body != "正文内容" {
		t.Errorf("Get(plain) = %+v, ok=%v", got, ok)
	}
	if _, ok := cat.Get("missing"); ok {
		t.Error("不存在的命令不应命中")
	}
	infos := cat.Infos()
	if len(infos) != 2 || infos[0].Name != "code-review" || infos[0].ArgumentHint != "<path> [focus]" {
		t.Errorf("Infos = %+v", infos)
	}
}

func TestListSkipsInvalidAndDuplicate(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.md", "---\nname: Bad_Name\ndescription: 非法\ndescription: x\n---\nbody")
	writeFile(t, dir, "valid.md", "---\nname: dup\ndescription: 先出现\n---\nbody")
	writeFile(t, dir, "z.md", "---\nname: dup\ndescription: 后出现\n---\nbody")
	writeFile(t, dir, "broken.md", "---\nname: broken\nbody 没有闭合")
	writeFile(t, dir, "upper.md", "---\nname: Upper\n---\nbody")
	writeFile(t, dir, "ok.md", "---\nname: ok\ndescription: 正常\n---\nbody")
	writeFile(t, dir, ".hidden.md", "---\nname: hidden\n---\nbody")

	cat := NewCatalog(dir, discardLogger())
	cmds := cat.List()
	if len(cmds) != 2 {
		t.Fatalf("List = %+v", cmds)
	}
	if cmds[0].Name != "dup" || cmds[0].Description != "先出现" {
		t.Errorf("重名应保留先扫到的文件: %+v", cmds[0])
	}
	if cmds[1].Name != "ok" {
		t.Errorf("cmds[1] = %+v", cmds[1])
	}
}

func TestListSkipsOversizeFile(t *testing.T) {
	dir := t.TempDir()
	big := "---\nname: big\n---\n" + strings.Repeat("x", maxCommandFileSize)
	writeFile(t, dir, "big.md", big)
	writeFile(t, dir, "small.md", "---\nname: small\n---\nbody")

	cmds := NewCatalog(dir, discardLogger()).List()
	if len(cmds) != 1 || cmds[0].Name != "small" {
		t.Fatalf("List = %+v", cmds)
	}
}

func TestSaveGetOverwriteRenameDelete(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "commands")
	cat := NewCatalog(dir, discardLogger())

	// 新建。
	content := "---\nname: review\ndescription: 审查\nargument-hint: <path>\n---\n审查 $1"
	if err := cat.Save("", content); err != nil {
		t.Fatalf("Save 新建: %v", err)
	}
	cmd, ok := cat.Get("review")
	if !ok || cmd.Description != "审查" || cmd.ArgumentHint != "<path>" || cmd.Body != "审查 $1" {
		t.Fatalf("Get after Save = %+v, ok=%v", cmd, ok)
	}
	path := filepath.Join(dir, "review.md")
	// Windows 不支持 POSIX 权限位（Chmod 后仍为 0666/0777），仅在 POSIX 上断言。
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(path); err != nil {
			t.Fatal(err)
		} else if st.Mode().Perm() != 0o600 {
			t.Errorf("文件权限 = %o, want 600", st.Mode().Perm())
		}
		if st, err := os.Stat(dir); err != nil {
			t.Fatal(err)
		} else if st.Mode().Perm() != 0o700 {
			t.Errorf("目录权限 = %o, want 700", st.Mode().Perm())
		}
	}

	// 同名覆盖。
	updated := "---\nname: review\ndescription: 新描述\n---\n新正文"
	if err := cat.Save("review", updated); err != nil {
		t.Fatalf("Save 覆盖: %v", err)
	}
	if got, _ := cat.Get("review"); got.Description != "新描述" || got.Body != "新正文" {
		t.Errorf("覆盖后 = %+v", got)
	}

	// 改名：写新文件并删除旧文件。
	renamed := "---\nname: review-v2\ndescription: 改名后\n---\n新名字"
	if err := cat.Save("review", renamed); err != nil {
		t.Fatalf("Save 改名: %v", err)
	}
	if _, ok := cat.Get("review"); ok {
		t.Error("改名后旧命令仍存在")
	}
	if got, ok := cat.Get("review-v2"); !ok || got.Body != "新名字" {
		t.Errorf("改名后新命令 = %+v, ok=%v", got, ok)
	}
	if _, err := os.Stat(filepath.Join(dir, "review.md")); !os.IsNotExist(err) {
		t.Errorf("旧文件未删除: err=%v", err)
	}

	// 编辑不存在的原命令报错。
	if err := cat.Save("missing", "---\nname: missing\n---\nbody"); err == nil {
		t.Error("编辑不存在命令应报错")
	}

	// 删除。
	if err := cat.Delete("review-v2"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := cat.Delete("review-v2"); err == nil {
		t.Error("删除不存在命令应报错")
	}
}

func TestSaveValidationErrors(t *testing.T) {
	dir := t.TempDir()
	cat := NewCatalog(dir, discardLogger())
	cases := []struct {
		name    string
		src     string
		content string
		want    string
	}{
		{"缺少 frontmatter", "", "# 只有标题", "frontmatter"},
		{"缺少 name", "", "---\ndescription: x\n---\nbody", "name"},
		{"非法名称", "", "---\nname: Bad_Name\n---\nbody", "非法"},
		{"名称超长", "", "---\nname: " + strings.Repeat("a", 65) + "\n---\nbody", "非法"},
		{"名称首尾连字符", "", "---\nname: -bad-\n---\nbody", "非法"},
		{"frontmatter 未闭合", "", "---\nname: good\nbody", "frontmatter"},
		{"frontmatter 行损坏", "", "---\nname good\n---\nbody", "frontmatter"},
		{"超限", "", "---\nname: big\n---\n" + strings.Repeat("x", maxCommandFileSize), "上限"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := cat.Save(tc.src, tc.content)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want contains %q", err, tc.want)
			}
		})
	}
	// 校验失败不应写入文件。
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("校验失败后目录不应有文件: %v", entries)
	}
}

func TestExpandArgumentsAndFallback(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "commands")
	cat := NewCatalog(dir, discardLogger())
	writeFile(t, dir, "review.md", "---\nname: review\n---\n审查 $1（重点：$2）；全部=$ARGUMENTS；重复=${ARGUMENTS}")
	writeFile(t, dir, "ship.md", "---\nname: ship\n---\n直接发布，不带占位符\n")

	out, ok := cat.Expand(`/review "src/a b.go" lint`)
	if !ok {
		t.Fatal("应命中 review")
	}
	want := `审查 src/a b.go（重点：lint）；全部="src/a b.go" lint；重复="src/a b.go" lint`
	if out != want {
		t.Errorf("Expand = %q, want %q", out, want)
	}

	// 参数不足时 $N 替换为空。
	out, ok = cat.Expand("/review only")
	if !ok || !strings.HasPrefix(out, "审查 only（重点：）") {
		t.Errorf("参数不足 Expand = %q, ok=%v", out, ok)
	}

	// 无占位符：参数追加到末尾；无参数则保持正文。
	out, ok = cat.Expand("/ship v1.2 --fast")
	if !ok {
		t.Fatal("应命中 ship")
	}
	if !strings.HasPrefix(out, "直接发布，不带占位符") || !strings.HasSuffix(out, "v1.2 --fast") {
		t.Errorf("无占位符追加 = %q", out)
	}
	if !strings.Contains(out, "直接发布，不带占位符\n\nv1.2 --fast") {
		t.Errorf("追加应使用换行分隔: %q", out)
	}
	out, ok = cat.Expand("/ship")
	if !ok || out != "直接发布，不带占位符" {
		t.Errorf("无参数 ship = %q, ok=%v", out, ok)
	}

	// 未匹配/非斜杠输入。
	for _, input := range []string{"", "/", "/unknown x", "plain /review", "/reviewextra"} {
		if _, ok := cat.Expand(input); ok {
			t.Errorf("输入 %q 不应命中", input)
		}
	}
}

func TestExpandDoesNotRescanArguments(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "show.md", "---\nname: show\n---\narg=$1 all=$ARGUMENTS")
	cat := NewCatalog(dir, discardLogger())
	out, ok := cat.Expand(`/show "$1-${ARGUMENTS}"`)
	if !ok {
		t.Fatal("应命中 show")
	}
	want := `arg=$1-${ARGUMENTS} all="$1-${ARGUMENTS}"`
	if out != want {
		t.Errorf("Expand = %q, want %q", out, want)
	}
}
