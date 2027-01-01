package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"desktop-agent/backend/agent"
	"desktop-agent/backend/errcode"
	"desktop-agent/backend/textutil"
)

func modelBaseURL(entry ModelEntry) string {
	base := strings.TrimSpace(entry.BaseURL)
	if base != "" {
		return base
	}
	switch strings.ToLower(strings.TrimSpace(entry.APIKind)) {
	case "anthropic":
		return "https://api.anthropic.com/v1"
	default:
		return "https://api.openai.com/v1"
	}
}

func modelProbeEndpoint(entry ModelEntry, path string) string {
	base := strings.TrimRight(modelBaseURL(entry), "/")
	path = strings.TrimLeft(path, "/")
	if strings.EqualFold(strings.TrimSpace(entry.APIKind), "azure") &&
		!strings.Contains(base, "/deployments/") {
		if path == "models" {
			// Azure OpenAI 的模型列表端点在 /openai/models 下；聊天探测仍走
			// /openai/deployments/<model>/chat/completions。
			if !strings.HasSuffix(strings.ToLower(base), "/openai") {
				base += "/openai"
			}
		} else {
			base += "/openai/deployments/" + url.PathEscape(entry.RequestModel())
		}
	}
	return base + "/" + path
}

func applyProbeHeaders(req *http.Request, entry ModelEntry) {
	kind := strings.ToLower(strings.TrimSpace(entry.APIKind))
	if kind == "anthropic" {
		req.Header.Set("x-api-key", entry.APIKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else if kind == "azure" {
		req.Header.Set("api-key", entry.APIKey)
		if req.URL.Query().Get("api-version") == "" {
			q := req.URL.Query()
			ver := strings.TrimSpace(entry.APIVersion)
			if ver == "" {
				ver = "2024-06-01"
			}
			q.Set("api-version", ver)
			req.URL.RawQuery = q.Encode()
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+entry.APIKey)
	}
	for k, v := range entry.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
}

func probeHTTPClient(entry ModelEntry) *http.Client {
	hc := agent.NewModelHTTPClient(entry)
	if hc.Timeout == 0 {
		hc.Timeout = 20 * time.Second
	}
	return hc
}

// probeModel 测试模型连通性：优先 GET /models，不支持时回退最小生成请求。
func probeModel(ctx context.Context, entry ModelEntry) error {
	if strings.TrimSpace(entry.Name) == "" {
		return errcode.Errorf(errcode.ErrModelNameIsRequired)
	}
	if strings.TrimSpace(entry.APIKey) == "" {
		return errcode.Errorf(errcode.ErrModelIsMissingAnApiKey3)
	}
	if strings.TrimSpace(entry.ModelID) == "" {
		entry.ModelID = entry.Name
	}
	hc := probeHTTPClient(entry)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelProbeEndpoint(entry, "models"), nil)
	if err != nil {
		return err
	}
	applyProbeHeaders(req, entry)
	resp, err := hc.Do(req)
	if err == nil {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		// /models 不被支持时回退最小请求。
		if resp.StatusCode != 404 && resp.StatusCode != 405 && resp.StatusCode != 501 {
			return fmt.Errorf("HTTP %d：%s", resp.StatusCode, textutil.TruncateStr(strings.TrimSpace(string(body)), 300))
		}
	} else if ctx.Err() != nil {
		return ctx.Err()
	}

	kind := strings.ToLower(strings.TrimSpace(entry.APIKind))
	var path string
	var payload map[string]any
	switch kind {
	case "anthropic":
		path = "messages"
		payload = map[string]any{
			"model": entry.RequestModel(), "max_tokens": 1,
			"messages": []any{map[string]any{"role": "user", "content": "ping"}},
		}
	case "responses":
		path = "responses"
		payload = map[string]any{"model": entry.RequestModel(), "input": "ping", "max_output_tokens": 1}
	default:
		path = "chat/completions"
		payload = map[string]any{
			"model": entry.RequestModel(), "max_tokens": 1,
			"messages": []any{map[string]any{"role": "user", "content": "ping"}},
		}
	}
	data, _ := json.Marshal(payload)
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, modelProbeEndpoint(entry, path), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	applyProbeHeaders(req, entry)
	resp, err = hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d：%s", resp.StatusCode, textutil.TruncateStr(strings.TrimSpace(string(body)), 300))
	}
	return nil
}

// fetchModelList 从 /models 拉取模型 ID 列表（去重排序）。
func fetchModelList(ctx context.Context, entry ModelEntry) ([]string, error) {
	if strings.TrimSpace(entry.APIKey) == "" {
		return nil, errcode.Errorf(errcode.ErrModelIsMissingAnApiKey3)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelProbeEndpoint(entry, "models"), nil)
	if err != nil {
		return nil, err
	}
	applyProbeHeaders(req, entry)
	resp, err := probeHTTPClient(entry).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d：%s", resp.StatusCode, textutil.TruncateStr(strings.TrimSpace(string(body)), 300))
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			Name string `json:"name"`
			ID   string `json:"id"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, errcode.Errorf(errcode.ErrFailedToParseModelList, err)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(parsed.Data)+len(parsed.Models))
	for _, m := range parsed.Data {
		id := strings.TrimSpace(m.ID)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, m := range parsed.Models {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			id = strings.TrimSpace(m.Name)
		}
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	if len(out) > 500 {
		out = out[:500]
	}
	return out, nil
}
