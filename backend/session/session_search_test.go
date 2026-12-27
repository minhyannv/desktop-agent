package session

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
)

func TestSearchFindsTitleTurnAndToolContent(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(filepath.Join(dir, ".sessions"))
	id := "s-search"
	turns := []TurnSummary{{
		Items: []TurnItem{
			{Kind: TurnItemKindUser, Text: "Please fix the needle bug"},
			{Kind: TurnItemKindTool, Step: &TurnStep{Action: "edit_file", Detail: "parser.go", Output: "needle replaced", Status: "completed"}},
		},
		Final: "Fixed the Needle in parser",
	}}
	if err := st.Save(id, []openai.ChatCompletionMessageParamUnion{openai.UserMessage("Please fix the needle bug")}, turns); err != nil {
		t.Fatal(err)
	}
	st.UpdateIndex(id, "Needle investigation")

	hits := st.Search("needle", 50)
	if len(hits) < 3 {
		t.Fatalf("expected title + turn + tool hits, got %+v", hits)
	}
	fields := map[string]bool{}
	for _, h := range hits {
		if h.SessionID != id || !strings.Contains(strings.ToLower(h.Snippet), "needle") {
			t.Errorf("unexpected hit: %+v", h)
		}
		fields[h.Field] = true
	}
	if !fields["title"] || !fields["prompt"] || !fields["final"] || !fields["tool"] {
		t.Errorf("missing expected fields: %v", fields)
	}
	if got := st.Search("   ", 50); len(got) != 0 {
		t.Errorf("blank query should return empty, got %+v", got)
	}
	if got := st.Search("zzz-no-match", 50); len(got) != 0 {
		t.Errorf("no match should return empty, got %+v", got)
	}
}

func TestSearchSnippetUnicodeCaseFold(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(filepath.Join(dir, ".sessions"))
	id := "s-unicode"
	text := "前缀 İstanbul 和 Σίσυφος 后缀"
	if err := st.Save(id, []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}, []TurnSummary{{Items: []TurnItem{{Kind: TurnItemKindUser, Text: text}}, Result: "done"}}); err != nil {
		t.Fatal(err)
	}
	st.UpdateIndex(id, "title")
	for _, q := range []string{"istanbul", "σίσυφος"} {
		hits := st.Search(q, 10)
		found := false
		for _, h := range hits {
			if h.SessionID == id && h.Field == "prompt" {
				found = true
				if strings.ContainsRune(h.Snippet, '\uFFFD') {
					t.Errorf("snippet 含无效替换字符: %q", h.Snippet)
				}
				if !strings.Contains(h.Snippet, "前缀") {
					t.Errorf("snippet 原文偏移错误: %q", h.Snippet)
				}
			}
		}
		if !found {
			t.Errorf("query %q 未命中: %+v", q, hits)
		}
	}
}
