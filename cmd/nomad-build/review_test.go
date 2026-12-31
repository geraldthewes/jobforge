package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nomad-mcp-builder/pkg/client"
	"nomad-mcp-builder/pkg/types"
)

func TestSubmitPullRequestReviewRecordsHistory(t *testing.T) {
	var got types.SubmitJobRequest
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
		if err := json.NewEncoder(w).Encode(types.SubmitJobResponse{JobID: "job-1", Status: types.StatusAgentRunning}); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
	}))
	defer ts.Close()
	dir := t.TempDir()
	job := filepath.Join(dir, "review.yaml")
	if err := os.WriteFile(job, []byte(`kind: agent
owner: factory
repo_url: https://github.com/example/service.git
deploy_dir: `+dir+`
agent:
  type: sourced-review
  image: registry.example/sourced-review
review:
  pr: 123
  publish: {bucket: my-reviews, prefix: jobforge}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := handleSubmitJob(client.NewClient(ts.URL), []string{"--history", job}); err != nil {
		t.Fatal(err)
	}
	if got.JobConfig.Review == nil || got.JobConfig.Review.PR != 123 || got.JobConfig.GitRef != "" {
		t.Errorf("submitted %+v, want review.pr 123 and no git_ref", got.JobConfig)
	}
	var files []string
	err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if name := filepath.Base(path); name == "history.md" || name == "metadata.yaml" {
			files = append(files, path)
		}
		return err
	})
	if err != nil || len(files) != 2 {
		t.Fatalf("history files = %q, error %v, want history.md and metadata.yaml", files, err)
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(raw), "pull/123/head") != 2 || strings.Contains(string(raw), "unknown") {
			t.Errorf("%s does not give the pull request as branch and git ref:\n%s", path, raw)
		}
	}
}
