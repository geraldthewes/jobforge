package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"

	"nomad-mcp-builder/pkg/types"
)

func TestSubmitJobDebugLogOmitsSecrets(t *testing.T) {
	s, _ := newFakeServer(t, "succeeded")
	var log bytes.Buffer
	s.logger.SetOutput(&log)
	s.logger.SetLevel(logrus.DebugLevel)

	body, err := json.Marshal(types.SubmitJobRequest{JobConfig: types.JobConfig{
		Owner: "factory", RepoURL: "https://github.com/example/service.git", GitRef: "main",
		DockerfilePath: "Dockerfile", ImageName: "service", RegistryURL: "registry.example/service",
		WebhookURL:     "https://hooks.example/jobforge",
		WebhookSecret:  "hmac-s3cret",
		WebhookHeaders: map[string]string{"Authorization": "Bearer header-s3cret"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.handleSubmitJob(rec, httptest.NewRequest(http.MethodPost, "/json/submitJob", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("submitJob status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(log.String(), "Submit job request details") {
		t.Errorf("debug log has no submit request entry:\n%s", log.String())
	}
	if strings.Contains(log.String(), "s3cret") {
		t.Errorf("debug log contains a webhook credential:\n%s", log.String())
	}
}

func TestHandleJobStatusChangeEvents(t *testing.T) {
	result := &types.AgentResult{Branch: "agent/jobforge-1", PRURL: "https://example.test/pull/1", Verdict: "Ready", Iterations: 2, FindingsCount: 3}
	for _, tt := range []struct {
		name      string
		kind      string
		status    types.JobStatus
		onSuccess bool
		onFailure bool
		want      []string
	}{
		{"agent_succeeded", types.JobKindAgent, types.StatusSucceeded, false, false, []string{"agent.completed", "job.completed"}},
		{"agent_failed", types.JobKindAgent, types.StatusFailed, false, false, []string{"agent.failed", "job.failed"}},
		{"agent_succeeded_on_success", types.JobKindAgent, types.StatusSucceeded, true, false, []string{"agent.completed", "job.completed"}},
		{"agent_failed_on_success", types.JobKindAgent, types.StatusFailed, true, false, nil},
		{"agent_succeeded_on_failure", types.JobKindAgent, types.StatusSucceeded, false, true, nil},
		{"agent_failed_on_failure", types.JobKindAgent, types.StatusFailed, false, true, []string{"agent.failed", "job.failed"}},
		{"build_succeeded", types.JobKindBuild, types.StatusSucceeded, false, false, []string{"build.completed", "job.completed"}},
		{"build_failed", types.JobKindBuild, types.StatusFailed, false, false, []string{"build.failed", "job.failed"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			received := make(chan types.WebhookPayload, 10)
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload types.WebhookPayload
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("webhook body: %v", err)
				}
				received <- payload
			}))
			defer ts.Close()
			job := &types.Job{ID: "job-1", Status: tt.status, CurrentPhase: "build", Config: types.JobConfig{
				Kind: tt.kind, WebhookURL: ts.URL, WebhookOnSuccess: tt.onSuccess, WebhookOnFailure: tt.onFailure,
			}}
			oldStatus := types.StatusBuilding
			if tt.kind == types.JobKindAgent {
				job.CurrentPhase, job.AgentResult = "agent", result
				oldStatus = types.StatusReviewing
			}

			s, _ := newFakeServer(t, "succeeded")
			s.handleJobStatusChange(job, oldStatus, job.CurrentPhase)

			// Webhooks are sent from goroutines. After the expected ones, wait
			// briefly for any that should not be there.
			var events []string
			for {
				wait := 100 * time.Millisecond
				if len(events) < len(tt.want) {
					wait = 5 * time.Second
				}
				select {
				case payload := <-received:
					events = append(events, payload.Event)
					if tt.kind == types.JobKindAgent && (payload.ResultBranch != result.Branch || payload.PRURL != result.PRURL ||
						payload.Verdict != result.Verdict || payload.Iterations != result.Iterations || payload.FindingsCount != result.FindingsCount) {
						t.Errorf("%s payload = %+v, want the fields of %+v", payload.Event, payload, result)
					}
					continue
				case <-time.After(wait):
				}
				break
			}
			slices.Sort(events)
			if !slices.Equal(events, tt.want) {
				t.Errorf("%s job %s sent events %q, want %q", tt.kind, tt.status, events, tt.want)
			}
		})
	}
}
