package frontend

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// goStringLiterals 返回 Go 源码中所有字符串字面量的值（自动跳过行注释、块注释与字符字面量）。
// 用于校验「界面中文文案 → 英文词典」覆盖完整，避免新增文案漏译后静默回退中文。
func goStringLiterals(src string) []string {
	var out []string
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
				i += j
			} else {
				i = len(src)
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			if j := strings.Index(src[i+2:], "*/"); j >= 0 {
				i += j + 4
			} else {
				i = len(src)
			}
		case c == '"':
			j := i + 1
			for j < len(src) {
				if src[j] == '\\' {
					j += 2
					continue
				}
				if src[j] == '"' {
					break
				}
				j++
			}
			if j < len(src) {
				if v, err := strconv.Unquote(src[i : j+1]); err == nil {
					out = append(out, v)
				}
				i = j + 1
			} else {
				i = len(src)
			}
		case c == '`':
			j := strings.IndexByte(src[i+1:], '`')
			if j < 0 {
				out = append(out, src[i+1:])
				i = len(src)
			} else {
				out = append(out, src[i+1:i+1+j])
				i = i + 1 + j + 1
			}
		case c == '\'':
			j := i + 1
			for j < len(src) {
				if src[j] == '\\' {
					j += 2
					continue
				}
				if src[j] == '\'' {
					break
				}
				j++
			}
			i = j + 1
		default:
			i++
		}
	}
	return out
}

func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// frontendStringLiterals 收集非测试前端源码里所有字符串字面量及其出现位置。
func frontendStringLiterals(t *testing.T) map[string][]string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("列举前端源码失败: %v", err)
	}
	out := map[string][]string{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "i18n.go" || name == "i18n_en.go" ||
			name == "i18n_errors.go" || name == "i18n_errors_en.go" {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", name, err)
		}
		for _, lit := range goStringLiterals(string(raw)) {
			out[lit] = append(out[lit], name)
		}
	}
	return out
}

// 英文词典必须覆盖前端全部界面中文文案，且不得残留源码中已不存在的过期词条；
// 新增中文文案时请同步把英文译法写进 i18n_en.go。
func TestI18NDictionaryCoversFrontendLiterals(t *testing.T) {
	lits := frontendStringLiterals(t)
	var missing []string
	for lit, files := range lits {
		if !hasCJK(lit) {
			continue
		}
		en, ok := i18nEN[lit]
		if !ok || strings.TrimSpace(en) == "" {
			missing = append(missing, fmt.Sprintf("%q (%s)", lit, files[0]))
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("以下界面中文文案缺少英文翻译（%d 条）：\n%s", len(missing), strings.Join(missing, "\n"))
	}
	var stale []string
	for key := range i18nEN {
		if _, ok := lits[key]; !ok {
			stale = append(stale, key)
		}
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		t.Fatalf("i18nEN 存在源码中已不存在的过期词条（%d 条）：\n%s", len(stale), strings.Join(stale, "\n"))
	}
}

// 语言下拉：选择后立即切换界面语言并落盘，基线同步且不参与未保存脏拦截；写盘失败回滚语言与草稿。
func TestLanguagePreferenceInstantChange(t *testing.T) {
	t.Cleanup(func() { setUILang("zh") })
	setUILang("zh")
	app, fake := newTestApp("settings")
	app.openSettings()
	_ = renderChatView(app, 1000, 760)
	if app.settings.languageDraft != "zh" {
		t.Fatalf("默认界面语言草稿 = %q, want zh", app.settings.languageDraft)
	}
	app.settings.languageDraft = "en"
	app.applyLanguageChange()
	if !app.settings.uiStatusOK || app.settings.baseline.language != "en" {
		t.Fatalf("语言应即时应用并更新基线: status=%q ok=%v baseline=%q", app.settings.uiStatus, app.settings.uiStatusOK, app.settings.baseline.language)
	}
	if len(fake.languageSet) != 1 || fake.languageSet[0] != "en" || fake.cfg.Language != "en" {
		t.Fatalf("语言未落盘: calls=%v cfg=%q", fake.languageSet, fake.cfg.Language)
	}
	if currentUILang() != "en" {
		t.Fatalf("当前界面语言 = %q, want en", currentUILang())
	}
	if app.settingsDirty() {
		t.Error("已自动落盘的语言不应参与未保存脏拦截")
	}

	// 写盘失败：回滚当前界面语言与草稿，基线保持原值。
	fake.cfgReadOnly = true
	app.settings.languageDraft = "zh"
	app.applyLanguageChange()
	if app.settings.uiStatusOK {
		t.Fatal("写盘失败应报失败")
	}
	if currentUILang() != "en" || app.settings.languageDraft != "en" || app.settings.baseline.language != "en" {
		t.Fatalf("失败后应回滚语言: uiLang=%q draft=%q baseline=%q", currentUILang(), app.settings.languageDraft, app.settings.baseline.language)
	}
}

// 配置中的 Language 经 syncConfigNow 应用到界面（备份导入/配置同步后保持一致）。
func TestSyncConfigNowAppliesLanguageFromConfig(t *testing.T) {
	t.Cleanup(func() { setUILang("zh") })
	setUILang("zh")
	app, fake := newTestApp("chat")
	fake.cfg.Language = "en"
	app.syncConfigNow()
	if currentUILang() != "en" {
		t.Fatalf("同步配置后界面语言 = %q, want en", currentUILang())
	}
	fake.cfg.Language = ""
	app.syncConfigNow()
	if currentUILang() != "zh" {
		t.Fatalf("空语言应归一为 zh，got %q", currentUILang())
	}
}

// 英文模式下设置弹窗（界面与偏好）展示英文标签与语言下拉，中文原文不再出现。
func TestSettingsRendersEnglishWhenLanguageEnabled(t *testing.T) {
	t.Cleanup(func() { setUILang("zh") })
	app, _ := newTestApp("settings")
	setUILang("en")
	app.settings.tab = 3
	app.openSettings()
	tt := renderChatView(app, 1000, 760)
	expectLabel(t, tt, "Appearance & Preferences", true)
	expectLabel(t, tt, "Appearance", true)
	expectLabel(t, tt, "Theme", true)
	expectLabel(t, tt, "Language", true)
	expectLabel(t, tt, "界面与偏好", false)
	expectLabel(t, tt, "语言", false)
	expectLabel(t, tt, "主题", false)
}
