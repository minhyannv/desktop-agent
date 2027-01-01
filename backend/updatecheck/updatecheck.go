// Package updatecheck 负责应用更新检查与安装包下载。
// 所有公网 HTTP 访问默认经 backend/netguard 的受约束客户端发出；
// 为便于测试注入 httptest 客户端，同时提供 CheckWithClient / DownloadWithClient。
package updatecheck

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"desktop-agent/backend/errcode"
	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/netguard"
	"desktop-agent/backend/version"
)

const (
	// userAgent 是请求更新源时使用的标识。
	userAgent = "desktop-agent-updatecheck"
	// maxMetadataBytes 限制更新元数据响应体大小，避免异常响应耗尽内存。
	maxMetadataBytes = 1 << 20 // 1 MiB
	// maxDownloadBytes 是安装包下载大小上限（500MB）。
	maxDownloadBytes = 500 << 20
	// checkTimeout 是更新检查请求的整体超时。
	checkTimeout = 15 * time.Second
	// downloadTimeout 是安装包下载请求的整体超时。
	downloadTimeout = 30 * time.Minute
)

// Info 描述一次更新检查的结果。
type Info struct {
	Current   string
	Latest    string
	URL       string
	Notes     string
	SHA256    string
	HasUpdate bool
}

// githubAsset 是 GitHub release 中 assets 的单项结构。
type githubAsset struct {
	Name               string `json:"name"`
	Digest             string `json:"digest"`
	SHA256             string `json:"sha256"`
	Checksum           string `json:"checksum"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// releasePayload 同时解析 GitHub release 与通用更新源两种 JSON 形态。
type releasePayload struct {
	// GitHub release 字段
	TagName    string        `json:"tag_name"`
	HTMLURL    string        `json:"html_url"`
	Body       string        `json:"body"`
	Assets     []githubAsset `json:"assets"`
	Prerelease bool          `json:"prerelease"`
	Draft      bool          `json:"draft"`

	// 通用更新源字段
	Version string `json:"version"`
	URL     string `json:"url"`
	Notes   string `json:"notes"`
	SHA256  string `json:"sha256"`
}

// Check 使用 netguard 受约束客户端检查更新。
func Check(ctx context.Context, currentVersion, sourceURL string) (Info, error) {
	return CheckWithClient(ctx, currentVersion, sourceURL, netguard.NewClient(checkTimeout, netguard.DefaultMaxRedirects))
}

// CheckWithClient 使用指定 HTTP 客户端检查更新。
// sourceURL 可以是 GitHub release API 返回的 JSON，也可以是通用更新源 JSON。
func CheckWithClient(ctx context.Context, currentVersion, sourceURL string, client *http.Client) (Info, error) {
	if strings.TrimSpace(sourceURL) == "" {
		return Info{}, errcode.Errorf(errcode.ErrUpdateSourceUrlIsEmpty)
	}
	if err := validateURL(sourceURL); err != nil {
		return Info{}, err
	}
	if client == nil {
		return Info{}, errcode.Errorf(errcode.ErrHttpClientIsNil)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return Info{}, errcode.Errorf(errcode.ErrFailedToBuildUpdateCheckRequest, err)
	}
	req.Header.Set("Accept", "application/json, application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := client.Do(req)
	if err != nil {
		return Info{}, errcode.Errorf(errcode.ErrUpdateSourceRequestFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Info{}, errcode.Errorf(errcode.ErrUpdateSourceReturnedStatus, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil {
		return Info{}, errcode.Errorf(errcode.ErrFailedToReadUpdateInfo, err)
	}
	if len(body) > maxMetadataBytes {
		return Info{}, errcode.Errorf(errcode.ErrUpdateInfoExceedsBytes, maxMetadataBytes)
	}

	var payload releasePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return Info{}, errcode.Errorf(errcode.ErrFailedToParseUpdateInfo, err)
	}

	var (
		latest string
		link   string
		notes  string
		sum    string
	)
	prerelease := false
	switch {
	case payload.TagName != "" || payload.HTMLURL != "" || len(payload.Assets) > 0:
		// GitHub release 形态
		if strings.TrimSpace(payload.TagName) == "" {
			return Info{}, errcode.Errorf(errcode.ErrGithubReleaseIsMissingTagName)
		}
		latest = strings.TrimSpace(payload.TagName)
		link = strings.TrimSpace(payload.HTMLURL)
		notes = payload.Body
		prerelease = payload.Prerelease || payload.Draft
		if asset, ok := selectGithubAsset(payload.Assets, runtime.GOOS, runtime.GOARCH); ok {
			if asset.BrowserDownloadURL != "" {
				link = strings.TrimSpace(asset.BrowserDownloadURL)
			}
		}
		sum = extractGithubSHA256(payload.Assets)
	case strings.TrimSpace(payload.Version) != "":
		// 通用更新源形态
		latest = strings.TrimSpace(payload.Version)
		link = strings.TrimSpace(payload.URL)
		notes = payload.Notes
		sum = normalizeSHA256(payload.SHA256)
	default:
		return Info{}, errcode.Errorf(errcode.ErrUnrecognizedUpdateInfoMissingTagNameOrVersion)
	}

	info := Info{
		Current: currentVersion,
		Latest:  latest,
		URL:     link,
		Notes:   notes,
		SHA256:  sum,
	}
	if currentVersion != "dev" && latest != "" && !prerelease {
		info.HasUpdate = CompareVersions(latest, currentVersion) > 0
	}
	return info, nil
}

// Download 使用 netguard 受约束客户端把安装包下载到 destPath。
func Download(ctx context.Context, url, destPath, wantSHA256 string) error {
	return DownloadWithClient(ctx, url, destPath, wantSHA256, netguard.NewClient(downloadTimeout, netguard.DefaultMaxRedirects))
}

// DownloadWithClient 使用指定 HTTP 客户端下载安装包。
// 先写入目标同目录的临时文件（0600），校验 SHA256 通过后再原子 rename 到 destPath；
// 任何失败都会删除临时文件。文件流式写入，不整体载入内存。
func DownloadWithClient(ctx context.Context, rawURL, destPath, wantSHA256 string, client *http.Client) error {
	if strings.TrimSpace(rawURL) == "" {
		return errcode.Errorf(errcode.ErrDownloadUrlIsEmpty)
	}
	if err := validateURL(rawURL); err != nil {
		return err
	}
	if strings.TrimSpace(destPath) == "" {
		return errcode.Errorf(errcode.ErrDownloadDestinationPathIsEmpty)
	}
	if client == nil {
		return errcode.Errorf(errcode.ErrHttpClientIsNil)
	}

	want := normalizeSHA256(wantSHA256)
	// 更新包必须带 SHA256 才允许下载：没有摘要就无法校验下载内容的完整性。
	if strings.TrimSpace(wantSHA256) == "" {
		return errcode.Errorf(errcode.ErrUpdateSourceMissingSha256)
	}
	// 显式传入但格式非法的摘要应尽早报错，避免下载完才发现配置错误。
	if !isSHA256Hex(want) {
		return errcode.Errorf(errcode.ErrInvalidSha256Format)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return errcode.Errorf(errcode.ErrFailedToBuildDownloadRequest, err)
	}
	req.Header.Set("Accept", "application/octet-stream, */*")
	req.Header.Set("User-Agent", userAgent)

	resp, err := client.Do(req)
	if err != nil {
		return errcode.Errorf(errcode.ErrDownloadFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errcode.Errorf(errcode.ErrDownloadReturnedStatus, resp.StatusCode)
	}

	dir := filepath.Dir(destPath)
	if err := fileutil.MkdirAll(dir); err != nil {
		return errcode.Errorf(errcode.ErrFailedToCreateDownloadDirectory, err)
	}
	tmpFile, err := os.CreateTemp(dir, "."+filepath.Base(destPath)+".tmp-*")
	if err != nil {
		return errcode.Errorf(errcode.ErrFailedToCreateDownloadTempFile, err)
	}
	tmpPath := tmpFile.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	hasher := sha256.New()
	// 多读 1 字节以判断是否超过大小上限。
	limited := io.LimitReader(resp.Body, maxDownloadBytes+1)
	written, err := io.Copy(io.MultiWriter(tmpFile, hasher), limited)
	if err != nil {
		_ = tmpFile.Close()
		return errcode.Errorf(errcode.ErrFailedToWriteDownloadedFile, err)
	}
	if written > maxDownloadBytes {
		_ = tmpFile.Close()
		return errcode.Errorf(errcode.ErrDownloadedFileExceedsBytes, maxDownloadBytes)
	}

	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(hasher.Sum(nil))), []byte(want)) != 1 {
		_ = tmpFile.Close()
		return errcode.Errorf(errcode.ErrSha256VerificationFailedExpectedGot, want, hex.EncodeToString(hasher.Sum(nil)))
	}

	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return errcode.Errorf(errcode.ErrFailedToSyncDownloadedFile, err)
	}
	if err := tmpFile.Chmod(fileutil.FilePerm); err != nil {
		_ = tmpFile.Close()
		return errcode.Errorf(errcode.ErrFailedToSetDownloadedFilePermissions, err)
	}
	if err := tmpFile.Close(); err != nil {
		return errcode.Errorf(errcode.ErrFailedToCloseDownloadedFile, err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return errcode.Errorf(errcode.ErrFailedToMoveDownloadedFile, err)
	}
	return nil
}

// CompareVersions 比较两个版本号：a 小于 b 返回 -1，相等返回 0，大于返回 1。
func CompareVersions(a, b string) int { return version.Compare(a, b) }

// assetSHA256 从单个 asset 的 sha256/checksum 字段或 digest 提取合法摘要。
func assetSHA256(asset githubAsset) string {
	for _, candidate := range []string{asset.SHA256, asset.Checksum, asset.Digest} {
		if sum := normalizeSHA256(candidate); isSHA256Hex(sum) {
			return sum
		}
	}
	return ""
}

// assetTokens 把资产名按非字母数字切分为小写词元，便于匹配平台/架构标识。
func assetTokens(name string) []string {
	return strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func containsToken(tokens []string, candidates ...string) bool {
	for _, tok := range tokens {
		for _, c := range candidates {
			if tok == c {
				return true
			}
		}
	}
	return false
}

// isMetadataAssetName 标识校验和/签名等发布旁路文件，不能被当成安装包选中。
func isMetadataAssetName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, suf := range []string{".sha256", ".sha512", ".sha1", ".md5", ".sig", ".asc", ".minisig", ".checksums", ".checksum"} {
		if strings.HasSuffix(lower, suf) {
			return true
		}
	}
	base := filepath.Base(lower)
	switch base {
	case "checksums.txt", "checksum.txt", "sha256sums.txt", "sha512sums.txt", "sha256sum", "sha512sum":
		return true
	}
	tokens := assetTokens(lower)
	return containsToken(tokens, "checksums", "checksum", "sha256sums", "sha512sums")
}

var assetArchMarkers = map[string][]string{
	"amd64":   {"amd64", "x64", "x86_64", "x86-64"},
	"arm64":   {"arm64", "aarch64", "arm64v8", "arm64e"},
	"386":     {"386", "i386", "i686", "x86", "ia32", "x86-32"},
	"arm":     {"arm", "armv6", "armv6l", "armv7", "armv7l", "armhf", "armel"},
	"riscv64": {"riscv64"},
	"ppc64le": {"ppc64le"},
	"ppc64":   {"ppc64"},
	"s390x":   {"s390x"},
	"loong64": {"loong64", "loongarch64"},
	"mips":    {"mips", "mipsel", "mipsle", "mips64", "mips64el", "mips64le"},
	"wasm":    {"wasm", "wasm32", "wasm64"},
}

var allAssetArchMarkers = func() []string {
	var out []string
	for _, markers := range assetArchMarkers {
		out = append(out, markers...)
	}
	return out
}()

// assetHasMarker 检查资产名是否声明了给定架构标记。含分隔符的标记（如
// x86_64 / x86-64）按子串匹配，因为分词会把它们拆开；其余按完整词元匹配。
func assetHasMarker(lower string, tokens []string, markers []string) bool {
	for _, m := range markers {
		if strings.ContainsAny(m, "_-") {
			if strings.Contains(lower, m) {
				return true
			}
			continue
		}
		if containsToken(tokens, m) {
			return true
		}
	}
	return false
}

// assetMatchesPlatform 判断资产名是否匹配指定平台与架构；支持 README 约定的
// desktop-agent-<ver>-<os>-<arch>.<ext>、desktop-agent-setup-...-amd64.exe 等命名。
func assetMatchesPlatform(name, goos, goarch string) bool {
	if isMetadataAssetName(name) {
		return false
	}
	lower := strings.ToLower(name)
	tokens := assetTokens(lower)

	var osMatch bool
	switch goos {
	case "windows":
		osMatch = containsToken(tokens, "windows", "win", "win32", "win64", "mingw") ||
			strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".msi")
		if containsToken(tokens, "darwin", "macos", "mac", "osx", "linux") {
			osMatch = false
		}
	case "darwin":
		osMatch = containsToken(tokens, "darwin", "macos", "mac", "osx") ||
			strings.HasSuffix(lower, ".dmg") || strings.HasSuffix(lower, ".pkg")
		if containsToken(tokens, "windows", "win", "linux") {
			osMatch = false
		}
	case "linux":
		osMatch = containsToken(tokens, "linux") ||
			strings.HasSuffix(lower, ".deb") || strings.HasSuffix(lower, ".rpm") ||
			strings.HasSuffix(lower, ".appimage")
		if containsToken(tokens, "windows", "win", "darwin", "macos", "mac", "osx") {
			osMatch = false
		}
	default:
		osMatch = containsToken(tokens, strings.ToLower(goos))
	}
	if !osMatch {
		return false
	}

	if containsToken(tokens, "universal") {
		return goarch == "amd64" || goarch == "arm64"
	}
	if strings.Contains(lower, "x86_64") || strings.Contains(lower, "x86-64") {
		return goarch == "amd64"
	}
	if markers, ok := assetArchMarkers[goarch]; ok && assetHasMarker(lower, tokens, markers) {
		return true
	}
	// 声明了其它架构则拒绝；未声明架构的通用资产（如单平台 zip）匹配。
	if assetHasMarker(lower, tokens, allAssetArchMarkers) {
		return false
	}
	return len(tokens) > 0
}

// selectGithubAsset 按平台与架构选择最匹配的 release 资产。
func selectGithubAsset(assets []githubAsset, goos, goarch string) (githubAsset, bool) {
	for _, asset := range assets {
		if assetMatchesPlatform(asset.Name, goos, goarch) {
			return asset, true
		}
	}
	return githubAsset{}, false
}

// extractGithubSHA256 从 GitHub assets 中提取当前平台/架构匹配资产的摘要，
// 避免多平台发布时错误校验其它平台安装包；无匹配资产时返回空串。
func extractGithubSHA256(assets []githubAsset) string {
	return extractGithubSHA256For(assets, runtime.GOOS, runtime.GOARCH)
}

func extractGithubSHA256For(assets []githubAsset, goos, goarch string) string {
	for _, asset := range assets {
		if !assetMatchesPlatform(asset.Name, goos, goarch) {
			continue
		}
		if sum := assetSHA256(asset); sum != "" {
			return sum
		}
	}
	return ""
}

// normalizeSHA256 去除空白与可选 "sha256:" 前缀并转小写。
func normalizeSHA256(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	v = strings.TrimPrefix(v, "sha256:")
	return strings.TrimSpace(v)
}

// isSHA256Hex 判断是否为 64 位十六进制字符串。
func isSHA256Hex(v string) bool {
	if len(v) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

// validateURL 在发请求前做 netguard 的 URL 语法校验。
func validateURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return errcode.Errorf(errcode.ErrInvalidUpdateUrl, err)
	}
	return netguard.ValidateURL(u)
}
