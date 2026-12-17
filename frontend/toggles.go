package frontend

import "desktop-agent/backend"

// ptrBoolMap 把 *bool 映射解引用为值映射。
func ptrBoolMap(m map[string]*bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		if v != nil {
			out[k] = *v
		}
	}
	return out
}

// buildMCPToggles 从 MCP 服务器快照构建服务器级与逐工具开关图。
// applyStateSnapshots（快照变化重建）是唯一调用方：两份图的构建规则只此一处。
func buildMCPToggles(servers []backend.MCPServerStatus) (on, toolOn map[string]*bool) {
	on = make(map[string]*bool, len(servers))
	toolOn = make(map[string]*bool)
	for _, s := range servers {
		v := s.Enabled
		on[s.Name] = &v
		for _, tool := range s.ToolNames {
			tv := !s.ToolDis[tool]
			toolOn[s.Name+"|"+tool] = &tv
		}
	}
	return on, toolOn
}
