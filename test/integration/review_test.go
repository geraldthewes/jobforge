package integration

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nomad-mcp-builder/pkg/config"
	"nomad-mcp-builder/pkg/types"
)

// TestReviewWorkflow runs one review job through the deployed service. It needs
// the review image, the Consul review config and an S3 destination, so it only
// runs with an explicit job file.
func TestReviewWorkflow(t *testing.T) {
	configPath := os.Getenv("REVIEW_TEST_CONFIG")
	if configPath == "" {
		t.Skip("Review tests require REVIEW_TEST_CONFIG, the path of an agent.type: sourced-review job file")
	}
	jobConfig, err := config.LoadJobConfigFromYAML(configPath)
	require.NoError(t, err, "Failed to load REVIEW_TEST_CONFIG")
	require.True(t, jobConfig.IsSourcedReview(), "REVIEW_TEST_CONFIG must have agent.type: sourced-review")

	serviceURL, err := discoverServiceURL()
	if err != nil {
		t.Skipf("nomad-build-service is not reachable via Consul: %v", err)
	}

	globalTestMutex.Lock()
	defer globalTestMutex.Unlock()

	jobID, err := submitJob(serviceURL, *jobConfig)
	require.NoError(t, err, "Failed to submit review job")
	t.Logf("Review job submitted with ID: %s", jobID)

	limit := 60 * time.Minute // the service default for agent.timeout
	if jobConfig.Agent.Timeout.Std() > 0 {
		limit = jobConfig.Agent.Timeout.Std()
	}
	var final types.GetStatusResponse
	// The monitor needs a moment to kill a job that passes its timeout.
	require.Eventually(t, func() bool {
		status, err := getJobStatus(serviceURL, jobID)
		if err != nil {
			t.Logf("Status request failed, retrying: %v", err)
			return false
		}
		final = status
		return status.Status.IsTerminal()
	}, limit+2*time.Minute, 5*time.Second, "Review job did not finish")

	assert.Equal(t, types.StatusSucceeded, final.Status, "Review job should succeed: %s", final.Error)
	if assert.NotNil(t, final.Result, "Review job should store its result") {
		assert.NotEmpty(t, final.Result.RunID)
		assert.NotEmpty(t, final.Result.Verdict)
		publish := jobConfig.Review.Publish
		assert.Contains(t, final.Result.S3URI, "s3://"+publish.Bucket+"/"+strings.Trim(publish.Prefix, "/")+"/")
	}
	logs, err := getJobLogs(serviceURL, jobID)
	require.NoError(t, err, "Failed to retrieve review logs")
	assert.NotEmpty(t, logs.Agent, "Review job should keep its logs")
}
