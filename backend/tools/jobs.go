package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"desktop-agent/backend/procutil"
	"desktop-agent/backend/safeenv"
	"desktop-agent/backend/safego"
	"desktop-agent/backend/textutil"
	"desktop-agent/backend/workspace"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

// 后台任务状态取值。
const (
	JobStatusRunning = "running"
	JobStatusExited  = "exited"
	JobStatusFailed  = "failed"
	JobStatusKilled  = "killed"

	// maxRetainedFinishedJobs 是保留的已结束任务上限，超出后淘汰最早结束的任务；
	// 运行中的任务不受淘汰影响。
	maxRetainedFinishedJobs = 100
)

// JobInfo 是后台任务的一次只读快照。
type JobInfo struct {
	ID        string `json:"id"`
	Command   string `json:"command"`
	Dir       string `json:"dir,omitempty"`
	Status    string `json:"status"`
	ExitCode  int    `json:"exitCode"`
	StartedAt int64  `json:"startedAt"`
	EndedAt   int64  `json:"endedAt,omitempty"`
	Output    string `json:"output,omitempty"`

	seq int64 // 进程内单调序号：同一秒/同一时刻创建或结束的任务排序用，不对外输出
}

// Job 是一个后台 shell 进程及其输出缓冲。
type Job struct {
	id        string
	seq       int64
	command   string
	dir       string
	startedAt time.Time
	endedAt   time.Time
	mu        sync.Mutex
	status    string
	exitCode  int
	out       *boundedOutput
	cmd       *exec.Cmd
	cleanup   func()
	killed    bool
}

// JobManager 管理当前进程内由 bash 后台模式启动的进程。
// 可变状态全部封装在实例内，主 Agent、子代理与 UI 共享同一实例。
type JobManager struct {
	mu   sync.Mutex
	jobs map[string]*Job
	seq  int64
}

// NewJobManager 创建空的任务管理器。
func NewJobManager() *JobManager {
	return &JobManager{jobs: make(map[string]*Job)}
}

func (m *JobManager) nextIDLocked() string {
	m.seq++
	return fmt.Sprintf("job-%d-%d", time.Now().Unix(), m.seq)
}

// Start 在 dir 下用 bash -c 启动一个后台命令，立即返回任务 ID。
func (m *JobManager) Start(command, dir string) (string, error) {
	if m == nil {
		return "", errors.New("后台任务管理器不可用")
	}
	if strings.TrimSpace(command) == "" {
		return "", errors.New("command 不能为空")
	}
	m.mu.Lock()
	id := m.nextIDLocked()
	seq := m.seq
	m.mu.Unlock()
	job := &Job{
		id: id, seq: seq, command: command, dir: dir, startedAt: time.Now(),
		status: JobStatusRunning, exitCode: -1, out: newBoundedOutput(maxCombinedOutput),
	}

	cmd := exec.CommandContext(context.Background(), "bash", "-c", command)
	cmd.WaitDelay = 2 * time.Second
	if dir != "" {
		cmd.Dir = dir
	}
	env, _ := safeenv.Filter(os.Environ())
	cmd.Env = env
	cmd.Stdout = job
	cmd.Stderr = job
	cleanup, err := procutil.StartTree(cmd)
	if err != nil {
		return "", err
	}
	job.mu.Lock()
	job.cmd = cmd
	job.cleanup = cleanup
	job.mu.Unlock()

	m.mu.Lock()
	if m.jobs == nil {
		m.jobs = make(map[string]*Job)
	}
	m.jobs[id] = job
	m.pruneFinishedLocked()
	m.mu.Unlock()

	safego.Go("tools.job", func() {
		waitErr := cmd.Wait()
		job.mu.Lock()
		killed := job.killed
		code := 0
		if waitErr != nil {
			code = -1
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				code = ee.ExitCode()
			}
		}
		job.exitCode = code
		job.endedAt = time.Now()
		switch {
		case killed:
			job.status = JobStatusKilled
		case waitErr == nil:
			job.status = JobStatusExited
		default:
			job.status = JobStatusFailed
		}
		cl := job.cleanup
		job.mu.Unlock()
		if cl != nil {
			cl()
		}
		m.mu.Lock()
		m.pruneFinishedLocked()
		m.mu.Unlock()
	})
	return id, nil
}

// pruneFinishedLocked 淘汰超过上限的最早结束任务（调用方持有 m.mu）。
func (m *JobManager) pruneFinishedLocked() {
	type finishedJob struct {
		id      string
		seq     int64
		endedAt time.Time
	}
	finished := make([]finishedJob, 0, len(m.jobs))
	for _, j := range m.jobs {
		j.mu.Lock()
		done := j.status != JobStatusRunning
		ended := j.endedAt
		j.mu.Unlock()
		if done {
			finished = append(finished, finishedJob{id: j.id, seq: j.seq, endedAt: ended})
		}
	}
	if len(finished) <= maxRetainedFinishedJobs {
		return
	}
	sort.Slice(finished, func(i, j int) bool {
		if !finished[i].endedAt.Equal(finished[j].endedAt) {
			return finished[i].endedAt.Before(finished[j].endedAt)
		}
		return finished[i].seq < finished[j].seq
	})
	for _, old := range finished[:len(finished)-maxRetainedFinishedJobs] {
		delete(m.jobs, old.id)
	}
}

// Write 让进程输出写入任务的有界缓冲（实现 io.Writer）。
func (j *Job) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.out.Write(p)
}

