package plugin

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeMarketFixture 写入一个本地插件市场目录：
//   - alpha 使用字符串本地来源 ./plugins/alpha
//   - beta 使用对象本地来源 {"source":"local","path":"plugins/beta"}
func writeMarketFixture(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, dir, ".claude-plugin/marketplace.json", `{
		"name": "test-market",
		"plugins": [
			{"name": "alpha", "description": "Alpha 插件", "version": "1.0.0", "source": "./plugins/alpha"},
			{"name": "beta", "description": "Beta 插件", "version": "0.2.0",
			 "source": {"source": "local", "path": "plugins/beta"}}
		]
	}`)
	writeFile(t, dir, "plugins/alpha/plugin.json", `{"name":"alpha","version":"1.0.0","description":"Alpha 插件"}`)
	writeFile(t, dir, "plugins/alpha/skills/hello/SKILL.md", strings.Replace(validSkillMD, "%s", "hello", 1))
	writeFile(t, dir, "plugins/beta/plugin.json", `{"name":"beta","version":"0.2.0"}`)
}

func TestLoadMarketplaceManifest(t *testing.T) {
	dir := t.TempDir()
	writeMarketFixture(t, dir)
	m, err := loadMarketplaceManifest(dir)
	if err != nil {
		t.Fatalf("loadMarketplaceManifest: %v", err)
	}
	if m.Name != "test-market" || len(m.Plugins) != 2 {
		t.Fatalf("manifest = %+v", m)
	}
	if m.Plugins[0].Name != "alpha" || m.Plugins[0].Version != "1.0.0" ||
		m.Plugins[0].Source.Kind != "local" || m.Plugins[0].Source.Path != "./plugins/alpha" {
		t.Errorf("alpha 解析不符: %+v", m.Plugins[0])
	}
	if m.Plugins[1].Name != "beta" || m.Plugins[1].Source.Kind != "local" || m.Plugins[1].Source.Path != "plugins/beta" {
		t.Errorf("beta 解析不符: %+v", m.Plugins[1])
	}

	// 根目录 marketplace.json 也可读取（兼容布局）。
	dir2 := t.TempDir()
	writeFile(t, dir2, "marketplace.json", `{"name":"root-market","plugins":[]}`)
	m2, err := loadMarketplaceManifest(dir2)
	if err != nil || m2.Name != "root-market" || len(m2.Plugins) != 0 {
		t.Fatalf("根目录清单解析失败: m=%+v err=%v", m2, err)
	}

	// 异常清单。
	bad := []struct {
		name string
		body string
		want string
	}{
		{"缺少清单", "", "缺少 .claude-plugin/marketplace.json"},
		{"JSON 非法", "{", "解析失败"},
		{"市场名非法", `{"name":"Bad_Market","plugins":[]}`, "name 非法"},
		{"插件重名", `{"name":"m","plugins":[{"name":"a","source":"./x"},{"name":"a","source":"./y"}]}`, "重复"},
		{"缺少 source", `{"name":"m","plugins":[{"name":"a"}]}`, "缺少 source"},
		{"source 非法", `{"name":"m","plugins":[{"name":"a","source":{"source":"s3","bucket":"x"}}]}`, "不支持的 source 类型"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			if tc.body != "" {
				writeFile(t, d, "marketplace.json", tc.body)
			}
			_, err := loadMarketplaceManifest(d)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want contains %q", err, tc.want)
			}
		})
	}
}

