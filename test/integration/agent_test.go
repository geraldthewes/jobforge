package integration

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nomad-mcp-builder/pkg/config"
	"nomad-mcp-builder/pkg/types"
)

// TestAgentWorkflow runs one agent job through the deployed service. The job
// pushes a branch and can open a pull request, so it only runs with an explicit
// job file for a repository that may receive them.
func TestAgentWorkflow(t *testing.T) {
	configPath := os.Getenv("AGENT_TEST_CONFIG")
	if configPath == "" {
		t.Skip("Agent tests require AGENT_TEST_CONFIG, the path of a kind: agent job file")
	}
	jobConfig, err := config.LoadJobConfigFromYAML(configPath)
	require.NoError(t, err, "Failed to load AGENT_TEST_CONFIG")
	require.True(t, jobConfig.IsAgent(), "AGENT_TEST_CONFIG must have kind: agent")

	serviceURL, err := discoverServiceURL()
	if err != nil {
		t.Skipf("nomad-build-service is not reachable via Consul: %v", err)
	}

	globalTestMutex.Lock()
	defer globalTestMutex.Unlock()

	jobID, err := submitJob(serviceURL, *jobConfig)
	require.NoError(t, err, "Failed to submit agent job")
	t.Logf("Agent job submitted with ID: %s", jobID)

	limit := 60 * time.Minute // the service default for agent.timeout
	if jobConfig.Agent != nil && jobConfig.Agent.Timeout.Std() > 0 {
		limit = jobConfig.Agent.Timeout.Std()
	}
	var seen []types.JobStatus
	var final types.GetStatusResponse
	// The monitor needs a moment to kill a job that passes its timeout.
	require.Eventually(t, func() bool {
		status, err := getJobStatus(serviceURL, jobID)
		if err != nil {
			t.Logf("Status request failed, retrying: %v", err)
			return false
		}
		if !slices.Contains(seen, status.Status) {
			t.Logf("Agent job status: %s", status.Status)
			seen = append(seen, status.Status)
		}
		final = status
		return status.Status.IsTerminal()
	}, limit+2*time.Minute, 5*time.Second, "Agent job did not finish")

	assert.Equal(t, types.StatusSucceeded, final.Status, "Agent job should succeed: %s", final.Error)
	assert.Contains(t, seen, types.StatusAgentRunning, "Agent job should report AGENT_RUNNING")
	assert.Contains(t, seen, types.StatusReviewing, "Agent job should report REVIEWING")
	if assert.NotNil(t, final.Result, "Agent job should store its result") {
		assert.NotEmpty(t, final.Result.Branch, "Agent result should name the pushed branch")
	}

	logs, err := getJobLogs(serviceURL, jobID)
	require.NoError(t, err, "Failed to retrieve agent logs")
	assert.True(t, slices.ContainsFunc(logs.Agent, func(line string) bool {
		return strings.Contains(line, "JOBFORGE_RESULT ")
	}), "Agent logs should contain the JOBFORGE_RESULT line")
}
