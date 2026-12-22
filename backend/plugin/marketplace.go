package plugin

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/netguard"
	"desktop-agent/backend/procutil"
	"desktop-agent/backend/safeenv"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/workspace"
)

// OfficialMarketplaceSource 是 Anthropic 官方插件市场的 GitHub 仓库（owner/repo 简写）。
const OfficialMarketplaceSource = "anthropics/claude-plugins-official"

// marketplaceFetchTimeout 是单次 Git clone / npm pack / HTTP 下载的超时上限。
const marketplaceFetchTimeout = 120 * time.Second

// maxMarketplaceDownload 是远程 zip/压缩包下载上限（与插件安装总量上限一致）。
const maxMarketplaceDownload = maxPluginTotalSize

var (
	githubRepoRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9_.-]*[A-Za-z0-9])?/[A-Za-z0-9](?:[A-Za-z0-9_.-]*[A-Za-z0-9])?$`)
	npmSpecRe    = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*(?:@[A-Za-z0-9][A-Za-z0-9._-]*)?$`)
)

// MarketplacePluginInfo 是市场清单中一个插件的只读摘要（UI 浏览与安装用）。
type MarketplacePluginInfo struct {
	Name        string
	Description string
	Version     string
	SourceKind  string // local / github / git / npm / url
	Installed   bool
}

// MarketplaceInfo 是一个已添加市场的只读快照。
type MarketplaceInfo struct {
	Name    string
	Source  string
	Dir     string
	Plugins []MarketplacePluginInfo
	Error   string // 缓存缺失或清单校验失败原因
}

// marketplacePlugin 是清单内解析后的插件条目。
type marketplacePlugin struct {
	Name        string
	Description string
	Version     string
	Source      pluginSource
}

// marketplaceManifest 是解析后的 marketplace.json。
type marketplaceManifest struct {
	Name    string
	Plugins []marketplacePlugin
}

// pluginSource 描述一个插件来源（市场条目 source 归一化结果）。
type pluginSource struct {
	Kind    string // local / github / git / npm / url
	Path    string // 本地相对路径，或远程来源内子目录
	URL     string
	Repo    string // github owner/repo
	Ref     string
	Package string
	Version string
}

// kindLabel 返回来源的展示名。
func (s pluginSource) kindLabel() string {
	switch s.Kind {
	case "github":
		return "github"
	case "git":
		return "git"
	case "npm":
		return "npm"
	case "url":
		return "url"
	default:
		return "local"
	}
}

