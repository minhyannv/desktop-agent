package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"desktop-agent/backend/artifact"
	"desktop-agent/backend/workspace"
)

type fixedSessionID string

func (f fixedSessionID) SessionID() string { return string(f) }

func TestArtifactToolsLifecycle(t *testing.T) {
	svc := artifact.NewService(t.TempDir())
	reg := NewToolRegistry()
	RegisterArtifactTools(reg, svc, fixedSessionID("s-1"), workspace.NewRoot(t.TempDir(), workspace.Options{}))
	for _, name := range []string{"save_artifact", "load_artifact", "list_artifacts", "list_artifact_versions", "delete_artifact"} {
		if reg.Get(name) == nil {
			t.Fatalf("缺少产物工具 %q", name)
		}
	}

	list := reg.Get("list_artifacts")
	if out, st := list.Execute(`{}`); st != ToolStatusSuccess || !strings.Contains(out, "No artifacts") {
		t.Errorf("空产物列表 = %s %q", st, out)
	}

	save := reg.Get("save_artifact")
	out, st := save.Execute(`{"filename":"report.txt","content":"第一版","name":"日报"}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "version 0") {
		t.Fatalf("保存首版失败: %s %q", st, out)
	}
	out, st = save.Execute(`{"filename":"report.txt","content":"第二版","name":"日报"}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "version 1") {
		t.Fatalf("保存次版失败: %s %q", st, out)
	}

	load := reg.Get("load_artifact")
	out, st = load.Execute(`{"filename":"report.txt"}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "第二版") || !strings.Contains(out, "version 1") ||
		!strings.Contains(out, "日报") {
		t.Errorf("读取最新版 = %s %q", st, out)
	}
	out, st = load.Execute(`{"filename":"report.txt","version":0}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "第一版") || !strings.Contains(out, "version 0") {
		t.Errorf("读取首版 = %s %q", st, out)
	}

	out, st = list.Execute(`{}`)
	if st != ToolStatusSuccess || strings.TrimSpace(out) != "report.txt" {
		t.Errorf("产物列表 = %s %q", st, out)
	}
	versions := reg.Get("list_artifact_versions")
	out, st = versions.Execute(`{"filename":"report.txt"}`)
	if st != ToolStatusSuccess || out != "report.txt versions: 0, 1" {
		t.Errorf("版本列表 = %s %q", st, out)
	}
}

