package plugin

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/netguard"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/version"
	"desktop-agent/backend/workspace"
)

const marketplaceFetchTimeout = 3 * time.Minute

var githubRepoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// MarketplaceInfo 是一个已添加插件市场的只读快照。
type MarketplaceInfo struct {
	Name    string
	Source  string
	Dir     string
	Plugins []MarketplacePluginInfo
	Error   string
}

// MarketplacePluginInfo 是市场清单中一个插件条目的摘要。
type MarketplacePluginInfo struct {
	Name        string
	Description string
	Version     string
	SourceKind  string
	Installed   bool
	HasUpdate   bool // 已安装且记录了版本时，市场版本与本机版本不同
}

// resolveInputSource 把用户输入的本地目录、owner/repo 或 http(s) Git 地址归一化。
func resolveInputSource(source string) (normalized string, local bool, err error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return "", false, fmt.Errorf("市场来源不能为空")
	}
	source = strings.TrimSuffix(source, "/")
	if st, statErr := os.Stat(source); statErr == nil && st.IsDir() {
		abs, absErr := filepath.Abs(source)
		if absErr != nil {
			return "", false, fmt.Errorf("解析本地市场目录失败: %w", absErr)
		}
		return abs, true, nil
	}
	if strings.Contains(source, "://") {
		if _, err := gitURLHost(source); err != nil {
			return "", false, err
		}
		return source, false, nil
	}
	if githubRepoRe.MatchString(source) {
		return "https://github.com/" + source + ".git", false, nil
	}
	return "", false, fmt.Errorf("市场来源只支持本地目录、owner/repo 或 http(s) Git 地址：%q", source)
}

// gitURLHost 解析 Git 地址主机名；仅接受 http/https 且不允许内嵌凭据。
func gitURLHost(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("Git 地址为空")
	}
	if strings.ContainsAny(raw, "\r\n\x00") {
		return "", fmt.Errorf("Git 地址包含非法控制字符")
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
		return "", fmt.Errorf("Git 地址不允许内嵌用户名/密码凭据")
	}
	return u.Hostname(), nil
}

// gitCloneTo 浅克隆一个 Git 仓库到空目录 dest（可指定分支/标签 ref）。
// 启动前校验协议与主机公网可达性，子进程经 safeenv 过滤且通过本地代理拨号。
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
		return fmt.Errorf("未找到 git 命令：请先安装 Git")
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

// headSha 返回仓库当前提交（非 Git 目录返回空串）。
func headSha(ctx context.Context, dir string) string {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return ""
	}
	out, err := runExecEnv(ctx, dir, []string{"GIT_TERMINAL_PROMPT=0"}, "git", "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// safeSubdir 解析 root 下的相对子目录，拒绝绝对路径、.. 穿越与链接逃逸。
func safeSubdir(root, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "." || rel == "./" {
		return root, nil
	}
	if filepath.IsAbs(rel) || strings.ContainsAny(rel, "\r\n\x00") {
		return "", fmt.Errorf("子目录路径非法：%q", rel)
	}
	abs, err := workspace.SafePath(root, filepath.FromSlash(rel))
	if err != nil {
		return "", fmt.Errorf("子目录 %q 非法: %w", rel, err)
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("子目录不存在：%s", rel)
	}
	return abs, nil
}

func ensureRoot(root string) error { return fileutil.MkdirAll(root) }

// swapDir 用 stage 原子替换 target；旧目录暂存到 backup，失败时恢复。
func swapDir(stage, target, backup string) error {
	_ = os.RemoveAll(backup)
	hadOld := false
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, backup); err != nil {
			return fmt.Errorf("备份旧目录失败: %w", err)
		}
		hadOld = true
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(stage, target); err != nil {
		if hadOld {
			_ = os.Rename(backup, target)
		}
		return fmt.Errorf("替换目录失败: %w", err)
	}
	if hadOld {
		_ = os.RemoveAll(backup)
	}
	return nil
}