// snapshot 返回任务快照副本。
func (j *Job) snapshot() JobInfo {
	j.mu.Lock()
	defer j.mu.Unlock()
	info := JobInfo{
		ID: j.id, seq: j.seq, Command: j.command, Dir: j.dir, Status: j.status, ExitCode: j.exitCode,
		StartedAt: j.startedAt.Unix(), Output: textutil.DecodeText(j.out.Bytes(), ""),
	}
	if !j.endedAt.IsZero() {
		info.EndedAt = j.endedAt.Unix()
	}
	return info
}

// List 返回全部任务快照（最新在前）。
func (m *JobManager) List() []JobInfo {
	if m == nil {
		return []JobInfo{}
	}
	m.mu.Lock()
	jobs := make([]*Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		jobs = append(jobs, j)
	}
	m.mu.Unlock()
	out := make([]JobInfo, 0, len(jobs))
	for _, j := range jobs {
		info := j.snapshot()
		info.Output = textutil.TruncateStr(info.Output, 2000)
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt != out[j].StartedAt {
			return out[i].StartedAt > out[j].StartedAt
		}
		if out[i].seq != out[j].seq {
			return out[i].seq > out[j].seq
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// Output 返回指定任务的快照（含当前输出），不存在返回 false。
func (m *JobManager) Output(id string) (JobInfo, bool) {
	if m == nil {
		return JobInfo{}, false
	}
	m.mu.Lock()
	j := m.jobs[id]
	m.mu.Unlock()
	if j == nil {
		return JobInfo{}, false
	}
	return j.snapshot(), true
}

// Kill 终止指定任务（含子进程树），不存在返回 false。
func (m *JobManager) Kill(id string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	j := m.jobs[id]
	m.mu.Unlock()
	if j == nil {
		return false
	}
	j.mu.Lock()
	j.killed = true
	cmd, cleanup := j.cmd, j.cleanup
	running := j.status == JobStatusRunning
	j.mu.Unlock()
	if !running {
		return true
	}
	if cmd != nil && cmd.Cancel != nil {
		_ = cmd.Cancel()
	} else if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if cleanup != nil {
		cleanup()
	}
	return true
}

// KillAll 终止全部运行中的后台任务（Shutdown 收尾用）。
func (m *JobManager) KillAll() {
	if m == nil {
		return
	}
	for _, j := range m.List() {
		if j.Status == JobStatusRunning {
			m.Kill(j.ID)
		}
	}
}

// workDirFor 返回工作区当前目录（nil 返回空串）。
func jobWorkDir(p workspace.Provider) string {
	if p == nil {
		return ""
	}
	return p.Current()
}

// bashJobParams 定义 bash_job 工具参数。
type bashJobParams struct {
	Action string `json:"action"`
	ID     string `json:"id"`
}

// BashJobTool 管理后台 shell 任务：list / output / kill。
type BashJobTool struct{ jobs *JobManager }

// NewBashJobTool 创建后台任务管理工具。
func NewBashJobTool(jobs *JobManager) *BashJobTool { return &BashJobTool{jobs: jobs} }

const bashJobToolDescription = "Manage background shell jobs started with background=true: list jobs, read the output of one job, or stop it."

func (t *BashJobTool) Name() string        { return "bash_job" }
func (t *BashJobTool) Description() string { return bashJobToolDescription }

func (t *BashJobTool) Definition() openai.ChatCompletionToolUnionParam {
	return functionTool("bash_job", bashJobToolDescription, shared.FunctionParameters{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"list", "output", "kill"},
				"description": "list all jobs, output a job's output, or kill a running job.",
			},
			"id": map[string]any{
				"type":        "string",
				"description": "Job ID returned when the background job started (required for output/kill).",
			},
		},
		"required": []string{"action"},
	})
}

func (t *BashJobTool) Execute(args string) (string, ToolStatus) {
	params, err := parseToolArgs[bashJobParams](args)
	if err != nil {
		return toolError(err)
	}
	if t.jobs == nil {
		return "Error: background jobs are unavailable", ToolStatusError
	}
	switch strings.ToLower(strings.TrimSpace(params.Action)) {
	case "list":
		list := t.jobs.List()
		if len(list) == 0 {
			return "(no background jobs)", ToolStatusSuccess
		}
		var b strings.Builder
		for _, j := range list {
			fmt.Fprintf(&b, "%s\t%s\texit=%d\t%s\n", j.ID, j.Status, j.ExitCode, j.Command)
		}
		return strings.TrimRight(b.String(), "\n"), ToolStatusSuccess
	case "output":
		if strings.TrimSpace(params.ID) == "" {
			return "Error: 'id' is required", ToolStatusError
		}
		info, ok := t.jobs.Output(strings.TrimSpace(params.ID))
		if !ok {
			return fmt.Sprintf("Error: job %q not found", params.ID), ToolStatusError
		}
		out := info.Output
		if out == "" {
			out = "(no output yet)"
		}
		header := fmt.Sprintf("[%s status=%s exit=%d]\n", info.ID, info.Status, info.ExitCode)
		return header + out, ToolStatusSuccess
	case "kill":
		if strings.TrimSpace(params.ID) == "" {
			return "Error: 'id' is required", ToolStatusError
		}
		if !t.jobs.Kill(strings.TrimSpace(params.ID)) {
			return fmt.Sprintf("Error: job %q not found", params.ID), ToolStatusError
		}
		return fmt.Sprintf("Killed job %s", params.ID), ToolStatusSuccess
	default:
		return fmt.Sprintf("Error: unknown action %q (use list/output/kill)", params.Action), ToolStatusError
	}
}
