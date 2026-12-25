package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