// AddMarketplace 添加或刷新一个插件市场：本地目录原地读取，远程仓库克隆到 plugins/marketplaces/<name>。
func (m *Manager) AddMarketplace(source string) (string, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	normalized, local, err := resolveInputSource(source)
	if err != nil {
		return "", err
	}
	if err := ensureRoot(m.root); err != nil {
		return "", err
	}
	reg, err := loadRegistry(m.dataDir)
	if err != nil {
		return "", err
	}

	var manifest *Marketplace
	var location string
	if local {
		if pathContains(normalized, m.root) || pathContains(m.root, normalized) {
			return "", fmt.Errorf("市场目录不能与插件数据目录重叠: %s", source)
		}
		manifest, err = ReadMarketplace(normalized)
		if err != nil {
			return "", err
		}
		location = normalized
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), marketplaceFetchTimeout)
		defer cancel()
		tmp, err := os.MkdirTemp(m.root, ".tmp-market-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(tmp)
		if err := gitCloneTo(ctx, normalized, "", tmp); err != nil {
			return "", err
		}
		manifest, err = ReadMarketplace(tmp)
		if err != nil {
			return "", err
		}
		target, err := m.marketplaceDir(manifest.Name)
		if err != nil {
			return "", err
		}
		if err := swapDir(tmp, target, filepath.Join(m.root, ".tmp-market-bak-"+manifest.Name)); err != nil {
			return "", err
		}
		location = target
	}

	old := reg.Marketplaces[manifest.Name]
	reg.Marketplaces[manifest.Name] = MarketplaceRecord{
		Source:          normalized,
		InstallLocation: location,
		LastUpdated:     time.Now().UTC(),
	}
	if err := saveRegistry(m.dataDir, reg); err != nil {
		return "", err
	}
	// 市场来源从远程切换为本地（或名称变化后的新位置）时，清理不再使用的旧缓存。
	if old.InstallLocation != "" && old.InstallLocation != location &&
		pathContains(m.marketplaceRoot(), old.InstallLocation) {
		_ = os.RemoveAll(old.InstallLocation)
	}
	m.logger().Info("plugin: marketplace added", "marketplace", manifest.Name, "source", textutil.RedactSecrets(normalized))
	return manifest.Name, nil
}

// RemoveMarketplace 移除市场记录与远程缓存，不影响已安装插件；本地市场目录不会被删除。
func (m *Manager) RemoveMarketplace(name string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	reg, err := loadRegistry(m.dataDir)
	if err != nil {
		return err
	}
	rec, ok := reg.Marketplaces[name]
	if !ok {
		return fmt.Errorf("插件市场不存在：%s", name)
	}
	if rec.InstallLocation != "" && pathContains(m.marketplaceRoot(), rec.InstallLocation) {
		if err := os.RemoveAll(rec.InstallLocation); err != nil {
			return fmt.Errorf("删除市场缓存失败: %w", err)
		}
	}
	delete(reg.Marketplaces, name)
	if err := saveRegistry(m.dataDir, reg); err != nil {
		return err
	}
	m.logger().Info("plugin: marketplace removed", "marketplace", name)
	return nil
}

// RefreshMarketplace 重新读取本地市场或重新克隆远程市场，校验名称一致后替换缓存。
func (m *Manager) RefreshMarketplace(name string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	reg, err := loadRegistry(m.dataDir)
	if err != nil {
		return err
	}
	rec, ok := reg.Marketplaces[name]
	if !ok {
		return fmt.Errorf("插件市场不存在：%s", name)
	}
	_, local, err := resolveInputSource(rec.Source)
	if err != nil {
		return err
	}
	if local {
		manifest, err := ReadMarketplace(rec.Source)
		if err != nil {
			return err
		}
		if manifest.Name != name {
			return fmt.Errorf("市场名称不一致：记录为 %q，清单为 %q", name, manifest.Name)
		}
	} else {
		if err := ensureRoot(m.root); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), marketplaceFetchTimeout)
		defer cancel()
		tmp, err := os.MkdirTemp(m.root, ".tmp-market-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if err := gitCloneTo(ctx, rec.Source, "", tmp); err != nil {
			return err
		}
		manifest, err := ReadMarketplace(tmp)
		if err != nil {
			return err
		}
		if manifest.Name != name {
			return fmt.Errorf("市场名称不一致：记录为 %q，远端清单为 %q", name, manifest.Name)
		}
		target, err := m.marketplaceDir(name)
		if err != nil {
			return err
		}
		if err := swapDir(tmp, target, filepath.Join(m.root, ".tmp-market-bak-"+name)); err != nil {
			return err
		}
		rec.InstallLocation = target
	}
	rec.LastUpdated = time.Now().UTC()
	reg.Marketplaces[name] = rec
	if err := saveRegistry(m.dataDir, reg); err != nil {
		return err
	}
	m.logger().Info("plugin: marketplace refreshed", "marketplace", name)
	return nil
}