func TestArtifactToolsReportErrors(t *testing.T) {
	svc := artifact.NewService(t.TempDir())
	reg := NewToolRegistry()
	RegisterArtifactTools(reg, svc, fixedSessionID("s-1"), workspace.NewRoot(t.TempDir(), workspace.Options{}))
	load := reg.Get("load_artifact")
	listVersions := reg.Get("list_artifact_versions")
	save := reg.Get("save_artifact")

	cases := []struct {
		name string
		tool Tool
		args string
	}{
		{"save 漏传 filename", save, `{"content":"x"}`},
		{"save 漏传 content", save, `{"filename":"a.txt"}`},
		{"save 非法文件名", save, `{"filename":"../a.txt","content":"x"}`},
		{"load 漏传 filename", load, `{}`},
		{"load 负版本", load, `{"filename":"a.txt","version":-1}`},
		{"load 不存在", load, `{"filename":"missing.txt"}`},
		{"versions 漏传 filename", listVersions, `{}`},
		{"versions 不存在", listVersions, `{"filename":"missing.txt"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, st := c.tool.Execute(c.args)
			if st != ToolStatusError || !strings.HasPrefix(out, "Error:") {
				t.Errorf("应以 Error: 失败, got %s %q", st, out)
			}
		})
	}

	// 会话不可用时产物工具明确报错，而不是写入无会话命名空间。
	noSession := NewSaveArtifactTool(svc, nil, nil)
	if out, st := noSession.Execute(`{"filename":"a.txt","content":"x"}`); st != ToolStatusError || !strings.Contains(out, "session unavailable") {
		t.Errorf("无会话保存 = %s %q", st, out)
	}
	emptySession := NewListArtifactsTool(svc, fixedSessionID(""))
	if out, st := emptySession.Execute(`{}`); st != ToolStatusError || !strings.Contains(out, "session unavailable") {
		t.Errorf("空会话列表 = %s %q", st, out)
	}
}

func TestLoadArtifactShowsBinarySummary(t *testing.T) {
	svc := artifact.NewService(t.TempDir())
	info := artifact.Info{SessionID: "s-1"}
	if _, err := svc.SaveArtifact(t.Context(), info, "chart.png", &artifact.Artifact{Data: []byte{0x89, 0x50}, MimeType: "image/png"}); err != nil {
		t.Fatal(err)
	}
	load := NewLoadArtifactTool(svc, fixedSessionID("s-1"))
	out, st := load.Execute(`{"filename":"chart.png"}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "binary") || !strings.Contains(out, "image/png") {
		t.Errorf("二进制产物应返回摘要, got %s %q", st, out)
	}
}

// save_artifact 支持从工作区文件写入产物（含二进制文件）并自动保留版本。
func TestSaveArtifactFromWorkspaceFile(t *testing.T) {
	wsDir := t.TempDir()
	workDir := workspace.NewRoot(wsDir, workspace.Options{})
	svc := artifact.NewService(t.TempDir())
	reg := NewToolRegistry()
	RegisterArtifactTools(reg, svc, fixedSessionID("s-1"), workDir)

	if err := os.WriteFile(filepath.Join(wsDir, "chart.png"), []byte{0x89, 0x50, 0x4e, 0x47}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "notes.md"), []byte("# 周报"), 0o644); err != nil {
		t.Fatal(err)
	}

	save := reg.Get("save_artifact")
	out, st := save.Execute(`{"filename":"chart.png","path":"chart.png"}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "version 0") || !strings.Contains(out, "from chart.png") {
		t.Fatalf("按文件保存二进制失败: %s %q", st, out)
	}
	out, st = save.Execute(`{"filename":"notes.md","path":"notes.md"}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "version 0") {
		t.Fatalf("按文件保存文本失败: %s %q", st, out)
	}

	load := reg.Get("load_artifact")
	out, st = load.Execute(`{"filename":"chart.png"}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "binary") || !strings.Contains(out, "image/png") {
		t.Errorf("二进制产物应返回摘要: %s %q", st, out)
	}
	out, st = load.Execute(`{"filename":"notes.md"}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "# 周报") || !strings.Contains(out, "text/markdown") {
		t.Errorf("文本产物应返回正文: %s %q", st, out)
	}

	cases := []struct {
		name string
		args string
	}{
		{"同时传 content 与 path", `{"filename":"both.txt","content":"x","path":"notes.md"}`},
		{"content 与 path 都缺省", `{"filename":"none.txt"}`},
		{"源文件不存在", `{"filename":"missing.txt","path":"missing.txt"}`},
		{"源路径是目录", `{"filename":"dir.txt","path":"."}`},
		{"源路径越界", `{"filename":"escape.txt","path":"../outside.txt"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if out, st := save.Execute(c.args); st != ToolStatusError || !strings.HasPrefix(out, "Error:") {
				t.Errorf("应以 Error: 失败, got %s %q", st, out)
			}
		})
	}

	// 获准访问工作区外文件后可写入产物。
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("外部文件"), 0o644); err != nil {
		t.Fatal(err)
	}
	wp, ok := save.(WorkspacePathTool)
	if !ok {
		t.Fatalf("save_artifact 未实现 WorkspacePathTool")
	}
	out, st = wp.ExecuteWithOutside(`{"filename":"outside.txt","path":`+strconvQuote(outsideFile)+`}`, true)
	if st != ToolStatusSuccess || !strings.Contains(out, "version 0") {
		t.Errorf("获准后应能读取工作区外文件: %s %q", st, out)
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// delete_artifact 删除指定产物的全部版本，删除后查询与再次删除均明确报错。
func TestDeleteArtifactTool(t *testing.T) {
	svc := artifact.NewService(t.TempDir())
	reg := NewToolRegistry()
	RegisterArtifactTools(reg, svc, fixedSessionID("s-1"), workspace.NewRoot(t.TempDir(), workspace.Options{}))
	del := reg.Get("delete_artifact")
	save := reg.Get("save_artifact")
	load := reg.Get("load_artifact")
	list := reg.Get("list_artifacts")
	versions := reg.Get("list_artifact_versions")

	if out, st := save.Execute(`{"filename":"report.txt","content":"v0"}`); st != ToolStatusSuccess {
		t.Fatalf("保存失败: %s %q", st, out)
	}
	if out, st := save.Execute(`{"filename":"report.txt","content":"v1"}`); st != ToolStatusSuccess {
		t.Fatalf("保存失败: %s %q", st, out)
	}

	out, st := del.Execute(`{"filename":"report.txt"}`)
	if st != ToolStatusSuccess || out != `Deleted artifact "report.txt" (2 versions)` {
		t.Fatalf("删除产物 = %s %q", st, out)
	}
	if out, st := load.Execute(`{"filename":"report.txt"}`); st != ToolStatusError {
		t.Errorf("删除后读取应失败: %s %q", st, out)
	}
	if out, st := list.Execute(`{}`); st != ToolStatusSuccess || !strings.Contains(out, "No artifacts") {
		t.Errorf("删除后列表应为空: %s %q", st, out)
	}
	if out, st := versions.Execute(`{"filename":"report.txt"}`); st != ToolStatusError {
		t.Errorf("删除后列版本应失败: %s %q", st, out)
	}
	if out, st := del.Execute(`{"filename":"report.txt"}`); st != ToolStatusError || !strings.Contains(out, "not found") {
		t.Errorf("再次删除应报不存在: %s %q", st, out)
	}
	if out, st := del.Execute(`{}`); st != ToolStatusError {
		t.Errorf("漏传 filename 应报错: %s %q", st, out)
	}
}

// 产物工具绑定当前会话：跨会话同名产物隔离，JSON 里伪造会话字段无效，带路径分隔符的文件名一律拒绝。
type switchableSession struct{ id string }

func (s *switchableSession) SessionID() string { return s.id }

func TestArtifactToolsCannotCrossSession(t *testing.T) {
	svc := artifact.NewService(t.TempDir())
	s1 := &switchableSession{id: "s-1"}
	s2 := &switchableSession{id: "s-2"}
	reg1 := NewToolRegistry()
	reg2 := NewToolRegistry()
	workDir := workspace.NewRoot(t.TempDir(), workspace.Options{})
	RegisterArtifactTools(reg1, svc, s1, workDir)
	RegisterArtifactTools(reg2, svc, s2, workDir)

	save1 := reg1.Get("save_artifact")
	load1 := reg1.Get("load_artifact")
	del1 := reg1.Get("delete_artifact")
	list1 := reg1.Get("list_artifacts")
	save2 := reg2.Get("save_artifact")
	load2 := reg2.Get("load_artifact")
	list2 := reg2.Get("list_artifacts")

	if out, st := save1.Execute(`{"filename":"report.txt","content":"s1 内容"}`); st != ToolStatusSuccess {
		t.Fatalf("s1 保存失败: %s %q", st, out)
	}
	if out, st := save2.Execute(`{"filename":"report.txt","content":"s2 内容"}`); st != ToolStatusSuccess {
		t.Fatalf("s2 保存失败: %s %q", st, out)
	}
	// 两个会话各读各的，且不串内容。
	if out, _ := load1.Execute(`{"filename":"report.txt"}`); !strings.Contains(out, "s1 内容") || strings.Contains(out, "s2 内容") {
		t.Errorf("s1 读取串会话: %q", out)
	}
	if out, _ := load2.Execute(`{"filename":"report.txt"}`); !strings.Contains(out, "s2 内容") || strings.Contains(out, "s1 内容") {
		t.Errorf("s2 读取串会话: %q", out)
	}
	// s1 删除不影响 s2。
	if out, st := del1.Execute(`{"filename":"report.txt"}`); st != ToolStatusSuccess {
		t.Fatalf("s1 删除失败: %s %q", st, out)
	}
	if out, st := load2.Execute(`{"filename":"report.txt"}`); st != ToolStatusSuccess || !strings.Contains(out, "s2 内容") {
		t.Errorf("s1 删除不应影响 s2: %s %q", st, out)
	}
	if out, st := list1.Execute(`{}`); st != ToolStatusSuccess || !strings.Contains(out, "No artifacts") {
		t.Errorf("s1 列表应为空: %s %q", st, out)
	}
	if out, st := list2.Execute(`{}`); st != ToolStatusSuccess || strings.TrimSpace(out) != "report.txt" {
		t.Errorf("s2 列表应保留 report.txt: %s %q", st, out)
	}
	// JSON 中伪造会话字段被忽略，仍写入当前会话。
	if out, st := save1.Execute(`{"filename":"fake.txt","content":"s1","session_id":"s-2","session":"s-2"}`); st != ToolStatusSuccess {
		t.Fatalf("带伪造会话字段保存失败: %s %q", st, out)
	}
	if out, _ := list2.Execute(`{}`); strings.Contains(out, "fake.txt") {
		t.Errorf("伪造会话字段不应写入 s-2: %q", out)
	}
	if out, _ := list1.Execute(`{}`); !strings.Contains(out, "fake.txt") {
		t.Errorf("伪造会话字段应仍落在 s-1: %q", out)
	}

	// 切换当前会话后同一工具立即作用于新会话，不会沿用旧会话缓存。
	if out, st := save1.Execute(`{"filename":"switch.txt","content":"旧会话"}`); st != ToolStatusSuccess {
		t.Fatalf("旧会话保存失败: %s %q", st, out)
	}
	s1.id = "s-3"
	if out, st := load1.Execute(`{"filename":"switch.txt"}`); st != ToolStatusError {
		t.Errorf("切到新会话后不应读到旧会话产物: %s %q", st, out)
	}
	if out, st := list1.Execute(`{}`); st != ToolStatusSuccess || !strings.Contains(out, "No artifacts") {
		t.Errorf("切到新会话后列表应为空: %s %q", st, out)
	}

	// 借文件名拼其他会话目录的路径一律被拒绝。
	for _, name := range []string{"../s-2/evil.txt", "s-2/evil.txt", `..\s-2\evil.txt`, "../report.txt"} {
		for _, tool := range []Tool{
			save1,
			load1,
			del1,
			reg1.Get("list_artifact_versions"),
		} {
			args := `{"filename":` + strconvQuote(name) + `,"content":"x"}`
			if out, st := tool.Execute(args); st != ToolStatusError {
				t.Errorf("%s 应拒绝越界文件名 %q: %s %q", tool.Name(), name, st, out)
			}
		}
	}
}
