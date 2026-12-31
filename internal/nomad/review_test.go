package nomad

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"

	"nomad-mcp-builder/internal/config"
	"nomad-mcp-builder/pkg/types"
)

type fakeReviewConfig struct {
	fakeLocks
	document string
}

func (f fakeReviewConfig) GetConfiguration(string) (string, error) { return f.document, nil }

// LOG_JOB_SPECS writes the whole Nomad job to the log, base64 encoded.
func TestReviewConfigIsNotLogged(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewEncoder(w).Encode(map[string]string{"EvalID": "eval"}); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
	}))
	defer ts.Close()
	cfg := &config.Config{Nomad: config.NomadConfig{Address: ts.URL}}
	cfg.Logging = config.LoggingConfig{Level: "debug", LogJobSpecs: true}
	nc, err := NewClient(cfg, fakeReviewConfig{document: `{"default_connection":"only-in-config"}`})
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	nc.logger.SetOutput(&log)
	nc.logger.SetFormatter(&logrus.JSONFormatter{})

	if _, err := nc.CreateJob(&types.JobConfig{
		Kind: types.JobKindAgent, RepoURL: "https://github.com/example/service.git", GitRef: "main",
		Agent:  &types.AgentConfig{Type: types.AgentTypeSourcedReview, Image: "registry.example/sourced-review"},
		Review: &types.ReviewConfig{Publish: &types.ReviewPublish{Bucket: "b", Prefix: "p"}},
	}); err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`"job_spec_json_b64":"([^"]+)"`).FindStringSubmatch(log.String())
	if match == nil {
		t.Fatalf("the job spec was not logged:\n%s", log.String())
	}
	spec, err := base64.StdEncoding.DecodeString(match[1])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(spec), "PUBLISH_S3") || strings.Contains(string(spec)+log.String(), "only-in-config") {
		t.Errorf("logged job spec must hold the job but not the review config:\n%s", spec)
	}
}