// Marketplaces 返回全部市场与条目的只读快照（按名称排序）。
func (m *Manager) Marketplaces() []MarketplaceInfo {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	reg, err := loadRegistry(m.dataDir)
	if err != nil {
		return []MarketplaceInfo{}
	}
	names := sortedNames(reg.Marketplaces)
	out := make([]MarketplaceInfo, 0, len(names))
	for _, name := range names {
		rec := reg.Marketplaces[name]
		info := MarketplaceInfo{
			Name:    name,
			Source:  rec.Source,
			Dir:     rec.InstallLocation,
			Plugins: []MarketplacePluginInfo{},
		}
		manifest, err := ReadMarketplace(rec.InstallLocation)
		if err != nil {
			info.Error = err.Error()
			out = append(out, info)
			continue
		}
		for _, p := range manifest.Plugins {
			inst, installed := reg.Plugins[p.Name]
			info.Plugins = append(info.Plugins, MarketplacePluginInfo{
				Name:        p.Name,
				Description: p.Description,
				Version:     p.Version,
				SourceKind:  p.Source.KindLabel(),
				Installed:   installed,
				HasUpdate:   installed && p.Version != "" && inst.CatalogVersion != "" && version.Compare(p.Version, inst.CatalogVersion) > 0,
			})
		}
		out = append(out, info)
	}
	return out
}

// resolvePluginSource 把市场条目来源解析成一个可复制的本地目录，并返回应记录的 commit。
// 远程来源克隆到 root 下的临时目录，由返回的 cleanup 清理。
func (m *Manager) resolvePluginSource(ctx context.Context, marketDir string, entry MarketplacePlugin) (dir string, cleanup func(), sha string, err error) {
	noop := func() {}
	src := entry.Source
	if !src.IsRemote() {
		dir, err = safeSubdir(marketDir, src.Path)
		if err != nil {
			return "", noop, "", fmt.Errorf("插件 %q 的来源目录非法: %w", entry.Name, err)
		}
		return dir, noop, headSha(ctx, marketDir), nil
	}
	tmp, err := os.MkdirTemp(m.root, ".tmp-fetch-")
	if err != nil {
		return "", noop, "", err
	}
	cleanup = func() { _ = os.RemoveAll(tmp) }
	repoURL := src.URL
	if src.Kind == SourceGitHub && src.Repo != "" {
		repoURL = "https://github.com/" + strings.TrimSpace(src.Repo) + ".git"
	}
	if err := gitCloneTo(ctx, repoURL, src.Ref, tmp); err != nil {
		cleanup()
		return "", noop, "", err
	}
	sha = headSha(ctx, tmp)
	if src.Kind == SourceGitSubdir {
		sub, err := safeSubdir(tmp, src.Path)
		if err != nil {
			cleanup()
			return "", noop, "", fmt.Errorf("插件 %q 的子目录非法: %w", entry.Name, err)
		}
		return sub, cleanup, sha, nil
	}
	return tmp, cleanup, sha, nil
}