func TestParsePluginSourceVariants(t *testing.T) {
	okCases := []struct {
		raw  string
		kind string
	}{
		{`"./plugins/x"`, "local"},
		{`{"source":"local","path":"plugins/x"}`, "local"},
		{`{"source":"./plugins/x"}`, "local"},
		{`{"source":"github","repo":"owner/repo","ref":"main","path":"pkg"}`, "github"},
		{`{"source":"git","url":"https://example.com/x.git","ref":"v1"}`, "git"},
		{`{"source":"url","url":"https://example.com/x.zip","path":"sub"}`, "url"},
		{`{"source":"npm","package":"@scope/pkg","version":"1.2.3","path":"pkg"}`, "npm"},
	}
	for _, tc := range okCases {
		src, err := parsePluginSource([]byte(tc.raw))
		if err != nil {
			t.Errorf("parsePluginSource(%s) 失败: %v", tc.raw, err)
			continue
		}
		if src.Kind != tc.kind {
			t.Errorf("parsePluginSource(%s).Kind = %q, want %q", tc.raw, src.Kind, tc.kind)
		}
	}
	if src, err := parsePluginSource([]byte(`{"source":"github","repo":"owner/repo","ref":"main","path":"pkg"}`)); err != nil ||
		src.Repo != "owner/repo" || src.Ref != "main" || src.Path != "pkg" {
		t.Errorf("github 字段解析不符: %+v err=%v", src, err)
	}
	if src, err := parsePluginSource([]byte(`{"source":"npm","package":"@scope/pkg","version":"1.2.3"}`)); err != nil ||
		src.Package != "@scope/pkg" || src.Version != "1.2.3" {
		t.Errorf("npm 字段解析不符: %+v err=%v", src, err)
	}
	if src, err := parsePluginSource([]byte(`"https://example.com/x.git"`)); err != nil || src.Kind != "git" || src.URL == "" {
		t.Errorf("字符串 URL 应识别为 git: %+v err=%v", src, err)
	}

	badCases := []struct {
		raw  string
		want string
	}{
		{`""`, "source 为空"},
		{`{"source":"local"}`, "本地来源缺少 path"},
		{`{"source":"github"}`, "github 来源缺少 repo"},
		{`{"source":"git"}`, "git 来源缺少 url"},
		{`{"source":"url"}`, "url 来源缺少 url"},
		{`{"source":"npm"}`, "npm 来源缺少 package"},
		{`123`, "source 必须是字符串或对象"},
	}
	for _, tc := range badCases {
		if _, err := parsePluginSource([]byte(tc.raw)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parsePluginSource(%s) err=%v, want contains %q", tc.raw, err, tc.want)
		}
	}

	if got := npmPackageSpec("pkg", "1.0.0"); got != "pkg@1.0.0" {
		t.Errorf("npmPackageSpec = %q", got)
	}
	if got := npmPackageSpec("@scope/pkg", "1.0.0"); got != "@scope/pkg@1.0.0" {
		t.Errorf("npmPackageSpec scoped = %q", got)
	}
	if got := npmPackageSpec("pkg@2.0.0", "1.0.0"); got != "pkg@2.0.0" {
		t.Errorf("已带版本不应重复拼接: %q", got)
	}
	if got, err := githubRepoURL("owner/repo"); err != nil || got != "https://github.com/owner/repo.git" {
		t.Errorf("githubRepoURL = %q, %v", got, err)
	}
	if _, err := githubRepoURL("not-a-repo"); err == nil {
		t.Error("非法 GitHub 仓库应报错")
	}
}

