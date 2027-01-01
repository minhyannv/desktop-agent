package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
)

// 安装限制：防止异常大的插件目录占满配置目录。
const (
	maxPluginFiles     = 2000
	maxPluginFileSize  = 10 << 20 // 单文件 10MB
	maxPluginTotalSize = 50 << 20 // 总量 50MB
)

const registryVersion = 1

// MarketplaceRecord 是已添加市场的持久化记录。
type MarketplaceRecord struct {
	Source          string    `json:"source"`
	InstallLocation string    `json:"installLocation"` // 本地市场是其目录，远程市场是 plugins/marketplaces/<name>
	LastUpdated     time.Time `json:"lastUpdated"`
}

// Installed 是一个已安装插件的来源与版本记录。
type Installed struct {
	Marketplace    string    `json:"marketplace,omitempty"`
	Version        string    `json:"version,omitempty"`
	CatalogVersion string    `json:"catalogVersion,omitempty"` // 安装时市场清单里的版本，用于判断更新
	URL            string    `json:"url,omitempty"`
	Ref            string    `json:"ref,omitempty"`
	Sha            string    `json:"sha,omitempty"`
	Path           string    `json:"path,omitempty"`
	InstalledAt    time.Time `json:"installedAt"`
	UpdatedAt      time.Time `json:"updatedAt,omitempty"` // 最近一次从市场更新的时间（安装时为零）
}

// Registry 是 plugins/installed.json 的单一事实来源，记录市场与已安装插件。
type Registry struct {
	Version      int                          `json:"version"`
	Marketplaces map[string]MarketplaceRecord `json:"marketplaces"`
	Plugins      map[string]Installed         `json:"plugins"`
}

func newRegistry() *Registry {
	return &Registry{
		Version:      registryVersion,
		Marketplaces: map[string]MarketplaceRecord{},
		Plugins:      map[string]Installed{},
	}
}

// RootDir 返回插件根目录（<dataDir>/plugins）。
func RootDir(dataDir string) string { return filepath.Join(dataDir, "plugins") }

func registryPath(dataDir string) string {
	return filepath.Join(RootDir(dataDir), "installed.json")
}

func loadRegistry(dataDir string) (*Registry, error) {
	raw, err := os.ReadFile(registryPath(dataDir))
	if err != nil {
		if os.IsNotExist(err) {
			return newRegistry(), nil
		}
		return nil, errcode.Errorf(errcode.ErrFailedToReadPluginRecords, err)
	}
	var r Registry
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToParsePluginRecords, err)
	}
	if r.Marketplaces == nil {
		r.Marketplaces = map[string]MarketplaceRecord{}
	}
	if r.Plugins == nil {
		r.Plugins = map[string]Installed{}
	}
	r.Version = registryVersion
	return &r, nil
}

func saveRegistry(dataDir string, r *Registry) error {
	r.Version = registryVersion
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := fileutil.MkdirAll(RootDir(dataDir)); err != nil {
		return err
	}
	return fileutil.AtomicWrite(registryPath(dataDir), data, fileutil.FilePerm)
}

// ValidName 报告名称能否安全地作为插件/市场目录名。
// 名称来自第三方市场清单，必须拒绝路径分隔符、.. 与保留目录。
func ValidName(name string) error {
	if name == "" {
		return errcode.Errorf(errcode.ErrNameIsRequired)
	}
	if strings.TrimSpace(name) != name {
		return errcode.Errorf(errcode.ErrNameMustNotHaveLeadingOrTrailingWhitespace, name)
	}
	if name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return errcode.Errorf(errcode.ErrNameMustNotBeAHiddenDirectoryName, name)
	}
	if strings.ContainsAny(name, `/\`) || filepath.VolumeName(name) != "" {
		return errcode.Errorf(errcode.ErrNameMustNotContainPathSeparators, name)
	}
	if filepath.Base(name) != name || filepath.Clean(name) != name {
		return errcode.Errorf(errcode.ErrNameMustBeASinglePathSegment, name)
	}
	switch strings.ToLower(name) {
	case "marketplaces", "installed.json":
		return errcode.Errorf(errcode.ErrNameIsReserved, name)
	}
	return nil
}

// copyDirTree 把 src 目录复制到 dst。只接受普通文件与目录：符号链接、junction、
// 设备文件一律拒绝，避免把插件目录外内容带入配置目录。
// 文件落盘走 fileutil.AtomicWrite：普通文件 0600，保留可执行位（0700），目录 0700。
func copyDirTree(src, dst string) error {
	files := 0
	var total int64
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dst, rel)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errcode.Errorf(errcode.ErrPluginContainsALinkRejected, filepath.ToSlash(rel))
		}
		if info.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return fileutil.MkdirAll(target)
		}
		if !info.Mode().IsRegular() {
			return errcode.Errorf(errcode.ErrPluginContainsANonRegularFileRejected, filepath.ToSlash(rel))
		}
		files++
		if files > maxPluginFiles {
			return errcode.Errorf(errcode.ErrPluginFileCountExceedsLimit, maxPluginFiles)
		}
		if info.Size() > maxPluginFileSize {
			return errcode.Errorf(errcode.ErrFileExceedsTheMbSingleFileLimit, filepath.ToSlash(rel), maxPluginFileSize>>20)
		}
		total += info.Size()
		if total > maxPluginTotalSize {
			return errcode.Errorf(errcode.ErrPluginSizeExceedsLimitMb, maxPluginTotalSize>>20)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return errcode.Errorf(errcode.ErrFailedToRead, filepath.ToSlash(rel), err)
		}
		perm := fileutil.FilePerm
		if info.Mode()&0o111 != 0 {
			perm = 0o700
		}
		if err := fileutil.AtomicWrite(target, data, perm); err != nil {
			return errcode.Errorf(errcode.ErrFailedToWrite, filepath.ToSlash(rel), err)
		}
		return nil
	})
}

// pathContains 报告 parent 是否等于 child 或为 child 的祖先目录（纯词法、基于绝对路径）。
func pathContains(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// sortedNames 返回 map 的键按字典序排序后的切片。
func sortedNames[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