// stagePlugin 校验来源插件只含技能后复制到暂存目录，并再次校验暂存结果。
func (m *Manager) stagePlugin(srcDir, name string) (string, *Bundle, error) {
	bundle, err := LoadBundle(srcDir, name)
	if err != nil {
		return "", nil, err
	}
	if len(bundle.Skills) == 0 {
		return "", nil, fmt.Errorf("插件 %q 不包含任何有效技能，已拒绝安装", name)
	}
	if err := ensureRoot(m.root); err != nil {
		return "", nil, err
	}
	stage, err := os.MkdirTemp(m.root, ".tmp-stage-")
	if err != nil {
		return "", nil, err
	}
	if err := copyDirTree(srcDir, stage); err != nil {
		_ = os.RemoveAll(stage)
		return "", nil, fmt.Errorf("复制插件文件失败: %w", err)
	}
	staged, err := LoadBundle(stage, name)
	if err != nil {
		_ = os.RemoveAll(stage)
		return "", nil, err
	}
	if len(staged.Skills) == 0 {
		_ = os.RemoveAll(stage)
		return "", nil, fmt.Errorf("插件 %q 不包含任何有效技能，已拒绝安装", name)
	}
	return stage, staged, nil
}

func pluginVersion(entry MarketplacePlugin, bundle *Bundle) string {
	if bundle != nil && bundle.Version != "" {
		return bundle.Version
	}
	return entry.Version
}

// InstallMarketplacePlugin 从指定市场安装一个只含技能的插件；安装后技能立即可用。
func (m *Manager) InstallMarketplacePlugin(market, pluginName string) (string, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if err := ValidName(pluginName); err != nil {
		return "", fmt.Errorf("插件名 %q 非法: %w", pluginName, err)
	}
	reg, err := loadRegistry(m.dataDir)
	if err != nil {
		return "", err
	}
	if _, exists := reg.Plugins[pluginName]; exists {
		return "", fmt.Errorf("插件 %q 已安装，请使用更新", pluginName)
	}
	rec, ok := reg.Marketplaces[market]
	if !ok {
		return "", fmt.Errorf("插件市场不存在：%s", market)
	}
	manifest, err := ReadMarketplace(rec.InstallLocation)
	if err != nil {
		return "", err
	}
	entry, ok := manifest.FindPlugin(pluginName)
	if !ok {
		return "", fmt.Errorf("插件市场 %q 中没有插件 %q", market, pluginName)
	}
	final, err := m.pluginDir(pluginName)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Stat(final); statErr == nil {
		return "", fmt.Errorf("插件目录已存在但未登记：%s", final)
	} else if !os.IsNotExist(statErr) {
		return "", statErr
	}

	ctx, cancel := context.WithTimeout(context.Background(), marketplaceFetchTimeout)
	defer cancel()
	srcDir, cleanup, sha, err := m.resolvePluginSource(ctx, rec.InstallLocation, entry)
	if err != nil {
		return "", err
	}
	defer cleanup()
	if pathContains(final, srcDir) {
		return "", fmt.Errorf("拒绝把插件安装到包含其来源的目录：%s", final)
	}
	stage, bundle, err := m.stagePlugin(srcDir, pluginName)
	if err != nil {
		return "", err
	}
	if err := os.Rename(stage, final); err != nil {
		_ = os.RemoveAll(stage)
		return "", fmt.Errorf("安装插件失败: %w", err)
	}
	reg.Plugins[pluginName] = Installed{
		Marketplace:    market,
		Version:        pluginVersion(entry, bundle),
		CatalogVersion: entry.Version,
		URL:            entry.Source.URL,
		Ref:            entry.Source.Ref,
		Sha:            sha,
		Path:           final,
		InstalledAt:    time.Now().UTC(),
	}
	if err := saveRegistry(m.dataDir, reg); err != nil {
		_ = os.RemoveAll(final)
		return "", err
	}
	m.Reload()
	m.logger().Info("plugin: installed from marketplace", "plugin", pluginName, "marketplace", market)
	return pluginName, nil
}

