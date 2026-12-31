package nomad

import (
	"strconv"
	"time"

	"nomad-mcp-builder/pkg/types"
)

const (
	defaultAgentTimeout = 60 * time.Minute
	defaultStepTimeout  = 20 * time.Minute
)

// gnuTimeInterval formats d for GNU timeout(1) and sleep(1).
// Those tools accept one number and at most one suffix. time.Duration.String()
// renders compound values such as "20m0s" and "1h0m0s", which they reject.
func gnuTimeInterval(d time.Duration) string {
	if d <= 0 {
		return "0"
	}
	seconds := int64((d + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return strconv.FormatInt(seconds, 10)
}

// JobDeadline is the wall-clock time after which the monitor should kill an
// agent job. The bool is false for build jobs and finished jobs, which have
// no enforced deadline.
func JobDeadline(job *types.Job) (time.Time, bool) {
	if job == nil || !job.Config.IsAgent() || job.Status.IsTerminal() {
		return time.Time{}, false
	}

	start := job.CreatedAt
	if job.StartedAt != nil && !job.StartedAt.IsZero() {
		start = *job.StartedAt
	}
	return start.Add(agentTimeout(job)), true
}

// agentTimeout is the job's agent.timeout, or the default when it is unset.
func agentTimeout(job *types.Job) time.Duration {
	if job.Config.Agent != nil && job.Config.Agent.Timeout.Std() > 0 {
		return job.Config.Agent.Timeout.Std()
	}
	return defaultAgentTimeout
}

// JobExceededTimeout reports whether now is past the job deadline.
func JobExceededTimeout(job *types.Job, now time.Time) bool {
	deadline, ok := JobDeadline(job)
	return ok && now.After(deadline)
}
