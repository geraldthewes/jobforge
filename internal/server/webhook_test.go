package server

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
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
						payload.Verdict != result.Verdict || payload.Iterations != result.Iterations || payload.FindingsCount == nil || *payload.FindingsCount != result.FindingsCount) {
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

func TestResponsesMaskWebhookCredentials(t *testing.T) {
	type delivery struct {
		header http.Header
		body   []byte
	}
	received := make(chan delivery, 10)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("webhook body: %v", err)
		}
		received <- delivery{r.Header, body}
	}))
	defer receiver.Close()

	s, _ := newFakeServer(t, "succeeded")
	cfg := validAgentConfig()
	cfg.Agent.FollowUpBuild = &types.FollowUpBuildConfig{Enabled: true, ImageName: "service", RegistryURL: "registry.example/service"}
	cfg.WebhookURL = receiver.URL
	cfg.WebhookSecret = "hmac-s3cret"
	cfg.WebhookHeaders = map[string]string{"Authorization": "Bearer header-s3cret"}
	if err := validateJobConfig(cfg); err != nil {
		t.Fatal(err)
	}
	job := &types.Job{ID: "job-1", Config: *cfg, Status: types.StatusReviewing, AgentJobID: "agent-job-1"}
	if err := s.storage.StoreJob(job); err != nil {
		t.Fatal(err)
	}
	if err := s.storage.StoreJobHistory(s.convertJobToHistory(job)); err != nil {
		t.Fatal(err)
	}

	// The first request finishes the job: it sends the webhooks and submits the
	// follow-up build from the same job that the response is made from.
	for _, tt := range []struct {
		name    string
		handler http.HandlerFunc
		req     *http.Request
	}{
		{"getStatus", s.handleGetStatus, httptest.NewRequest(http.MethodPost, "/json/getStatus", strings.NewReader(`{"job_id":"job-1"}`))},
		{"job_status", s.handleJobResource, httptest.NewRequest(http.MethodGet, "/json/job/job-1/status", nil)},
		{"getHistory", s.handleGetHistory, httptest.NewRequest(http.MethodPost, "/json/getHistory", strings.NewReader(`{}`))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tt.handler(rec, tt.req)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || strings.Contains(body, "s3cret") {
				t.Errorf("response = %d %s, want 200 without the secret or header value", rec.Code, body)
			}
			for _, want := range []string{`"webhook_secret":"[REDACTED]"`, `"webhook_headers":{"Authorization":"[REDACTED]"}`, `"owner":"factory"`} {
				if !strings.Contains(body, want) {
					t.Errorf("response does not contain %s:\n%s", want, body)
				}
			}
		})
	}

	for range 2 { // agent.completed and job.completed
		select {
		case got := <-received:
			if want := s.generateWebhookSignature(got.body, "hmac-s3cret"); got.header.Get("X-Webhook-Signature") != want {
				t.Errorf("webhook signature = %q, want %q from the real secret", got.header.Get("X-Webhook-Signature"), want)
			}
			if got := got.header.Get("Authorization"); got != "Bearer header-s3cret" {
				t.Errorf("webhook Authorization = %q, want the real value", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("webhook was not sent")
		}
	}

	stored, err := s.storage.GetJob("job-1")
	if err != nil {
		t.Fatal(err)
	}
	followUp, err := s.storage.GetJob(stored.FollowUpJobID)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]types.JobConfig{"stored job": stored.Config, "follow-up build": followUp.Config} {
		if got.WebhookSecret != cfg.WebhookSecret || !maps.Equal(got.WebhookHeaders, cfg.WebhookHeaders) {
			t.Errorf("%s webhook credentials = %q %q, want the real ones", name, got.WebhookSecret, got.WebhookHeaders)
		}
	}
}

func TestMaskedConfigLeavesUnsetFieldsUnset(t *testing.T) {
	got := maskedConfig(types.JobConfig{Owner: "factory"})
	if got.WebhookSecret != "" || got.WebhookHeaders != nil || got.Owner != "factory" {
		t.Errorf("maskedConfig(no webhook) = %+v, want only the owner", got)
	}
}
