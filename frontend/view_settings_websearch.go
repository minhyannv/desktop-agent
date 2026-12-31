package frontend

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/oneo-me/onevra/source/components"

	"desktop-agent/backend"
)

// webSearchPanel 渲染联网搜索面板：后端选择、当前后端所需的 API Key、
// 结果数与保存回执。只展示所选后端的配置：DuckDuckGo 无 Key 输入，
// Brave / Tavily 只显示各自的 Key。保存后立即生效，无需重启
// （web_search 工具每次执行时实时读取配置）。
func (a *chatApp) webSearchPanel(c *ui.Context) {
	t := c.Theme()
	draft := &a.settings.webSearchDraft
	settingsCard(c, func() {
		components.Text(c, trText("联网搜索")).FontSize(fontBody).Bold()
		components.Text(c, trText("web_search 使用的搜索后端，保存后立即生效。")).
			FontSize(fontCaption).TextColor(t.TextMuted)

		ui.Row(c).FillWidth().Wrap().Gap(sectionGap).AlignItems(ui.Center).Children(func() {
			components.Text(c, trText("后端")).FontSize(fontSmall).TextColor(t.TextMuted).Width(110)
			components.NativeSelect(c, &draft.Provider, []components.NativeSelectOption[string]{
				{Value: "duckduckgo", Label: trText("DuckDuckGo（无需 Key）")},
				{Value: "brave", Label: "Brave"},
				{Value: "tavily", Label: "Tavily"},
			}).Trigger.Label(trText("搜索后端"))
		})
		// 只渲染当前后端需要的 Key；切回其它后端时草稿里的旧 Key 仍保留。
		switch draft.Provider {
		case "brave":
			settingsField(c, "Brave Key", &draft.BraveAPIKey,
				trText("当前：")+maskKey(draft.BraveAPIKey), true,
				trText("Brave Search 的 X-Subscription-Token"))
		case "tavily":
			settingsField(c, "Tavily Key", &draft.TavilyAPIKey,
				trText("当前：")+maskKey(draft.TavilyAPIKey), true,
				trText("Tavily 的 API Key"))
		default:
			components.Text(c, trText("DuckDuckGo 无需 API Key。")).
				FontSize(fontCaption).TextColor(t.TextMuted)
		}
		settingsField(c, trText("结果数"), &a.settings.webSearchResultsDraft,
			fmt.Sprintf(trText("默认 %d，范围 1-%d"), backend.DefaultWebSearchResults, backend.MaxWebSearchResults), false,
			fmt.Sprintf(trText("单次返回的结果条数（上限 %d）"), backend.MaxWebSearchResults))
		settingsActionRow(c, a.settings.wsStatus, a.settings.wsStatusOK, func() {
			if btn := components.Button(c, trText("保存"), components.ButtonPrimary); btn.Clicked() {
				a.saveWebSearch()
			}
		})
	})
}

// webSearchResults 校验结果数草稿：空 = 默认 5，非数字或不在 1-10 就地报错，
// 避免后端 normalizeWebSearch 静默钳制后用户以为原值已保存。
func (a *chatApp) webSearchResults() (int, error) {
	s := strings.TrimSpace(a.settings.webSearchResultsDraft)
	if s == "" {
		return backend.DefaultWebSearchResults, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > backend.MaxWebSearchResults {
		return 0, fmt.Errorf(trText("结果数必须是 1-%d 的数字，当前为 %q"), backend.MaxWebSearchResults, a.settings.webSearchResultsDraft)
	}
	return n, nil
}

// saveWebSearch 校验并保存联网搜索配置，回读比对给出成功/失败回执。
// 选择 Brave/Tavily 但未填 Key 时允许保存（后端工具缺 Key 时才报错），仅追加提示。
func (a *chatApp) saveWebSearch() {
	a.settings.cfg = nil // 保存必然改配置：快照缓存失效
	results, err := a.webSearchResults()
	if err != nil {
		setStatus(&a.settings.wsStatus, &a.settings.wsStatusOK, trText("保存失败：")+trErr(err), false)
		return
	}
	cfg := a.settings.webSearchDraft
	cfg.BraveAPIKey = strings.TrimSpace(cfg.BraveAPIKey)   // 与后端 normalize 对齐，避免回读比对误判
	cfg.TavilyAPIKey = strings.TrimSpace(cfg.TavilyAPIKey) // 同上
	cfg.MaxResults = results
	if err := a.backend.SetWebSearch(cfg); err != nil {
		setStatus(&a.settings.wsStatus, &a.settings.wsStatusOK, trText("保存失败：")+trErr(err)+trText("（本进程内已生效，重启会丢失）"), false)
		return
	}
	// backend.WebSearchConfig 全字段可比较：整结构比对，新增字段不会漏比较。
	if after := a.backend.Config().WebSearch; after != cfg {
		setStatus(&a.settings.wsStatus, &a.settings.wsStatusOK, trText("保存未生效：请检查配置文件是否可写"), false)
		return
	}
	msg := trText("已保存联网搜索配置（下一次搜索生效）")
	if !webSearchKeyPresent(cfg) {
		msg += trText("；当前后端未填对应 API Key，搜索时会报错")
	}
	setStatus(&a.settings.wsStatus, &a.settings.wsStatusOK, msg, true)
	a.refreshCfgPanel("webSearch")
}

// webSearchKeyPresent 判断当前后端所需的 API Key 是否已填写：
// DuckDuckGo 无需 Key，Brave/Tavily 各自检查对应字段。
func webSearchKeyPresent(c backend.WebSearchConfig) bool {
	switch c.Provider {
	case "brave":
		return strings.TrimSpace(c.BraveAPIKey) != ""
	case "tavily":
		return strings.TrimSpace(c.TavilyAPIKey) != ""
	default:
		return true
	}
}