func TestMarketplaceAddRefreshRemoveInstall(t *testing.T) {
	src := t.TempDir()
	writeMarketFixture(t, src)
	dataDir := filepath.Join(t.TempDir(), "data")
	state := newFullMemState()
	m := NewManager(dataDir, state)

	name, err := m.AddMarketplace(src)
	if err != nil {
		t.Fatalf("AddMarketplace: %v", err)
	}
	if name != "test-market" {
		t.Fatalf("市场名 = %q", name)
	}
	absSrc, _ := filepath.Abs(src)
	if got := state.PluginMarketplaces()["test-market"]; got != absSrc {
		t.Errorf("记录来源 = %q, want abs %q", got, absSrc)
	}
	markets := m.Marketplaces()
	if len(markets) != 1 {
		t.Fatalf("Marketplaces = %+v", markets)
	}
	mk := markets[0]
	if mk.Name != "test-market" || mk.Source != absSrc || mk.Error != "" {
		t.Errorf("市场快照不符: %+v", mk)
	}
	if len(mk.Plugins) != 2 || mk.Plugins[0].Name != "alpha" || mk.Plugins[0].SourceKind != "local" ||
		mk.Plugins[0].Installed || mk.Plugins[1].Name != "beta" {
		t.Errorf("市场插件条目不符: %+v", mk.Plugins)
	}

	// 重名添加被拒绝。
	if _, err := m.AddMarketplace(src); err == nil || !strings.Contains(err.Error(), "已添加") {
		t.Errorf("重复添加应报错: %v", err)
	}

	// 从市场安装 alpha（不自动启用）。
	installed, err := m.InstallMarketplacePlugin("test-market", "alpha")
	if err != nil {
		t.Fatalf("InstallMarketplacePlugin: %v", err)
	}
	if installed != "alpha" {
		t.Errorf("安装返回 = %q", installed)
	}
	info, ok := m.Get("alpha")
	if !ok || info.Enabled || len(info.Skills) != 1 {
		t.Errorf("Get(alpha) = %+v ok=%v", info, ok)
	}
	// 安装后市场条目标注 Installed。
	for _, p := range m.Marketplaces()[0].Plugins {
		if p.Name == "alpha" && !p.Installed {
			t.Errorf("alpha 应标注已安装: %+v", p)
		}
		if p.Name == "beta" && p.Installed {
			t.Errorf("beta 不应标注已安装: %+v", p)
		}
	}
	// 未知插件/未知市场。
	if _, err := m.InstallMarketplacePlugin("test-market", "nope"); err == nil || !strings.Contains(err.Error(), "没有插件") {
		t.Errorf("未知插件应报错: %v", err)
	}
	if _, err := m.InstallMarketplacePlugin("nope", "alpha"); err == nil || !strings.Contains(err.Error(), "读取插件市场") {
		t.Errorf("未知市场应报错: %v", err)
	}

	// 刷新：源市场新增 gamma 插件后刷新，缓存同步更新。
	writeFile(t, src, ".claude-plugin/marketplace.json", `{
		"name": "test-market",
		"plugins": [
			{"name": "alpha", "description": "Alpha v2", "version": "1.1.0", "source": "./plugins/alpha"},
			{"name": "gamma", "description": "Gamma 插件", "version": "2.0.0", "source": "./plugins/gamma"}
		]
	}`)
	writeFile(t, src, "plugins/gamma/plugin.json", `{"name":"gamma","version":"2.0.0"}`)
	if err := m.RefreshMarketplace("test-market"); err != nil {
		t.Fatalf("RefreshMarketplace: %v", err)
	}
	after := m.Marketplaces()[0]
	if len(after.Plugins) != 2 || after.Plugins[0].Description != "Alpha v2" || after.Plugins[1].Name != "gamma" {
		t.Errorf("刷新后条目不符: %+v", after.Plugins)
	}

	// 刷新时清单名称不一致：拒绝并保留旧缓存。
	writeFile(t, src, ".claude-plugin/marketplace.json", `{"name":"renamed","plugins":[]}`)
	if err := m.RefreshMarketplace("test-market"); err == nil || !strings.Contains(err.Error(), "名称不一致") {
		t.Errorf("名称不一致应报错: %v", err)
	}
	if got := m.Marketplaces()[0]; len(got.Plugins) != 2 || got.Error != "" {
		t.Errorf("失败刷新不应破坏旧缓存: %+v", got)
	}
	if err := m.RefreshMarketplace("nope"); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Errorf("刷新未知市场应报错: %v", err)
	}

	// 损坏缓存：Marketplaces 仍返回条目并带 Error。
	writeFile(t, m.marketplaceDir("test-market"), "marketplace.json", "{}")
	_ = os.Remove(filepath.Join(m.marketplaceDir("test-market"), ".claude-plugin", "marketplace.json"))
	if got := m.Marketplaces(); len(got) != 1 || got[0].Error == "" {
		t.Errorf("损坏市场应带 Error: %+v", got)
	}

	// 移除：删除记录与缓存目录，已安装插件保留。
	if err := m.RemoveMarketplace("test-market"); err != nil {
		t.Fatalf("RemoveMarketplace: %v", err)
	}
	if _, ok := m.Get("alpha"); !ok {
		t.Error("移除市场不应删除已安装插件")
	}
	if len(m.Marketplaces()) != 0 {
		t.Errorf("移除后市场仍存在: %+v", m.Marketplaces())
	}
	if _, err := os.Stat(m.marketplaceDir("test-market")); !os.IsNotExist(err) {
		t.Errorf("移除后缓存目录应删除: %v", err)
	}
	if err := m.RemoveMarketplace("test-market"); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Errorf("重复移除应报错: %v", err)
	}
}

// 市场来源清单名与插件 manifest name 不一致时安装应拒绝。
func TestMarketplaceInstallRejectsNameMismatchAndEscape(t *testing.T) {
	src := t.TempDir()
	writeFile(t, src, "marketplace.json", `{
		"name": "mismatch-market",
		"plugins": [
			{"name": "expected", "source": "./plugins/wrong"},
			{"name": "escape", "source": "../outside"}
		]
	}`)
	writeFile(t, src, "plugins/wrong/plugin.json", `{"name":"other"}`)

	dataDir := filepath.Join(t.TempDir(), "data")
	m := NewManager(dataDir, newFullMemState())
	if _, err := m.AddMarketplace(src); err != nil {
		t.Fatalf("AddMarketplace: %v", err)
	}
	if _, err := m.InstallMarketplacePlugin("mismatch-market", "expected"); err == nil ||
		!strings.Contains(err.Error(), "不一致") {
		t.Errorf("插件名不一致应报错: %v", err)
	}
	if _, err := m.InstallMarketplacePlugin("mismatch-market", "escape"); err == nil {
		t.Error("越界来源路径应报错")
	}
}

func TestMarketplaceEmptySourceAndBadSource(t *testing.T) {
	m := NewManager(filepath.Join(t.TempDir(), "data"), newFullMemState())
	if _, err := m.AddMarketplace("  "); err == nil || !strings.Contains(err.Error(), "不能为空") {
		t.Errorf("空来源应报错: %v", err)
	}
	// 非本地不存在的路径交给 git clone，非法来源格式最终给出解析/克隆错误（不实际联网）。
	if _, err := m.AddMarketplace("/definitely/not/a/real/dir/xyz"); err == nil {
		t.Error("不存在的本地目录不应被当作市场添加")
	}
}

