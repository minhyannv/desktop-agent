package tools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// fakeMemoryWriter 记录工具提交给记忆端口的参数，不触碰真实文件系统。
type fakeMemoryWriter struct {
	saveFilename string
	saveName     string
	saveTitle    string
	saveBody     string
	saveCalls    int

	deleteFilename string
	deleteCalls    int

	saveErr   error
	deleteErr error
}

func (f *fakeMemoryWriter) SaveMemory(filename, name, title, body string) (string, error) {
	f.saveCalls++
	f.saveFilename, f.saveName, f.saveTitle, f.saveBody = filename, name, title, body
	if f.saveErr != nil {
		return "", f.saveErr
	}
	return "user-preference-indentation.md", nil
}

func (f *fakeMemoryWriter) DeleteMemory(filename string) error {
	f.deleteCalls++
	f.deleteFilename = filename
	return f.deleteErr
}

func memoryArgs(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMemoryWriteToolNameAndDescription(t *testing.T) {
	tool := NewMemoryWriteTool(&fakeMemoryWriter{})
	if tool.Name() != "memory_write" {
		t.Fatalf("工具名不符: %q", tool.Name())
	}
	for _, want := range []string{"remember", "Reuse the SAME name", "durable fact"} {
		if !strings.Contains(tool.Description(), want) {
			t.Errorf("描述缺少 %q，模型容易用错覆盖/纠正语义", want)
		}
	}
}

func TestMemoryWriteUpsert(t *testing.T) {
	mem := &fakeMemoryWriter{}
	tool := NewMemoryWriteTool(mem)
	out, st := tool.Execute(memoryArgs(t, map[string]any{
		"action":      "upsert",
		"name":        "user-preference-indentation",
		"description": "用户偏好：缩进用空格",
		"body":        "用户明确要求所有 Go 文件用空格缩进，不使用 tab。",
	}))
	if st != ToolStatusSuccess {
		t.Fatalf("upsert 应成功, status=%s out=%q", st, out)
	}
	if mem.saveCalls != 1 || mem.deleteCalls != 0 {
		t.Fatalf("upsert 不应触发删除: save=%d delete=%d", mem.saveCalls, mem.deleteCalls)
	}
	if mem.saveName != "user-preference-indentation" || mem.saveBody == "" || mem.saveTitle == "" {
		t.Errorf("写入参数不符: %+v", mem)
	}
	// 同名覆盖的关键：filename 留空，由 SaveMemory 按 name 生成并原地覆盖，
	// 用户纠正偏好时不会产生另一条矛盾记忆。
	if mem.saveFilename != "" {
		t.Errorf("未指定 filename 时应传空串以启用同名覆盖, got %q", mem.saveFilename)
	}
	if !strings.Contains(out, "user-preference-indentation.md") {
		t.Errorf("返回值应告知落盘文件名，便于模型后续 delete: %q", out)
	}
}

// action 必填：漏传一律报错，不做隐式默认，防止模型漏参时悄悄写入。
func TestMemoryWriteRejectsMissingAction(t *testing.T) {
	mem := &fakeMemoryWriter{}
	_, st := NewMemoryWriteTool(mem).Execute(memoryArgs(t, map[string]any{
		"name":        "project-constraint-db",
		"description": "数据库约束",
		"body":        "生产库只允许迁移脚本变更。",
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
		{"缺 name", map[string]any{"action": "upsert", "description": "d", "body": "b"}},
		{"缺 description", map[string]any{"action": "upsert", "name": "n", "body": "b"}},
		{"缺 body", map[string]any{"action": "upsert", "name": "n", "description": "d"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mem := &fakeMemoryWriter{}
			_, st := NewMemoryWriteTool(mem).Execute(memoryArgs(t, tc.args))
			if st != ToolStatusError {
				t.Fatalf("%s 应返回 error", tc.name)
			}
			if mem.saveCalls != 0 {
				t.Fatal("参数不完整时不应写入")
			}
		})
	}
}

func TestMemoryWriteDeleteByName(t *testing.T) {
	mem := &fakeMemoryWriter{}
	out, st := NewMemoryWriteTool(mem).Execute(memoryArgs(t, map[string]any{
		"action": "delete",
		"name":   "user-preference-indentation",
	}))
	if st != ToolStatusSuccess || mem.deleteCalls != 1 || mem.saveCalls != 0 {
		t.Fatalf("delete 应只调用 DeleteMemory, status=%s out=%q", st, out)
	}
	// 新架构 id 是纯 slug（无 .md 后缀）：按 name 定位时工具用
	// Slugify 生成白名单 id，防止路径分隔符注入。
	if mem.deleteFilename != "user-preference-indentation" {
		t.Errorf("按 name 定位应生成白名单 id, got %q", mem.deleteFilename)
	}
}

// filename 优先于 name 的删除路径已随 filename 参数一并移除：
// 模型侧删除只认 name，底层按 slug 定位。

func TestMemoryWriteDeleteRequiresTarget(t *testing.T) {
	mem := &fakeMemoryWriter{}
	_, st := NewMemoryWriteTool(mem).Execute(memoryArgs(t, map[string]any{"action": "delete"}))
	if st != ToolStatusError || mem.deleteCalls != 0 {
		t.Fatal("缺 name 时应拒绝删除")
	}
}

func TestMemoryWriteUnknownAction(t *testing.T) {
	mem := &fakeMemoryWriter{}
	_, st := NewMemoryWriteTool(mem).Execute(memoryArgs(t, map[string]any{
		"action": "launch-missiles", "name": "n",
	}))
	if st != ToolStatusError || mem.saveCalls != 0 || mem.deleteCalls != 0 {
		t.Fatal("未知 action 应拒绝且不产生任何写入")
	}
}

// 工具层契约：title/body 原样透传给 MemoryWriter，不做任何脱敏；
// 凭据遮蔽由 memory 包 SaveMemory 单点负责（见 memory 包 TestSaveMemoryRedactsSecrets）。
func TestMemoryWritePassesSecretsThrough(t *testing.T) {
	mem := &fakeMemoryWriter{}
	const wantTitle = "配置说明 token=ghp_abcdefghijklmnop"
	const wantBody = "用户贴过 sk-abcdef123456 与 Bearer abcdef1234567890，缩进仍用空格。"
	_, st := NewMemoryWriteTool(mem).Execute(memoryArgs(t, map[string]any{
		"action":      "upsert",
		"name":        "project-note",
		"description": wantTitle,
		"body":        wantBody,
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
		_, st := NewMemoryWriteTool(mem).Execute(memoryArgs(t, map[string]any{
			"action": "upsert", "name": "n", "description": "d", "body": "b",
		}))
		if st != ToolStatusError {
			t.Fatal("写入失败应回传 error 供模型重试")
		}
	})
	t.Run("delete", func(t *testing.T) {
		mem := &fakeMemoryWriter{deleteErr: errors.New("not found")}
		_, st := NewMemoryWriteTool(mem).Execute(memoryArgs(t, map[string]any{
			"action": "delete", "name": "n",
		}))
		if st != ToolStatusError {
			t.Fatal("删除失败应回传 error 供模型重试")
		}
	})
	t.Run("nil writer", func(t *testing.T) {
		_, st := NewMemoryWriteTool(nil).Execute(`{"action":"upsert","name":"n","description":"d","body":"b"}`)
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
