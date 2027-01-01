// Package plugin 管理只包含技能的插件包与 Claude Code 兼容的插件市场。
//
// 插件包由一份身份 manifest 与一个或多个技能目录组成，不承载 MCP、hooks、
// 斜杠命令、子代理或用户配置。安装后的插件立即把技能暴露给技能目录；
// 插件自身没有启停状态，单个技能的禁用仍由技能设置控制。
package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"desktop-agent/backend/errcode"
)

// 市场与插件 manifest 的固定位置。
const (
	ManifestDir     = ".claude-plugin"
	MarketplaceName = "marketplace.json"
	PluginName      = "plugin.json"
)

// OfficialMarketplaceSource 是官方插件市场的 GitHub 仓库（owner/repo）。
const OfficialMarketplaceSource = "anthropics/claude-plugins-official"

// 市场条目支持的来源类型。
const (
	SourceRelative  = "relative"
	SourceURL       = "url"
	SourceGitSubdir = "git-subdir"
	SourceGitHub    = "github"
)

// Owner 标识市场或插件作者。
type Owner struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// MarketplaceMetadata 是市场清单的可选元数据。
type MarketplaceMetadata struct {
	Description string `json:"description"`
	Version     string `json:"version"`
}

// Marketplace 是一份插件目录。
type Marketplace struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Owner       Owner               `json:"owner"`
	Metadata    MarketplaceMetadata `json:"metadata"`
	Plugins     []MarketplacePlugin `json:"plugins"`
}

// MarketplacePlugin 是目录里的一个插件条目。
type MarketplacePlugin struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Strict      bool   `json:"strict"`
	Source      Source `json:"source"`
}

// Manifest 是插件自身的身份信息，位于 <plugin>/.claude-plugin/plugin.json。
// 清单里的其他能力字段一律不读取：插件只支持技能。
type Manifest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Version     string   `json:"version"`
	Author      Owner    `json:"author"`
	Homepage    string   `json:"homepage"`
	Repository  string   `json:"repository"`
	License     string   `json:"license"`
	Keywords    []string `json:"keywords"`
}

// Source 定位一个插件包。允许是市场仓库内的相对路径，或远程 Git 仓库。
type Source struct {
	Kind string
	Path string
	URL  string
	Repo string
	Ref  string
	Sha  string
}

// UnmarshalJSON 接受裸字符串（市场仓库内相对路径）与对象两种形态。
func (s *Source) UnmarshalJSON(data []byte) error {
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		s.Kind = SourceRelative
		s.Path = str
		return s.validate()
	}
	var raw struct {
		Source string `json:"source"`
		URL    string `json:"url"`
		Repo   string `json:"repo"`
		Path   string `json:"path"`
		Ref    string `json:"ref"`
		Sha    string `json:"sha"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return errcode.Errorf(errcode.ErrFailedToParsePluginSource, err)
	}
	s.URL, s.Repo, s.Path, s.Ref, s.Sha = raw.URL, raw.Repo, raw.Path, raw.Ref, raw.Sha
	s.Kind = strings.TrimSpace(raw.Source)
	if s.Kind == "" {
		switch {
		case s.Repo != "":
			s.Kind = SourceGitHub
		case s.URL != "":
			s.Kind = SourceURL
		default:
			s.Kind = SourceRelative
		}
	}
	if s.Kind == SourceGitHub && s.Repo != "" {
		s.URL = "https://github.com/" + strings.TrimSpace(s.Repo) + ".git"
	}
	return s.validate()
}

func (s Source) validate() error {
	switch s.Kind {
	case SourceRelative:
		if strings.TrimSpace(s.Path) == "" {
			return errcode.Errorf(errcode.ErrRelativePathSourceIsMissingPath)
		}
	case SourceGitHub:
		if !githubRepoRe.MatchString(strings.TrimSpace(s.Repo)) {
			return errcode.Errorf(errcode.ErrGithubSourceMustBeOwnerRepo, s.Repo)
		}
	case SourceURL, SourceGitSubdir:
		if strings.TrimSpace(s.URL) == "" {
			return errcode.Errorf(errcode.ErrSourceIsMissingUrl, s.Kind)
		}
		if s.Kind == SourceGitSubdir && strings.TrimSpace(s.Path) == "" {
			return errcode.Errorf(errcode.ErrGitSubdirSourceIsMissingPath)
		}
	default:
		return errcode.Errorf(errcode.ErrUnsupportedPluginSourceType, s.Kind)
	}
	return nil
}

// IsRemote 报告来源是否需要克隆远程 Git 仓库。
func (s Source) IsRemote() bool { return s.Kind != SourceRelative }

// KindLabel 返回用于界面展示的来源类型标签。
func (s Source) KindLabel() string {
	if s.Kind == "" {
		return SourceRelative
	}
	return s.Kind
}

// ReadMarketplace 读取并校验市场目录里的 .claude-plugin/marketplace.json。
func ReadMarketplace(dir string) (*Marketplace, error) {
	path := filepath.Join(dir, ManifestDir, MarketplaceName)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errcode.Errorf(errcode.ErrDirectoryIsNotAMarketplaceMissing, ManifestDir, MarketplaceName)
		}
		return nil, errcode.Errorf(errcode.ErrFailedToReadMarketplaceManifest, err)
	}
	var m Marketplace
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToParseMarketplaceManifest, err)
	}
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		m.Name = filepath.Base(filepath.Clean(dir))
	}
	if err := ValidName(m.Name); err != nil {
		return nil, errcode.Errorf(errcode.ErrInvalidMarketplaceName3, err)
	}
	if len(m.Plugins) == 0 {
		return nil, errcode.Errorf(errcode.ErrMarketplaceHasNoPluginEntries, m.Name)
	}
	seen := make(map[string]bool, len(m.Plugins))
	for i := range m.Plugins {
		p := &m.Plugins[i]
		p.Name = strings.TrimSpace(p.Name)
		if err := ValidName(p.Name); err != nil {
			return nil, errcode.Errorf(errcode.ErrInvalidPluginNameInMarketplace, m.Name, err)
		}
		if seen[p.Name] {
			return nil, errcode.Errorf(errcode.ErrMarketplaceHasDuplicatePlugins, m.Name, p.Name)
		}
		seen[p.Name] = true
		if err := p.Source.validate(); err != nil {
			return nil, errcode.Errorf(errcode.ErrMarketplacePluginHasAnInvalidSource, m.Name, p.Name, err)
		}
	}
	return &m, nil
}

// FindPlugin 在市场清单中按名称查找插件条目。
func (m *Marketplace) FindPlugin(name string) (MarketplacePlugin, bool) {
	for _, p := range m.Plugins {
		if p.Name == name {
			return p, true
		}
	}
	return MarketplacePlugin{}, false
}

// ReadManifest 读取插件身份 manifest（.claude-plugin/plugin.json）。
// 文件不存在时返回空 manifest；manifest 仅作为身份/版本来源，缺失不阻止技能加载。
func ReadManifest(dir string) (Manifest, error) {
	path := filepath.Join(dir, ManifestDir, PluginName)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Manifest{}, nil
		}
		return Manifest{}, errcode.Errorf(errcode.ErrFailedToReadPluginManifest, err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, errcode.Errorf(errcode.ErrFailedToParsePluginManifest, err)
	}
	return m, nil
}