// extractZipGeneric / extractTarGzTo：安全解压 + 自动展开单一顶层目录 + 拒绝越界路径。
func TestMarketplaceArchiveExtraction(t *testing.T) {
	// zip：单顶层目录展开后 plugin.json 位于根。
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "pkg.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range map[string]string{
		"repo-main/plugin.json":        `{"name":"from-zip"}`,
		"repo-main/skills/hi/SKILL.md": "x",
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out")
	if err := extractZipGeneric(zipPath, dst); err != nil {
		t.Fatalf("extractZipGeneric: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "plugin.json")); err != nil {
		t.Errorf("zip 顶层目录应展开: %v", err)
	}

	// zip slip 被拒绝。
	slipPath := filepath.Join(dir, "slip.zip")
	sf, _ := os.Create(slipPath)
	sz := zip.NewWriter(sf)
	w, _ := sz.Create("../evil.txt")
	_, _ = w.Write([]byte("evil"))
	_ = sz.Close()
	_ = sf.Close()
	if err := extractZipGeneric(slipPath, filepath.Join(dir, "slip-out")); err == nil ||
		!strings.Contains(err.Error(), "非法路径") {
		t.Errorf("zip slip 应被拒绝: %v", err)
	}

	// tar.gz：npm 包结构 package/plugin.json 展开。
	tgzPath := filepath.Join(dir, "pkg.tgz")
	tf, _ := os.Create(tgzPath)
	gz := gzip.NewWriter(tf)
	tw := tar.NewWriter(gz)
	body := []byte(`{"name":"from-npm"}`)
	if err := tw.WriteHeader(&tar.Header{Name: "package/plugin.json", Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	slip := []byte("evil")
	if err := tw.WriteHeader(&tar.Header{Name: "../escape.txt", Mode: 0o644, Size: int64(len(slip))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(slip); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()
	_ = tf.Close()
	// 含越界条目的压缩包整体失败。
	if err := extractTarGzTo(tgzPath, filepath.Join(dir, "tgz-bad")); err == nil ||
		!strings.Contains(err.Error(), "非法路径") {
		t.Errorf("tar.gz 越界路径应被拒绝: %v", err)
	}

	// 合法 tar.gz：展开单一顶层目录。
	goodPath := filepath.Join(dir, "good.tgz")
	gf, _ := os.Create(goodPath)
	ggz := gzip.NewWriter(gf)
	gtw := tar.NewWriter(ggz)
	if err := gtw.WriteHeader(&tar.Header{Name: "package/plugin.json", Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := gtw.Write(body); err != nil {
		t.Fatal(err)
	}
	_ = gtw.Close()
	_ = ggz.Close()
	_ = gf.Close()
	tgzDst := filepath.Join(dir, "tgz-ok")
	if err := extractTarGzTo(goodPath, tgzDst); err != nil {
		t.Fatalf("extractTarGzTo: %v", err)
	}
	if err := flattenSingleTopDir(tgzDst); err != nil {
		t.Fatalf("flattenSingleTopDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tgzDst, "plugin.json")); err != nil {
		t.Errorf("tar.gz 顶层目录应展开: %v", err)
	}
}

func TestPluginSubdirAndCleanupTemps(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "sub/plugin.json", `{"name":"x"}`)
	if dir, err := pluginSubdir(root, "sub"); err != nil || filepath.Base(dir) != "sub" {
		t.Errorf("pluginSubdir(sub) = %q, %v", dir, err)
	}
	if dir, err := pluginSubdir(root, ""); err != nil || dir != root {
		t.Errorf("pluginSubdir(空) = %q, %v", dir, err)
	}
	if _, err := pluginSubdir(root, "../outside"); err == nil {
		t.Error("越界子目录应报错")
	}
	if _, err := pluginSubdir(root, "missing"); err == nil {
		t.Error("不存在子目录应报错")
	}

	// CleanupMarketplaceTemps 清理 .tmp-* 与 .bak 残留，保留正常目录。
	m := NewManager(filepath.Join(t.TempDir(), "data"), newFullMemState())
	rootM := m.marketplaceRoot()
	for _, d := range []string{".tmp-market-1", "good.bak", "keep"} {
		if err := os.MkdirAll(filepath.Join(rootM, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m.CleanupMarketplaceTemps()
	if _, err := os.Stat(filepath.Join(rootM, "keep")); err != nil {
		t.Error("正常市场目录不应被清理")
	}
	for _, d := range []string{".tmp-market-1", "good.bak"} {
		if _, err := os.Stat(filepath.Join(rootM, d)); !os.IsNotExist(err) {
			t.Errorf("残留 %s 应被清理", d)
		}
	}
}
