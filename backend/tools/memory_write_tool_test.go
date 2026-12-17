package tools

import (
	"errors"
	"strings"
	"testing"
)

// fakeMemoryWriter 记录工具提交给记忆端口的参数，不触碰真实文件系统。
type fakeMemoryWriter struct {
	saveTitle string
	saveBody  string
	saveCalls int

	deleteID    string
	deleteCalls int

	saveErr   error
	deleteErr error
}

func (f *fakeMemoryWriter) SaveMemory(title, body string) error {
	f.saveCalls++
	f.saveTitle, f.saveBody = title, body
	return f.saveErr
}

func (f *fakeMemoryWriter) DeleteMemory(title string) error {
	f.deleteCalls++
	f.deleteID = title
	return f.deleteErr
}

func TestMemoryWriteToolNameAndDescription(t *testing.T) {
	tool := NewMemoryWriteTool(&fakeMemoryWriter{})
	if tool.Name() != "memory_write" {
		t.Fatalf("工具名不符: %q", tool.Name())
	}
	for _, want := range []string{"remember", "Reuse the SAME title", "durable fact"} {
		if !strings.Contains(tool.Description(), want) {
			t.Errorf("描述缺少 %q，模型容易用错覆盖/纠正语义", want)
		}
	}
}

func TestMemoryWriteUpsert(t *testing.T) {
	mem := &fakeMemoryWriter{}
	tool := NewMemoryWriteTool(mem)
	out, st := tool.Execute(jsonToolArgs(t, map[string]any{
		"action": "upsert",
		"title":  "用户偏好：缩进用空格",
		"body":   "用户明确要求所有 Go 文件用空格缩进，不使用 tab。",
	}))
	if st != ToolStatusSuccess {
		t.Fatalf("upsert 应成功, status=%s out=%q", st, out)
	}
	if mem.saveCalls != 1 || mem.deleteCalls != 0 {
		t.Fatalf("upsert 不应触发删除: save=%d delete=%d", mem.saveCalls, mem.deleteCalls)
	}
	if mem.saveTitle != "用户偏好：缩进用空格" || mem.saveBody == "" {
		t.Errorf("写入参数不符: %+v", mem)
	}
	if !strings.Contains(out, "用户偏好：缩进用空格") {
		t.Errorf("返回值应回显标题，便于模型后续按标题 delete: %q", out)
	}
}

// action 必填：漏传一律报错，不做隐式默认，防止模型漏参时悄悄写入。
func TestMemoryWriteRejectsMissingAction(t *testing.T) {
	mem := &fakeMemoryWriter{}
	_, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{
		"title": "数据库约束",
		"body":  "生产库只允许迁移脚本变更。",
	}))
	if st != ToolStatusError || mem.saveCalls != 0 || mem.deleteCalls != 0 {
		t.Fatal("缺 action 应报错且不产生任何写入")
	}
}

func TestMemoryWriteUpsertRejectsIncompleteParams(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
	}{
		{"缺 title", map[string]any{"action": "upsert", "body": "b"}},
		{"缺 body", map[string]any{"action": "upsert", "title": "t"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mem := &fakeMemoryWriter{}
			_, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, tc.args))
			if st != ToolStatusError {
				t.Fatalf("%s 应返回 error", tc.name)
			}
			if mem.saveCalls != 0 {
				t.Fatal("参数不完整时不应写入")
			}
		})
	}
}

func TestMemoryWriteDeleteByTitle(t *testing.T) {
	mem := &fakeMemoryWriter{}
	out, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{
		"action": "delete",
		"title":  "User Preference Indentation",
	}))
	if st != ToolStatusSuccess || mem.deleteCalls != 1 || mem.saveCalls != 0 {
		t.Fatalf("delete 应只调用 DeleteMemory, status=%s out=%q", st, out)
	}
	// 标题即标识：工具原样传递标题，存储主键如何推导是 memory 包的内部细节。
	if mem.deleteID != "User Preference Indentation" {
		t.Errorf("应按原始标题定位, got %q", mem.deleteID)
	}
}

