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
		Prompt: "Please fix the needle bug",
		Final:  "Fixed the Needle in parser",
		Steps:  []TurnStep{{Action: "edit_file", Detail: "parser.go", Output: "needle replaced", Status: "completed"}},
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
