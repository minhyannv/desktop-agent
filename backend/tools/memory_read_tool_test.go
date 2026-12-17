package tools

import "testing"

// fakeMemoryReader 是记忆读取端口的假实现，不触碰真实存储。
type fakeMemoryReader struct {
	entries map[string]string
}

func (f *fakeMemoryReader) LookupMemory(title string) (string, bool) {
	body, ok := f.entries[title]
	return body, ok
}

// 读取契约：标题原样透传给端口；命中返回正文，未命中与缺参都是 error 状态。
func TestMemoryReadTool(t *testing.T) {
	mem := &fakeMemoryReader{entries: map[string]string{"Go 约定": "正文内容"}}
	cases := []struct {
		name    string
		mem     MemoryReader
		args    map[string]any
		wantOut string
		wantErr bool
	}{
		{name: "命中", mem: mem, args: map[string]any{"title": "Go 约定"}, wantOut: "正文内容"},
		{name: "标题不存在", mem: mem, args: map[string]any{"title": "ghost"}, wantErr: true},
		{name: "缺标题", mem: mem, args: map[string]any{}, wantErr: true},
		{name: "记忆系统不可用", mem: nil, args: map[string]any{"title": "Go 约定"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, st := NewMemoryReadTool(tc.mem).Execute(jsonToolArgs(t, tc.args))
			if tc.wantErr {
				if st != ToolStatusError {
					t.Errorf("状态 = %v, want ToolStatusError", st)
				}
				return
			}
			if st != ToolStatusSuccess || out != tc.wantOut {
				t.Errorf("out=%q st=%v, want %q ToolStatusSuccess", out, st, tc.wantOut)
			}
		})
	}
	if _, st := NewMemoryReadTool(mem).Execute(`{not json`); st != ToolStatusError {
		t.Errorf("非法 JSON 状态 = %v, want ToolStatusError", st)
	}
}
