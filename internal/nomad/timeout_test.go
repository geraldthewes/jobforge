package nomad

import (
	"os/exec"
	"testing"
	"time"

	"nomad-mcp-builder/pkg/types"
)

func TestJobDeadlineAgentTimeout(t *testing.T) {
	start := time.Now().Add(-2 * time.Hour)
	limit := types.FlexibleDuration(30 * time.Minute)
	job := &types.Job{
		Status:    types.StatusAgentRunning,
		StartedAt: &start,
		Config: types.JobConfig{
			Kind:  types.JobKindAgent,
			Agent: &types.AgentConfig{Timeout: &limit},
		},
	}
	if !JobExceededTimeout(job, time.Now()) {
		t.Error("agent job past its timeout was not marked overdue")
	}

	recent := time.Now().Add(-5 * time.Minute)
	job.StartedAt = &recent
	if JobExceededTimeout(job, time.Now()) {
		t.Error("agent job inside its timeout was marked overdue")
	}
}

func TestJobDeadlineAgentDefault(t *testing.T) {
	start := time.Now().Add(-61 * time.Minute)
	job := &types.Job{
		Status:    types.StatusReviewing,
		StartedAt: &start,
		Config:    types.JobConfig{Kind: types.JobKindAgent, Agent: &types.AgentConfig{}},
	}
	if !JobExceededTimeout(job, time.Now()) {
		t.Error("default 60m agent timeout did not fire")
	}
}

func TestJobDeadlineFallsBackToCreatedAt(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		name      string
		startedAt *time.Time
		createdAt time.Time
		want      bool
	}{
		{"nil_start_old_job", nil, now.Add(-61 * time.Minute), true},
		{"nil_start_recent_job", nil, now.Add(-5 * time.Minute), false},
		{"zero_start_old_job", &time.Time{}, now.Add(-61 * time.Minute), true},
		{"zero_start_recent_job", &time.Time{}, now.Add(-5 * time.Minute), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			job := &types.Job{
				Status:    types.StatusAgentRunning,
				CreatedAt: tt.createdAt,
				StartedAt: tt.startedAt,
				Config:    types.JobConfig{Kind: types.JobKindAgent, Agent: &types.AgentConfig{}},
			}
			if got := JobExceededTimeout(job, now); got != tt.want {
				t.Errorf("JobExceededTimeout(created %s ago) = %t, want %t", now.Sub(tt.createdAt), got, tt.want)
			}
		})
	}
}

func TestBuildJobHasNoDeadline(t *testing.T) {
	start := time.Now().Add(-24 * time.Hour)
	limit := 30 * time.Minute
	for _, status := range []types.JobStatus{types.StatusPending, types.StatusBuilding, types.StatusTesting, types.StatusPublishing} {
		t.Run(string(status), func(t *testing.T) {
			job := &types.Job{Status: status, StartedAt: &start, Config: types.JobConfig{BuildTimeout: &limit}}
			if JobExceededTimeout(job, time.Now()) {
				t.Errorf("%s build job was marked overdue", status)
			}
		})
	}
}

func TestGNUTimeInterval(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{20 * time.Minute, "1200"},
		{60 * time.Minute, "3600"},
		{90 * time.Minute, "5400"},
		{30 * time.Second, "30"},
		{0, "0"},
		{-5 * time.Minute, "0"},
		{90*time.Second + 500*time.Millisecond, "91"},
	}
	for _, tt := range cases {
		t.Run(tt.d.String(), func(t *testing.T) {
			if got := gnuTimeInterval(tt.d); got != tt.want {
				t.Errorf("gnuTimeInterval(%s) = %q, want %q", tt.d, got, tt.want)
			}
		})
	}
	timeoutBin, err := exec.LookPath("timeout")
	if err != nil {
		t.Skip("GNU timeout is not installed")
	}
	for _, tt := range cases {
		t.Run("gnu_accepts_"+tt.want, func(t *testing.T) {
			cmd := exec.Command(timeoutBin, "--signal=TERM", tt.want, "true")
			if err := cmd.Run(); err != nil {
				t.Errorf("timeout %s: %v", tt.want, err)
			}
		})
	}
	rejected := (20 * time.Minute).String()
	if err := exec.Command(timeoutBin, "--signal=TERM", rejected, "true").Run(); err == nil {
		t.Errorf("GNU timeout accepted Go duration %q", rejected)
	}
}

func TestFinishedAgentJobHasNoDeadline(t *testing.T) {
	for _, status := range []types.JobStatus{types.StatusSucceeded, types.StatusFailed} {
		t.Run(string(status), func(t *testing.T) {
			job := &types.Job{Status: status, CreatedAt: time.Now().Add(-24 * time.Hour), Config: types.JobConfig{Kind: types.JobKindAgent}}
			if _, ok := JobDeadline(job); ok {
				t.Errorf("%s job should not be timed out again", status)
			}
		})
	}
}