// loadMarketplaceManifest 读取目录内的 market 清单（.claude-plugin/marketplace.json 优先）。
func loadMarketplaceManifest(dir string) (*marketplaceManifest, error) {
	var manifestPath string
	for _, rel := range []string{".claude-plugin/marketplace.json", "marketplace.json"} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		st, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if st.Mode()&os.ModeSymlink != 0 || workspace.HasLinkComponent(dir, p) {
			return nil, fmt.Errorf("%s 不能是链接", rel)
		}
		if st.Mode().IsRegular() {
			manifestPath = p
			break
		}
	}
	if manifestPath == "" {
		return nil, fmt.Errorf("目录不是插件市场：缺少 .claude-plugin/marketplace.json 或 marketplace.json")
	}
	data, err := readFileLimited(manifestPath, maxPluginDocSize, "市场清单")
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("读取市场清单失败: %w", err)
		}
		if strings.Contains(err.Error(), "上限") {
			return nil, err
		}
		return nil, fmt.Errorf("读取市场清单失败: %w", err)
	}
	var raw struct {
		Name    string `json:"name"`
		Plugins []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Version     json.RawMessage `json:"version"`
			Source      json.RawMessage `json:"source"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("市场清单 JSON 解析失败: %w", err)
	}
	name := strings.TrimSpace(raw.Name)
	if err := validatePluginName(name); err != nil {
		return nil, fmt.Errorf("市场清单 name 非法: %w", err)
	}
	out := &marketplaceManifest{Name: name}
	seen := map[string]bool{}
	for i, rp := range raw.Plugins {
		pn := strings.TrimSpace(rp.Name)
		if err := validatePluginName(pn); err != nil {
			return nil, fmt.Errorf("市场清单第 %d 个插件 name 非法: %w", i+1, err)
		}
		if seen[pn] {
			return nil, fmt.Errorf("市场清单中插件 %q 重复", pn)
		}
		seen[pn] = true
		if !hasJSON(rp.Source) {
			return nil, fmt.Errorf("市场清单插件 %q 缺少 source", pn)
		}
		src, err := parsePluginSource(rp.Source)
		if err != nil {
			return nil, fmt.Errorf("市场清单插件 %q 的 source 非法: %w", pn, err)
		}
		out.Plugins = append(out.Plugins, marketplacePlugin{
			Name:        pn,
			Description: strings.TrimSpace(rp.Description),
			Version:     parseVersion(rp.Version),
			Source:      src,
		})
	}
	sort.Slice(out.Plugins, func(i, j int) bool { return out.Plugins[i].Name < out.Plugins[j].Name })
	return out, nil
}

// parsePluginSource 解析市场条目的 source 字段：
//   - 字符串：相对市场目录的本地路径（拒绝绝对路径与 .. 越界）
//   - 对象：{"source":"github","repo":"owner/repo","ref":"...","path":"..."}
//     / {"source":"git","url":"...","ref":"...","path":"..."}
//     / {"source":"url","url":"...zip","path":"..."}
//     / {"source":"npm","package":"name","version":"...","path":"..."}
//     / {"source":"local","path":"..."}
func parsePluginSource(raw json.RawMessage) (pluginSource, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return pluginSource{}, fmt.Errorf("source 为空")
		}
		if strings.Contains(s, "://") || strings.HasPrefix(s, "git@") {
			return parsePluginSourceObject(map[string]any{"source": "git", "url": s})
		}
		return pluginSource{Kind: "local", Path: s}, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return pluginSource{}, fmt.Errorf("source 必须是字符串或对象")
	}
	return parsePluginSourceObject(obj)
}

func parsePluginSourceObject(obj map[string]any) (pluginSource, error) {
	str := func(k string) string {
		if v, ok := obj[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	rawSource := str("source")
	kind := strings.ToLower(rawSource)
	if kind == "" {
		if a := str("kind"); a != "" {
			kind = strings.ToLower(a)
		}
	}
	src := pluginSource{
		Path:    str("path"),
		URL:     str("url"),
		Repo:    str("repo"),
		Ref:     str("ref"),
		Package: str("package"),
		Version: str("version"),
	}
	switch kind {
	case "", "local", "path":
		if src.Path == "" {
			src.Path = kind // 空串交由下方统一报错
		}
		if src.Path == "" || src.Path == "local" || src.Path == "path" {
			return pluginSource{}, fmt.Errorf("本地来源缺少 path")
		}
		src.Kind = "local"
		return src, nil
	case "github":
		if src.Repo == "" {
			return pluginSource{}, fmt.Errorf("github 来源缺少 repo")
		}
		src.Kind = "github"
		return src, nil
	case "git":
		if src.URL == "" {
			return pluginSource{}, fmt.Errorf("git 来源缺少 url")
		}
		if err := validateGitURLSyntax(src.URL); err != nil {
			return pluginSource{}, fmt.Errorf("git 来源 url 非法: %w", err)
		}
		src.Kind = "git"
		return src, nil
	case "url", "zip":
		if src.URL == "" {
			return pluginSource{}, fmt.Errorf("url 来源缺少 url")
		}
		u, err := url.Parse(src.URL)
		if err != nil {
			return pluginSource{}, fmt.Errorf("url 来源 url 非法: %w", err)
		}
		if err := netguard.ValidateURL(u); err != nil {
			return pluginSource{}, fmt.Errorf("url 来源 url 非法: %w", err)
		}
		src.Kind = "url"
		return src, nil
	case "npm":
		if src.Package == "" {
			return pluginSource{}, fmt.Errorf("npm 来源缺少 package")
		}
		src.Kind = "npm"
		return src, nil
	default:
		// 兼容 {"source":"./plugins/x"} 这类把路径写在 source 的写法。
		if strings.HasPrefix(rawSource, "./") || strings.HasPrefix(rawSource, "../") || strings.HasPrefix(rawSource, "/") {
			src.Kind = "local"
			src.Path = rawSource
			return src, nil
		}
		return pluginSource{}, fmt.Errorf("不支持的 source 类型 %q", kind)
	}
}

// isGitShorthand 判断来源是否是 owner/repo 简写（本地已存在的目录优先按本地处理）。
func isGitShorthand(source string) bool {
	if githubRepoRe.MatchString(source) {
		if st, err := os.Stat(source); err == nil && st.IsDir() {
			return false
		}
		return true
	}
	return false
}

// githubRepoURL 把 owner/repo 或完整地址解析成可 clone 的 Git 地址。
// 完整地址只允许公网 Git 协议形态（http/https/ssh/git 或 user@host:path），
// 拒绝 file://、ext:: 与裸本地路径；实际 clone 前还会解析主机并拒绝非公网地址。
func githubRepoURL(repo string) (string, error) {
	repo = strings.TrimSpace(repo)
	if strings.Contains(repo, "://") {
		if err := validateGitURLSyntax(repo); err != nil {
			return "", err
		}
		return repo, nil
	}
	if !githubRepoRe.MatchString(repo) {
		return "", fmt.Errorf("GitHub 仓库格式应为 owner/repo：%q", repo)
	}
	return "https://github.com/" + repo + ".git", nil
}

// validateGitURLSyntax 校验 Git 地址语法并返回主机名（不做 DNS 解析）。
// 允许 http/https/ssh/git 协议与 user@host:path 形态，拒绝本地路径与 ext:: 等辅助传输。
func validateGitURLSyntax(raw string) error {
	_, err := gitURLHost(raw)
	return err
}

// gitURLHost 解析 Git 地址的主机名；仅接受 http/https 网络协议形态，
// 不接受 ssh/git/本地路径或内嵌凭据（所有网络访问统一经受约束代理）。
func gitURLHost(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("Git 地址为空")
	}
	if strings.ContainsAny(raw, "\r\n\x00") {
		return "", fmt.Errorf("Git 地址包含非法控制字符")
	}
	if !strings.Contains(raw, "://") {
		return "", fmt.Errorf("Git 地址非法（仅支持 http/https）：%q", raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("Git 地址解析失败: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return "", fmt.Errorf("Git 地址协议 %q 不允许（仅支持 http/https）", u.Scheme)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("Git 地址缺少主机名：%q", raw)
	}
	if u.User != nil {
		return "", fmt.Errorf("Git 地址不允许内嵌用户名/密码凭据；请使用凭据助手或环境变量")
	}
	return u.Hostname(), nil
}

// marketplaceRoot 返回市场缓存根目录（dataDir/plugins/marketplaces）。
func (m *Manager) marketplaceRoot() string { return filepath.Join(m.storeDir, "marketplaces") }

// marketplaceDir 返回指定市场的缓存目录。
func (m *Manager) marketplaceDir(name string) string { return filepath.Join(m.marketplaceRoot(), name) }

// resolveMarketplaceDir 校验市场名并确保缓存目录严格位于 marketplaceRoot 之下。
// 任何来自持久化记录或 UI 的名称都必须先经过这里，禁止路径分隔符/.. 越界。
func (m *Manager) resolveMarketplaceDir(name string) (string, error) {
	if err := validatePluginName(name); err != nil {
		return "", fmt.Errorf("插件市场名 %q 非法: %w", name, err)
	}
	root := m.marketplaceRoot()
	dir := filepath.Join(root, name)
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("插件市场名 %q 非法", name)
	}
	return dir, nil
}

// marketplaceStore 返回市场记录存储端口。
func (m *Manager) marketplaceStore() (MarketplaceStore, error) {
	ms, ok := m.state.(MarketplaceStore)
	if !ok || ms == nil {
		return nil, fmt.Errorf("插件市场存储未初始化")
	}
	return ms, nil
}

// Marketplaces 返回全部已添加插件市场的快照（按名称排序，包含清单损坏条目）。
func (m *Manager) Marketplaces() []MarketplaceInfo {
	ms, err := m.marketplaceStore()
	if err != nil {
		return []MarketplaceInfo{}
	}
	records := ms.PluginMarketplaces()
	names := make([]string, 0, len(records))
	for n := range records {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]MarketplaceInfo, 0, len(names))
	for _, name := range names {
		source := records[name]
		info := MarketplaceInfo{Name: name, Source: source, Plugins: []MarketplacePluginInfo{}}
		if dir, err := m.resolveMarketplaceDir(name); err != nil {
			info.Error = err.Error()
			out = append(out, info)
			continue
		} else {
			info.Dir = dir
		}
		if strings.TrimSpace(source) == "" {
			info.Error = "市场来源为空"
			out = append(out, info)
			continue
		}
		manifest, err := loadMarketplaceManifest(info.Dir)
		if err != nil {
			info.Error = err.Error()
			out = append(out, info)
			continue
		}
		for _, p := range manifest.Plugins {
			installed := false
			if _, err := os.Stat(filepath.Join(m.installedDir, p.Name)); err == nil {
				installed = true
			}
			info.Plugins = append(info.Plugins, MarketplacePluginInfo{
				Name:        p.Name,
				Description: p.Description,
				Version:     p.Version,
				SourceKind:  p.Source.kindLabel(),
				Installed:   installed,
			})
		}
		out = append(out, info)
	}
	return out
}

// fetchMarketplaceSource 把市场来源拉取到空目录 dest，返回规范化后的来源字符串。
func (m *Manager) fetchMarketplaceSource(source, dest string) (string, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return "", fmt.Errorf("市场来源不能为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), marketplaceFetchTimeout)
	defer cancel()

	// npm:<package>[@version]
	if strings.HasPrefix(source, "npm:") {
		spec := strings.TrimSpace(strings.TrimPrefix(source, "npm:"))
		if err := npmPackTo(ctx, spec, dest); err != nil {
			return "", err
		}
		return "npm:" + spec, nil
	}
	// 本地目录（绝对或相对当前目录）
	if st, err := os.Stat(source); err == nil && st.IsDir() {
		abs, err := filepath.Abs(source)
		if err != nil {
			return "", fmt.Errorf("解析本地市场目录失败: %w", err)
		}
		if pathContains(abs, m.marketplaceRoot()) || pathContains(abs, m.storeDir) {
			return "", fmt.Errorf("市场来源目录不能包含应用插件/数据目录: %s", source)
		}
		if err := fileutil.MkdirAll(dest); err != nil {
			return "", err
		}
		if err := copyDirTree(abs, dest); err != nil {
			return "", fmt.Errorf("复制本地市场目录失败: %w", err)
		}
		return abs, nil
	}
	// Git 来源：owner/repo 简写或完整地址
	repoURL := source
	if isGitShorthand(source) {
		u, err := githubRepoURL(source)
		if err != nil {
			return "", err
		}
		repoURL = u
	}
	if err := gitCloneTo(ctx, repoURL, "", dest); err != nil {
		return "", err
	}
	return source, nil
}

// AddMarketplace 拉取并缓存一个插件市场（本地目录 / Git 仓库 / owner-repo / npm:包名）。
func (m *Manager) AddMarketplace(source string) (string, error) {
	ms, err := m.marketplaceStore()
	if err != nil {
		return "", err
	}
	root := m.marketplaceRoot()
	if err := fileutil.MkdirAll(root); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(root, ".tmp-market-*")
	if err != nil {
		return "", fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmp)

	canonical, err := m.fetchMarketplaceSource(source, tmp)
	if err != nil {
		return "", err
	}
	manifest, err := loadMarketplaceManifest(tmp)
	if err != nil {
		return "", err
	}
	name := manifest.Name
	target, err := m.resolveMarketplaceDir(name)
	if err != nil {
		return "", err
	}
	if _, exists := ms.PluginMarketplaces()[name]; exists {
		return "", fmt.Errorf("插件市场 %q 已添加，请先移除后再添加", name)
	}
	if _, err := os.Stat(target); err == nil {
		// 无记录的缓存目录属于上次落位后崩溃/写配置失败的孤儿：清理后继续添加，
		// 否则该名称既不能添加（目录已存在）也不能移除（记录不存在）。
		if err := os.RemoveAll(target); err != nil {
			return "", fmt.Errorf("清理残留市场缓存失败: %w", err)
		}
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", fmt.Errorf("市场落位失败: %w", err)
	}
	if err := ms.SetPluginMarketplace(name, canonical); err != nil {
		_ = os.RemoveAll(target)
		return "", err
	}
	m.logger().Info("plugin: marketplace added", "marketplace", name, "source", textutil.RedactSecrets(canonical))
	return name, nil
}

// RemoveMarketplace 移除一个插件市场记录与缓存目录（不影响已安装的插件）。
func (m *Manager) RemoveMarketplace(name string) error {
	ms, err := m.marketplaceStore()
	if err != nil {
		return err
	}
	if _, ok := ms.PluginMarketplaces()[name]; !ok {
		return fmt.Errorf("插件市场不存在：%s", name)
	}
	dir, err := m.resolveMarketplaceDir(name)
	if err != nil {
		return err
	}
	// 先删缓存目录再删记录：删除缓存失败时记录仍在，用户可重试；
	// 反过来先删记录会在缓存删不掉时留下无法经 UI 移除的孤儿目录。
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("删除市场缓存失败: %w", err)
	}
	if err := ms.RemovePluginMarketplace(name); err != nil && !strings.Contains(err.Error(), "不存在") {
		return err
	}
	m.logger().Info("plugin: marketplace removed", "marketplace", name)
	return nil
}

// RefreshMarketplace 按记录来源重新拉取市场并原子替换缓存。
func (m *Manager) RefreshMarketplace(name string) error {
	ms, err := m.marketplaceStore()
	if err != nil {
		return err
	}
	source, ok := ms.PluginMarketplaces()[name]
	if !ok {
		return fmt.Errorf("插件市场不存在：%s", name)
	}
	target, err := m.resolveMarketplaceDir(name)
	if err != nil {
		return err
	}
	root := m.marketplaceRoot()
	if err := fileutil.MkdirAll(root); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(root, ".tmp-refresh-*")
	if err != nil {
		return fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmp)
	if _, err := m.fetchMarketplaceSource(source, tmp); err != nil {
		return err
	}
	manifest, err := loadMarketplaceManifest(tmp)
	if err != nil {
		return err
	}
	if manifest.Name != name {
		return fmt.Errorf("市场名称不一致：缓存名为 %q，远端清单为 %q", name, manifest.Name)
	}
	bak := target + ".bak"
	_ = os.RemoveAll(bak)
	hadOld := false
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, bak); err != nil {
			return fmt.Errorf("替换市场缓存失败: %w", err)
		}
		hadOld = true
	}
	if err := os.Rename(tmp, target); err != nil {
		if hadOld {
			_ = os.Rename(bak, target)
		}
		return fmt.Errorf("替换市场缓存失败: %w", err)
	}
	if hadOld {
		_ = os.RemoveAll(bak)
	}
	m.logger().Info("plugin: marketplace refreshed", "marketplace", name)
	return nil
}

// resolveMarketplacePlugin 解析市场与条目并准备本地插件来源目录（返回清理函数）。
func (m *Manager) resolveMarketplacePlugin(market, pluginName string) (base string, cleanup func(), err error) {
	noop := func() {}
	ms, err := m.marketplaceStore()
	if err != nil {
		return "", noop, fmt.Errorf("读取插件市场 %q 失败：%w", market, err)
	}
	if _, ok := ms.PluginMarketplaces()[market]; !ok {
		return "", noop, fmt.Errorf("读取插件市场 %q 失败：插件市场不存在", market)
	}
	marketDir, err := m.resolveMarketplaceDir(market)
	if err != nil {
		return "", noop, fmt.Errorf("读取插件市场 %q 失败：%w", market, err)
	}
	manifest, err := loadMarketplaceManifest(marketDir)
	if err != nil {
		return "", noop, fmt.Errorf("读取插件市场 %q 失败：%w", market, err)
	}
	var entry *marketplacePlugin
	for i := range manifest.Plugins {
		if manifest.Plugins[i].Name == pluginName {
			entry = &manifest.Plugins[i]
			break
		}
	}
	if entry == nil {
		return "", noop, fmt.Errorf("插件市场 %q 中没有插件 %q", market, pluginName)
	}
	base, cleanup, err = m.fetchPluginSource(marketDir, entry.Source)
	if err != nil {
		return "", noop, err
	}
	probe, err := LoadBundle(base, filepath.Join(m.pluginsData, "_probe"))
	if err != nil {
		cleanup()
		return "", noop, fmt.Errorf("插件校验失败: %w", err)
	}
	if probe.Name != entry.Name {
		cleanup()
		return "", noop, fmt.Errorf("插件 manifest name（%s）与市场条目名（%s）不一致", probe.Name, entry.Name)
	}
	return base, cleanup, nil
}

// InstallMarketplacePlugin 从已缓存市场安装指定插件（不自动启用）；返回插件名。
func (m *Manager) InstallMarketplacePlugin(market, pluginName string) (string, error) {
	base, cleanup, err := m.resolveMarketplacePlugin(market, pluginName)
	if err != nil {
		return "", err
	}
	defer cleanup()
	name, err := m.InstallDir(base)
	if err != nil {
		return "", err
	}
	m.logger().Info("plugin: installed from marketplace", "plugin", name, "marketplace", market)
	return name, nil
}

// UpdateMarketplacePlugin 从已缓存市场更新已安装插件：用已保存的 userConfig 校验新版本
// （新增必填项且插件启用中时拒绝，避免替换成损坏配置），原子替换安装副本并保留
// plugins/data/<name> 与启用状态；返回插件名。
func (m *Manager) UpdateMarketplacePlugin(market, pluginName string) (string, error) {
	base, cleanup, err := m.resolveMarketplacePlugin(market, pluginName)
	if err != nil {
		return "", err
	}
	defer cleanup()
	var stored map[string]any
	if us, ok := m.state.(UserConfigStore); ok && us != nil {
		stored = us.PluginUserConfig(pluginName)
	}
	dataDir := m.pluginDataDir(pluginName)
	probe, err := LoadBundleWithConfig(base, dataDir, stored)
	if err != nil {
		return "", fmt.Errorf("插件校验失败（请检查现有插件配置是否兼容新版本）: %w", err)
	}
	name := probe.Name
	target, err := m.installedPluginDir(name)
	if err != nil {
		return "", err
	}
	if st, err := os.Lstat(target); err != nil || !st.IsDir() {
		return "", fmt.Errorf("插件 %q 未安装，请先安装", name)
	}
	if missing := MissingUserConfig(probe.UserConfig, stored); len(missing) > 0 {
		if m.state != nil && m.state.PluginEnabled(name) {
			return "", fmt.Errorf("新版本新增必填配置项（%s）：请先停用插件后再更新并配置", strings.Join(missing, "、"))
		}
	}
	if err := fileutil.MkdirAll(m.installedDir); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(m.installedDir, ".tmp-update-*")
	if err != nil {
		return "", fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmp)
	if err := copyDirTree(base, tmp); err != nil {
		return "", err
	}
	if _, err := LoadBundleWithConfig(tmp, dataDir, stored); err != nil {
		return "", fmt.Errorf("插件校验失败（请检查现有插件配置是否兼容新版本）: %w", err)
	}
	if err := m.replaceInstalled(name, tmp); err != nil {
		return "", err
	}
	m.Reload()
	m.logger().Info("plugin: updated from marketplace", "plugin", name, "marketplace", market)
	return name, nil
}

// fetchPluginSource 把市场条目的插件来源准备成可安装的本地目录。
// 返回目录路径与清理函数（本地来源无需复制时清理函数为空操作）。
func (m *Manager) fetchPluginSource(marketCache string, src pluginSource) (string, func(), error) {
	noop := func() {}
	switch src.Kind {
	case "local":
		dir, err := resolveComponentPath(marketCache, src.Path)
		if err != nil {
			return "", noop, fmt.Errorf("插件来源路径非法: %w", err)
		}
		st, err := os.Stat(dir)
		if err != nil || !st.IsDir() {
			return "", noop, fmt.Errorf("插件来源目录不存在: %s", src.Path)
		}
		return dir, noop, nil
	case "github", "git":
		repo := src.Repo
		if src.Kind == "github" {
			u, err := githubRepoURL(repo)
			if err != nil {
				return "", noop, err
			}
			repo = u
		} else {
			repo = src.URL
		}
		ctx, cancel := context.WithTimeout(context.Background(), marketplaceFetchTimeout)
		defer cancel()
		root, err := os.MkdirTemp("", "desktop-agent-plugin-src-*")
		if err != nil {
			return "", noop, fmt.Errorf("创建临时目录失败: %w", err)
		}
		cleanup := func() { _ = os.RemoveAll(root) }
		if err := gitCloneTo(ctx, repo, src.Ref, root); err != nil {
			cleanup()
			return "", noop, err
		}
		base, err := pluginSubdir(root, src.Path)
		if err != nil {
			cleanup()
			return "", noop, err
		}
		return base, cleanup, nil
	case "npm":
		spec := npmPackageSpec(src.Package, src.Version)
		ctx, cancel := context.WithTimeout(context.Background(), marketplaceFetchTimeout)
		defer cancel()
		root, err := os.MkdirTemp("", "desktop-agent-plugin-src-*")
		if err != nil {
			return "", noop, fmt.Errorf("创建临时目录失败: %w", err)
		}
		cleanup := func() { _ = os.RemoveAll(root) }
		if err := npmPackTo(ctx, spec, root); err != nil {
			cleanup()
			return "", noop, err
		}
		base, err := pluginSubdir(root, src.Path)
		if err != nil {
			cleanup()
			return "", noop, err
		}
		return base, cleanup, nil
	case "url":
		u, err := url.Parse(src.URL)
		if err != nil {
			return "", noop, fmt.Errorf("插件来源 URL 非法: %s", src.URL)
		}
		if err := netguard.ValidateURL(u); err != nil {
			return "", noop, fmt.Errorf("插件来源 URL 非法: %w", err)
		}
		root, err := os.MkdirTemp("", "desktop-agent-plugin-src-*")
		if err != nil {
			return "", noop, fmt.Errorf("创建临时目录失败: %w", err)
		}
		cleanup := func() { _ = os.RemoveAll(root) }
		ctx, cancel := context.WithTimeout(context.Background(), marketplaceFetchTimeout)
		defer cancel()
		if strings.HasSuffix(strings.ToLower(u.Path), ".zip") {
			zipPath := filepath.Join(root, ".download.zip")
			if err := downloadTo(ctx, src.URL, zipPath); err != nil {
				cleanup()
				return "", noop, err
			}
			if err := extractZipGeneric(zipPath, root); err != nil {
				cleanup()
				return "", noop, err
			}
			_ = os.Remove(zipPath)
		} else if err := gitCloneTo(ctx, src.URL, src.Ref, root); err != nil {
			cleanup()
			return "", noop, err
		}
		base, err := pluginSubdir(root, src.Path)
		if err != nil {
			cleanup()
			return "", noop, err
		}
		return base, cleanup, nil
	default:
		return "", noop, fmt.Errorf("不支持的插件来源类型 %q", src.Kind)
	}
}

// npmPackageSpec 组合 npm 包名与版本（支持 @scope/pkg 与已带版本的包名）。
func npmPackageSpec(pkg, version string) string {
	pkg = strings.TrimSpace(pkg)
	version = strings.TrimSpace(version)
	if version == "" {
		return pkg
	}
	atCount := strings.Count(pkg, "@")
	hasVersion := strings.Contains(pkg, "@") && !(strings.HasPrefix(pkg, "@") && atCount == 1)
	if hasVersion {
		return pkg
	}
	return pkg + "@" + version
}

// pluginSubdir 解析来源目录内的可选子目录（path 必须留在来源根内）。
func pluginSubdir(root, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "." || rel == "./" {
		return root, nil
	}
	dir, err := resolveComponentPath(root, rel)
	if err != nil {
		return "", fmt.Errorf("插件来源子目录非法: %w", err)
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("插件来源子目录不存在: %s", rel)
	}
	return dir, nil
}

// ---- 远程拉取辅助 ----

// gitCloneTo 浅克隆一个 Git 仓库到空目录 dest（可指定分支/标签 ref）。
// 启动前校验协议与主机公网可达性，避免市场清单用 Git 地址探测内网/元数据；
// 子进程环境经 safeenv 过滤，不继承宿主凭据类变量。
func gitCloneTo(ctx context.Context, repoURL, ref, dest string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	host, err := gitURLHost(repoURL)
	if err != nil {
		return err
	}
	if err := netguard.ValidateHost(ctx, host); err != nil {
		return fmt.Errorf("Git 仓库地址不允许: %w", err)
	}
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, "\r\n\x00") {
		return fmt.Errorf("Git ref 非法：%q", ref)
	}
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("未找到 git 命令：请安装 Git 或改用本地目录 / 导入 zip 安装插件")
	}
	if err := fileutil.MkdirAll(dest); err != nil {
		return err
	}
	proxy, err := startGitProxy()
	if err != nil {
		return err
	}
	defer proxy.Close()
	args := []string{
		"-c", "http.followRedirects=false",
		"-c", "http.proxy=" + proxy.proxyURL,
		"-c", "https.proxy=" + proxy.proxyURL,
		"clone", "--depth", "1",
	}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	args = append(args, "--", repoURL, dest)
	gitEnv := []string{
		"GIT_TERMINAL_PROMPT=0",
		"HTTP_PROXY=" + proxy.proxyURL, "http_proxy=" + proxy.proxyURL,
		"HTTPS_PROXY=" + proxy.proxyURL, "https_proxy=" + proxy.proxyURL,
		"ALL_PROXY=" + proxy.proxyURL, "all_proxy=" + proxy.proxyURL,
		"NO_PROXY=", "no_proxy=",
	}
	if _, err := runExecEnv(ctx, "", gitEnv, "git", args...); err != nil {
		return fmt.Errorf("克隆 Git 仓库失败: %w", err)
	}
	return nil
}

// npmPackTo 用 `npm pack` 拉取 npm 包并解压到空目录 dest。
func npmPackTo(ctx context.Context, spec, dest string) error {
	spec = strings.TrimSpace(spec)
	if !npmSpecRe.MatchString(spec) {
		return fmt.Errorf("npm 包名非法：%q", spec)
	}
	if _, err := exec.LookPath("npm"); err != nil {
		return fmt.Errorf("未找到 npm 命令：请安装 Node.js/npm，或改用 Git / 本地目录")
	}
	if err := fileutil.MkdirAll(dest); err != nil {
		return err
	}
	packDir, err := os.MkdirTemp("", "desktop-agent-npm-pack-*")
	if err != nil {
		return fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(packDir)
	if _, err := runExecEnv(ctx, packDir, []string{"npm_config_update_notifier=false"}, "npm", "pack", spec, "--ignore-scripts", "--pack-destination", packDir); err != nil {
		return fmt.Errorf("拉取 npm 包失败: %w", err)
	}
	entries, err := os.ReadDir(packDir)
	if err != nil {
		return fmt.Errorf("读取 npm 包产物失败: %w", err)
	}
	tgz := ""
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".tgz") {
			tgz = filepath.Join(packDir, e.Name())
			break
		}
	}
	if tgz == "" {
		return fmt.Errorf("npm pack 未产出 .tgz 包")
	}
	if st, err := os.Stat(tgz); err != nil {
		return fmt.Errorf("读取 npm 包产物失败: %w", err)
	} else if st.Size() > maxPluginTotalSize {
		return fmt.Errorf("npm 包产物超过 %dMB 上限", maxPluginTotalSize>>20)
	}
	if err := extractTarGzTo(tgz, dest); err != nil {
		return fmt.Errorf("解压 npm 包失败: %w", err)
	}
	return flattenSingleTopDir(dest)
}

// downloadTo 下载 http/https 资源到文件，限制大小并检查状态码。
// 与 web_fetch 共用 netguard 外发约束：仅公网 http/https、禁止代理、逐跳重定向校验。
func downloadTo(ctx context.Context, rawURL, dest string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("解析下载地址失败: %w", err)
	}
	if err := netguard.ValidateURL(u); err != nil {
		return fmt.Errorf("下载地址非法: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("构造下载请求失败: %w", err)
	}
	req.Header.Set("User-Agent", "desktop-agent/1.0")
	client := netguard.NewClient(marketplaceFetchTimeout, netguard.DefaultMaxRedirects)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMarketplaceDownload+1))
	if err != nil {
		return fmt.Errorf("读取下载内容失败: %w", err)
	}
	if len(data) > maxMarketplaceDownload {
		return fmt.Errorf("下载内容超过 %dMB 上限", maxMarketplaceDownload>>20)
	}
	if err := fileutil.AtomicWrite(dest, data, fileutil.FilePerm); err != nil {
		return fmt.Errorf("写入下载文件失败: %w", err)
	}
	return nil
}

// mergeEnvOverrides 用 extra 覆盖 base 中同名环境变量（Windows 大小写不敏感），
// 避免宿主已有 HTTP(S)_PROXY / NO_PROXY 等配置与显式覆盖值重复导致行为不确定。
func mergeEnvOverrides(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	override := make(map[string]bool, len(extra))
	for _, e := range extra {
		if k, _, ok := strings.Cut(e, "="); ok {
			override[strings.ToLower(k)] = true
		}
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, e := range base {
		if k, _, ok := strings.Cut(e, "="); ok && override[strings.ToLower(k)] {
			continue
		}
		out = append(out, e)
	}
	return append(out, extra...)
}

// execTailBuffer 是有界输出缓冲：只保留尾部 max 字节，避免恶意/失控子进程输出耗尽内存。
type execTailBuffer struct {
	buf []byte
	max int
}

func (b *execTailBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append(b.buf[:0], b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *execTailBuffer) String() string { return string(b.buf) }

const maxExecCaptureBytes = 256 << 10

// runExec 执行外部命令并收集有界输出；带超时、进程树回收与退出码错误包装。
func runExec(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	return runExecEnv(ctx, dir, nil, name, args...)
}

func runExecEnv(ctx context.Context, dir string, extraEnv []string, name string, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 5 * time.Second
	// 与 bash/MCP/hooks 子进程同一边界：过滤宿主凭据类环境变量后再继承。
	// 即使过滤后为空也必须显式赋值非 nil 切片，否则 os/exec 会回退继承完整宿主环境。
	env, _ := safeenv.Filter(os.Environ())
	if env == nil {
		env = []string{}
	}
	cmd.Env = mergeEnvOverrides(env, extraEnv)
	stdout := &execTailBuffer{max: maxExecCaptureBytes}
	stderr := &execTailBuffer{max: maxExecCaptureBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cleanup, startErr := procutil.StartTree(cmd)
	if startErr != nil {
		return nil, fmt.Errorf("%s 启动失败: %v", name, textutil.RedactSecrets(startErr.Error()))
	}
	defer cleanup()
	runErr := cmd.Wait()
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		// 错误会展示到界面/日志：脱敏并截断，且不回显完整参数（可能含凭据 URL）。
		msg = textutil.RedactSecrets(msg)
		if len(msg) > 300 {
			msg = textutil.TruncateStr(msg, 300)
		}
		return []byte(stdout.String()), fmt.Errorf("%s 执行失败: %s", name, msg)
	}
	return []byte(stdout.String()), nil
}

// extractTarGzTo 安全解压 tar.gz 到目录 dst（拒绝绝对路径、.. 越界、链接与超限）。
func extractTarGzTo(tgzPath, dst string) error {
	st, err := os.Stat(tgzPath)
	if err != nil {
		return err
	}
	if st.Size() > maxPluginTotalSize {
		return fmt.Errorf("压缩包超过 %dMB 上限", maxPluginTotalSize>>20)
	}
	f, err := os.Open(tgzPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	files := 0
	remaining := int64(maxPluginTotalSize)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return fmt.Errorf("压缩包包含链接 %q，已拒绝", hdr.Name)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			return fmt.Errorf("压缩包包含不支持的条目类型 %q，已拒绝: %q", hdr.Typeflag, hdr.Name)
		}
		clean := cleanZipPath(hdr.Name)
		if clean == "" {
			return fmt.Errorf("压缩包含非法路径: %q", hdr.Name)
		}
		files++
		if files > maxPluginFiles {
			return fmt.Errorf("压缩包文件数超过上限 %d", maxPluginFiles)
		}
		if hdr.Size < 0 || hdr.Size > maxPluginFileSize {
			return fmt.Errorf("文件 %q 超过单文件上限 %dMB", hdr.Name, maxPluginFileSize>>20)
		}
		// 按实际解出的字节计数并受共享总量上限约束，不信任 tar 头自报大小。
		allowed := int64(maxPluginFileSize)
		if remaining < allowed {
			allowed = remaining
		}
		if allowed < 0 {
			allowed = 0
		}
		data, err := io.ReadAll(io.LimitReader(tr, allowed+1))
		if err != nil {
			return err
		}
		if int64(len(data)) > maxPluginFileSize {
			return fmt.Errorf("文件 %q 超过单文件上限 %dMB", hdr.Name, maxPluginFileSize>>20)
		}
		if int64(len(data)) > remaining {
			return fmt.Errorf("解压总量超过上限 %dMB", maxPluginTotalSize>>20)
		}
		remaining -= int64(len(data))
		target := filepath.Join(dst, filepath.FromSlash(clean))
		if err := fileutil.MkdirAll(filepath.Dir(target)); err != nil {
			return err
		}
		perm := fileutil.FilePerm
		if hdr.Mode&0o111 != 0 {
			perm = 0o700
		}
		if err := fileutil.AtomicWrite(target, data, perm); err != nil {
			return err
		}
	}
	if files == 0 {
		return fmt.Errorf("压缩包为空")
	}
	return nil
}

// extractZipGeneric 安全解压普通 zip 到目录 dst（不要求包含插件 manifest）。
func extractZipGeneric(zipPath, dst string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开压缩包失败: %w", err)
	}
	defer r.Close()
	files := 0
	remaining := int64(maxPluginTotalSize)
	for _, f := range r.File {
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			continue
		}
		clean := cleanZipPath(f.Name)
		if clean == "" {
			return fmt.Errorf("压缩包含非法路径: %q", f.Name)
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("压缩包包含链接 %q，已拒绝", f.Name)
		}
		files++
		if files > maxPluginFiles {
			return fmt.Errorf("压缩包文件数超过上限 %d", maxPluginFiles)
		}
		if f.UncompressedSize64 > maxPluginFileSize {
			return fmt.Errorf("文件 %q 超过单文件上限 %dMB", f.Name, maxPluginFileSize>>20)
		}
		target := filepath.Join(dst, filepath.FromSlash(clean))
		if err := extractZipFile(f, target, &remaining); err != nil {
			return fmt.Errorf("解压 %q 失败: %w", f.Name, err)
		}
	}
	if files == 0 {
		return fmt.Errorf("压缩包为空")
	}
	return flattenSingleTopDir(dst)
}

// flattenSingleTopDir 若目录内只有单个顶层目录（如 npm 的 package/、zip 的 repo-main/），
// 把其内容上移一层，便于按插件根目录加载。
func flattenSingleTopDir(dst string) error {
	entries, err := os.ReadDir(dst)
	if err != nil {
		return err
	}
	// 忽略隐藏文件（如尚未删除的 .download.zip 不在调用时存在）
	var visible []os.DirEntry
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			visible = append(visible, e)
		}
	}
	if len(visible) != 1 || !visible[0].IsDir() {
		return nil
	}
	top := filepath.Join(dst, visible[0].Name())
	children, err := os.ReadDir(top)
	if err != nil {
		return err
	}
	for _, child := range children {
		from := filepath.Join(top, child.Name())
		to := filepath.Join(dst, child.Name())
		if _, err := os.Stat(to); err == nil {
			return fmt.Errorf("目录展开冲突: %s", child.Name())
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
	}
	return os.Remove(top)
}

// CleanupMarketplaceTemps 清理市场缓存目录下崩溃残留的 .tmp-* 与 .bak 目录。
func (m *Manager) CleanupMarketplaceTemps() {
	root := m.marketplaceRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		n := e.Name()
		switch {
		case strings.HasPrefix(n, ".tmp-"):
			_ = os.RemoveAll(filepath.Join(root, n))
		case strings.HasSuffix(n, ".bak"):
			bak := filepath.Join(root, n)
			target := strings.TrimSuffix(bak, ".bak")
			if _, statErr := os.Lstat(target); os.IsNotExist(statErr) {
				if renameErr := os.Rename(bak, target); renameErr == nil {
					continue
				}
			}
			_ = os.RemoveAll(bak)
		}
	}
}