// UpdateMarketplacePlugin 从已安装插件记录的市场重新拉取并替换插件文件，失败时保留旧版本。
func (m *Manager) UpdateMarketplacePlugin(market, pluginName string) (string, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	reg, err := loadRegistry(m.dataDir)
	if err != nil {
		return "", err
	}
	inst, ok := reg.Plugins[pluginName]
	if !ok {
		return "", fmt.Errorf("插件不存在：%s", pluginName)
	}
	if inst.Marketplace == "" {
		return "", fmt.Errorf("插件 %q 不是从插件市场安装的，无法从市场更新", pluginName)
	}
	if market == "" {
		market = inst.Marketplace
	}
	if market != inst.Marketplace {
		return "", fmt.Errorf("插件 %q 来自市场 %q，不是 %q", pluginName, inst.Marketplace, market)
	}
	rec, ok := reg.Marketplaces[market]
	if !ok {
		return "", fmt.Errorf("插件市场不存在：%s", market)
	}
	manifest, err := ReadMarketplace(rec.InstallLocation)
	if err != nil {
		return "", err
	}
	entry, ok := manifest.FindPlugin(pluginName)
	if !ok {
		return "", fmt.Errorf("插件市场 %q 中没有插件 %q", market, pluginName)
	}
	ctx, cancel := context.WithTimeout(context.Background(), marketplaceFetchTimeout)
	defer cancel()
	srcDir, cleanup, sha, err := m.resolvePluginSource(ctx, rec.InstallLocation, entry)
	if err != nil {
		return "", err
	}
	defer cleanup()
	final, err := m.pluginDir(pluginName)
	if err != nil {
		return "", err
	}
	if pathContains(final, srcDir) {
		return "", fmt.Errorf("拒绝把插件更新到包含其来源的目录：%s", final)
	}
	stage, bundle, err := m.stagePlugin(srcDir, pluginName)
	if err != nil {
		return "", err
	}
	// 更新先保留旧目录备份，直到注册表写入成功后才清理；注册表写失败时恢复旧版本。
	backup := filepath.Join(m.root, ".tmp-rollback-"+pluginName)
	_ = os.RemoveAll(backup)
	hadOld := false
	if _, statErr := os.Stat(final); statErr == nil {
		if err := os.Rename(final, backup); err != nil {
			_ = os.RemoveAll(stage)
			return "", fmt.Errorf("备份旧插件目录失败: %w", err)
		}
		hadOld = true
	} else if !os.IsNotExist(statErr) {
		_ = os.RemoveAll(stage)
		return "", statErr
	}
	if err := os.Rename(stage, final); err != nil {
		if hadOld {
			_ = os.Rename(backup, final)
		}
		_ = os.RemoveAll(stage)
		return "", fmt.Errorf("替换插件目录失败: %w", err)
	}
	updated := Installed{
		Marketplace:    market,
		Version:        pluginVersion(entry, bundle),
		CatalogVersion: entry.Version,
		URL:            entry.Source.URL,
		Ref:            entry.Source.Ref,
		Sha:            sha,
		Path:           final,
		InstalledAt:    time.Now().UTC(),
	}
	reg.Plugins[pluginName] = updated
	if err := saveRegistry(m.dataDir, reg); err != nil {
		_ = os.RemoveAll(final)
		if hadOld {
			_ = os.Rename(backup, final)
		}
		m.Reload()
		return "", err
	}
	if hadOld {
		_ = os.RemoveAll(backup)
	}
	m.Reload()
	m.logger().Info("plugin: updated from marketplace", "plugin", pluginName, "marketplace", market)
	return pluginName, nil
}

// RemovePlugin 卸载一个插件并删除其技能文件。
func (m *Manager) RemovePlugin(name string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	reg, err := loadRegistry(m.dataDir)
	if err != nil {
		return err
	}
	if _, ok := reg.Plugins[name]; !ok {
		return fmt.Errorf("插件不存在：%s", name)
	}
	final, err := m.pluginDir(name)
	if err != nil {
		return err
	}
	backup := filepath.Join(m.root, ".tmp-rollback-"+name)
	_ = os.RemoveAll(backup)
	hadDir := false
	if _, statErr := os.Stat(final); statErr == nil {
		if err := os.Rename(final, backup); err != nil {
			return fmt.Errorf("移除插件目录失败: %w", err)
		}
		hadDir = true
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	delete(reg.Plugins, name)
	if err := saveRegistry(m.dataDir, reg); err != nil {
		if hadDir {
			_ = os.Rename(backup, final)
		}
		return err
	}
	if hadDir {
		_ = os.RemoveAll(backup)
	}
	m.Reload()
	m.logger().Info("plugin: removed", "plugin", name)
	return nil
}
