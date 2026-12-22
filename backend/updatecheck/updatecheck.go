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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/netguard"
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
	Name     string `json:"name"`
	Digest   string `json:"digest"`
	SHA256   string `json:"sha256"`
	Checksum string `json:"checksum"`
}

// releasePayload 同时解析 GitHub release 与通用更新源两种 JSON 形态。
type releasePayload struct {
	// GitHub release 字段
	TagName string        `json:"tag_name"`
	HTMLURL string        `json:"html_url"`
	Body    string        `json:"body"`
	Assets  []githubAsset `json:"assets"`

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
		return Info{}, fmt.Errorf("更新源地址为空")
	}
	if err := validateURL(sourceURL); err != nil {
		return Info{}, err
	}
	if client == nil {
		return Info{}, fmt.Errorf("HTTP 客户端为空")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return Info{}, fmt.Errorf("构造更新检查请求失败: %w", err)
	}
	req.Header.Set("Accept", "application/json, application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := client.Do(req)
	if err != nil {
		return Info{}, fmt.Errorf("请求更新源失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Info{}, fmt.Errorf("更新源返回状态码 %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil {
		return Info{}, fmt.Errorf("读取更新信息失败: %w", err)
	}
	if len(body) > maxMetadataBytes {
		return Info{}, fmt.Errorf("更新信息超过 %d 字节上限", maxMetadataBytes)
	}

	var payload releasePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return Info{}, fmt.Errorf("解析更新信息失败: %w", err)
	}

	var (
		latest string
		link   string
		notes  string
		sum    string
	)
	switch {
	case payload.TagName != "" || payload.HTMLURL != "" || len(payload.Assets) > 0:
		// GitHub release 形态
		if strings.TrimSpace(payload.TagName) == "" {
			return Info{}, fmt.Errorf("GitHub release 缺少 tag_name")
		}
		latest = strings.TrimSpace(payload.TagName)
		link = strings.TrimSpace(payload.HTMLURL)
		notes = payload.Body
		sum = extractGithubSHA256(payload.Assets)
	case strings.TrimSpace(payload.Version) != "":
		// 通用更新源形态
		latest = strings.TrimSpace(payload.Version)
		link = strings.TrimSpace(payload.URL)
		notes = payload.Notes
		sum = normalizeSHA256(payload.SHA256)
	default:
		return Info{}, fmt.Errorf("无法识别的更新信息格式：缺少 tag_name 或 version")
	}

	info := Info{
		Current: currentVersion,
		Latest:  latest,
		URL:     link,
		Notes:   notes,
		SHA256:  sum,
	}
	if currentVersion != "dev" && latest != "" {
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
		return fmt.Errorf("下载地址为空")
	}
	if err := validateURL(rawURL); err != nil {
		return err
	}
	if strings.TrimSpace(destPath) == "" {
		return fmt.Errorf("下载目标路径为空")
	}
	if client == nil {
		return fmt.Errorf("HTTP 客户端为空")
	}

	want := normalizeSHA256(wantSHA256)
	// 显式传入但格式非法的摘要应尽早报错，避免下载完才发现配置错误。
	if strings.TrimSpace(wantSHA256) != "" && !isSHA256Hex(want) {
		return fmt.Errorf("期望的 SHA256 格式非法")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Errorf("构造下载请求失败: %w", err)
	}
	req.Header.Set("Accept", "application/octet-stream, */*")
	req.Header.Set("User-Agent", userAgent)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("下载返回状态码 %d", resp.StatusCode)
	}

	dir := filepath.Dir(destPath)
	if err := fileutil.MkdirAll(dir); err != nil {
		return fmt.Errorf("创建下载目录失败: %w", err)
	}
	tmpFile, err := os.CreateTemp(dir, "."+filepath.Base(destPath)+".tmp-*")
	if err != nil {
		return fmt.Errorf("创建下载临时文件失败: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	hasher := sha256.New()
	// 多读 1 字节以判断是否超过大小上限。
	limited := io.LimitReader(resp.Body, maxDownloadBytes+1)
	written, err := io.Copy(io.MultiWriter(tmpFile, hasher), limited)
	if err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("写入下载文件失败: %w", err)
	}
	if written > maxDownloadBytes {
		_ = tmpFile.Close()
		return fmt.Errorf("下载文件超过 %d 字节上限", maxDownloadBytes)
	}

	if want != "" {
		got := hex.EncodeToString(hasher.Sum(nil))
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			_ = tmpFile.Close()
			return fmt.Errorf("SHA256 校验失败：期望 %s，实际 %s", want, got)
		}
	}

	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("同步下载文件失败: %w", err)
	}
	if err := tmpFile.Chmod(fileutil.FilePerm); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("设置下载文件权限失败: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("关闭下载文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("移动下载文件失败: %w", err)
	}
	return nil
}

// CompareVersions 比较两个版本号：a 小于 b 返回 -1，相等返回 0，大于返回 1。
// 会忽略前缀 v/V 与空白，按 "." 切分并逐段做数值比较；缺失段按 0 处理，
// 段内非数字后缀（如 1.2.3-beta 的 -beta）忽略。
func CompareVersions(a, b string) int {
	as := splitVersion(a)
	bs := splitVersion(b)
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		av, bv := "0", "0"
		if i < len(as) {
			av = as[i]
		}
		if i < len(bs) {
			bv = bs[i]
		}
		if cmp := compareNumeric(av, bv); cmp != 0 {
			return cmp
		}
	}
	return 0
}

// splitVersion 去掉版本号前缀并切分为数值段字符串（已去前导零）。
func splitVersion(v string) []string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if v == "" {
		return nil
	}
	raw := strings.Split(v, ".")
	parts := make([]string, 0, len(raw))
	for _, seg := range raw {
		parts = append(parts, numericPrefix(seg))
	}
	return parts
}

// numericPrefix 提取段首连续数字并去掉多余前导零；无数字时返回 "0"。
func numericPrefix(seg string) string {
	end := 0
	for end < len(seg) && seg[end] >= '0' && seg[end] <= '9' {
		end++
	}
	if end == 0 {
		return "0"
	}
	digits := strings.TrimLeft(seg[:end], "0")
	if digits == "" {
		return "0"
	}
	return digits
}

// compareNumeric 比较两个非负十进制整数字符串，不受整数宽度限制。
func compareNumeric(a, b string) int {
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// extractGithubSHA256 从 GitHub assets 中尽力提取校验和。
// 支持 assets[] 内的 sha256 / checksum 字段以及 digest 的 "sha256:<hex>" 形式。
func extractGithubSHA256(assets []githubAsset) string {
	for _, asset := range assets {
		for _, candidate := range []string{asset.SHA256, asset.Checksum} {
			if sum := normalizeSHA256(candidate); isSHA256Hex(sum) {
				return sum
			}
		}
		if sum := normalizeSHA256(asset.Digest); isSHA256Hex(sum) {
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
		return fmt.Errorf("更新地址非法: %w", err)
	}
	return netguard.ValidateURL(u)
}
