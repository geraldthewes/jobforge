package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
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
		t.Fatalf("os.WriteFile(%q): %v", job, err)
	}

	if err := handleSubmitJob(client.NewClient(ts.URL), []string{"--history", job}); err != nil {
		t.Fatalf("handleSubmitJob(--history %q): %v", job, err)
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
			t.Fatalf("os.ReadFile(%q): %v", path, err)
		}
		if strings.Count(string(raw), "pull/123/head") != 2 || strings.Contains(string(raw), "unknown") {
			t.Errorf("%s does not give the pull request as branch and git ref:\n%s", path, raw)
		}
	}
}

// Unpushed local commits say nothing about a pull request on GitHub.
func TestUnpushedCommitCheckSkipsPullRequestReviews(t *testing.T) {
	submitted := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		submitted++
		if err := json.NewEncoder(w).Encode(types.SubmitJobResponse{JobID: "job-1"}); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
	}))
	defer ts.Close()

	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "pushed")
	git("remote", "add", "origin", "https://github.com/example/service.git")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	git("branch", "-q", "--set-upstream-to=origin/main")
	git("commit", "-q", "--allow-empty", "-m", "not pushed")
	t.Chdir(dir)

	const job = "{kind: agent, repo_url: 'https://github.com/example/service.git', agent: {type: sourced-review}, "
	if err := handleSubmitJob(client.NewClient(ts.URL), []string{"--fail-on-git-check", job + "review: {pr: 123}}"}); err != nil || submitted != 1 {
		t.Errorf("pull request review: error %v after %d submits, want it submitted", err, submitted)
	}
	if err := handleSubmitJob(client.NewClient(ts.URL), []string{"--fail-on-git-check", job + "git_ref: main}"}); err == nil || submitted != 1 {
		t.Errorf("branch review: error %v after %d submits, want it stopped", err, submitted)
	}
}
