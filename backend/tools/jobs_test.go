package tools

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"desktop-agent/backend/workspace"
)

func waitJobStatus(t *testing.T, m *JobManager, id, want string) JobInfo {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		info, ok := m.Output(id)
		if ok && info.Status == want {
			return info
		}
		time.Sleep(20 * time.Millisecond)
	}
	info, _ := m.Output(id)
	t.Fatalf("job %s status = %q, want %q", id, info.Status, want)
	return JobInfo{}
}

func TestJobManagerRunsAndKills(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	m := NewJobManager()
	id, err := m.Start(`echo hello-job`, "")
	if err != nil {
		t.Fatal(err)
	}
	info := waitJobStatus(t, m, id, JobStatusExited)
	if !strings.Contains(info.Output, "hello-job") {
		t.Errorf("output = %q", info.Output)
	}
	if list := m.List(); len(list) != 1 || list[0].ID != id {
		t.Errorf("List = %+v", list)
	}

	id2, err := m.Start(`sleep 60`, "")
	if err != nil {
		t.Fatal(err)
	}
	if !m.Kill(id2) {
		t.Fatal("Kill returned false")
	}
	waitJobStatus(t, m, id2, JobStatusKilled)
	if m.Kill("missing") {
		t.Error("Kill missing should return false")
	}
}

func TestBashBackgroundAndBashJobTools(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	m := NewJobManager()
	ws := workspace.NewRoot("", workspace.Options{})
	bash := NewBashToolWithJobs(ws, m)
	out, st := bash.Execute(`{"command":"echo bg-ok","background":true}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "Started background job") {
		t.Fatalf("background bash = (%s, %q)", st, out)
	}
	id := strings.TrimSpace(strings.TrimPrefix(out, "Started background job "))
	waitJobStatus(t, m, id, JobStatusExited)

	jobTool := NewBashJobTool(m)
	out, st = jobTool.Execute(`{"action":"output","id":"` + id + `"}`)
	if st != ToolStatusSuccess || !strings.Contains(out, "bg-ok") {
		t.Errorf("bash_job output = (%s, %q)", st, out)
	}
	out, st = jobTool.Execute(`{"action":"list"}`)
	if st != ToolStatusSuccess || !strings.Contains(out, id) {
		t.Errorf("bash_job list = (%s, %q)", st, out)
	}
}

func TestJobManagerStartFailureLeavesNoRecord(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	m := NewJobManager()
	id, err := m.Start(`echo never`, filepath.Join(t.TempDir(), "missing-dir"))
	if err == nil {
		t.Fatalf("Start in missing dir = (%q, nil), want error", id)
	}
	if list := m.List(); len(list) != 0 {
		t.Fatalf("启动失败不应保留任务记录: %+v", list)
	}
}

func TestJobManagerEvictsOldFinishedJobsOnly(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	m := NewJobManager()
	running, err := m.Start(`sleep 60`, "")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Kill(running)
	ids := make([]string, 0, maxRetainedFinishedJobs+5)
	for i := 0; i < maxRetainedFinishedJobs+5; i++ {
		id, err := m.Start(`true`, "")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		waitJobStatus(t, m, id, JobStatusExited)
	}
	list := m.List()
	if len(list) != maxRetainedFinishedJobs+1 {
		t.Fatalf("保留任务数 = %d, want %d", len(list), maxRetainedFinishedJobs+1)
	}
	if _, ok := m.Output(running); !ok {
		t.Fatal("运行中任务不应被淘汰")
	}
	for _, id := range ids[:5] {
		if _, ok := m.Output(id); ok {
			t.Fatalf("最早已结束任务应被淘汰: %s", id)
		}
	}
}