// 标题不存在时删除必须报错：模型写错标题时若被告知成功，
// 用户要求遗忘的内容会继续留存。
func TestMemoryWriteDeletePropagatesNotFound(t *testing.T) {
	mem := &fakeMemoryWriter{deleteErr: errors.New("memory not found: \"旧偏好\"")}
	out, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{
		"action": "delete",
		"title":  "旧偏好",
	}))
	if st != ToolStatusError || !strings.Contains(out, "not found") {
		t.Fatalf("删除不存在的记忆应返回 error, status=%s out=%q", st, out)
	}
}

func TestMemoryWriteDeleteRequiresTarget(t *testing.T) {
	mem := &fakeMemoryWriter{}
	_, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{"action": "delete"}))
	if st != ToolStatusError || mem.deleteCalls != 0 {
		t.Fatal("缺 title 时应拒绝删除")
	}
}

func TestMemoryWriteUnknownAction(t *testing.T) {
	mem := &fakeMemoryWriter{}
	_, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{
		"action": "launch-missiles", "title": "t",
	}))
	if st != ToolStatusError || mem.saveCalls != 0 || mem.deleteCalls != 0 {
		t.Fatal("未知 action 应拒绝且不产生任何写入")
	}
}

// 工具层契约：title/body 原样透传给 MemoryWriter，不做任何脱敏。
// 凭据遮蔽由 memory 包 SaveMemory 单点负责（见 memory 包 TestSaveMemoryRedactsSecrets）。
func TestMemoryWritePassesSecretsThrough(t *testing.T) {
	mem := &fakeMemoryWriter{}
	const wantTitle = "配置说明 token=ghp_abcdefghijklmnop"
	const wantBody = "用户贴过 sk-abcdef123456 与 Bearer abcdef1234567890，缩进仍用空格。"
	_, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{
		"action": "upsert",
		"title":  wantTitle,
		"body":   wantBody,
	}))
	if st != ToolStatusSuccess {
		t.Fatalf("upsert 应成功, status=%s", st)
	}
	if mem.saveTitle != wantTitle {
		t.Errorf("saveTitle = %q, 应原样透传（遮蔽职责在 memory 层）", mem.saveTitle)
	}
	if mem.saveBody != wantBody {
		t.Errorf("saveBody = %q, 应原样透传（遮蔽职责在 memory 层）", mem.saveBody)
	}
}

func TestMemoryWritePropagatesErrors(t *testing.T) {
	t.Run("save", func(t *testing.T) {
		mem := &fakeMemoryWriter{saveErr: errors.New("disk full")}
		_, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{
			"action": "upsert", "title": "t", "body": "b",
		}))
		if st != ToolStatusError {
			t.Fatal("写入失败应回传 error 供模型重试")
		}
	})
	t.Run("delete", func(t *testing.T) {
		mem := &fakeMemoryWriter{deleteErr: errors.New("not found")}
		_, st := NewMemoryWriteTool(mem).Execute(jsonToolArgs(t, map[string]any{
			"action": "delete", "title": "t",
		}))
		if st != ToolStatusError {
			t.Fatal("删除失败应回传 error 供模型重试")
		}
	})
	t.Run("nil writer", func(t *testing.T) {
		_, st := NewMemoryWriteTool(nil).Execute(`{"action":"upsert","title":"t","body":"b"}`)
		if st != ToolStatusError {
			t.Fatal("记忆系统不可用时不应 panic，应返回 error")
		}
	})
}

func TestMemoryWriteRejectsMalformedJSON(t *testing.T) {
	mem := &fakeMemoryWriter{}
	_, st := NewMemoryWriteTool(mem).Execute(`{not json`)
	if st != ToolStatusError || mem.saveCalls != 0 {
		t.Fatal("非法 JSON 应返回 error 且不写入")
	}
}
