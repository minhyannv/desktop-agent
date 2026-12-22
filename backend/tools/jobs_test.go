package tools

import (
	"os/exec"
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

	id2, err := m.Start(`sleep 5`, "")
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
