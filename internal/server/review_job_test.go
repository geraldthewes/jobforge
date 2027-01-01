package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"text/template"
	"time"

	nomadapi "github.com/hashicorp/nomad/api"
	"github.com/sirupsen/logrus"

	"nomad-mcp-builder/pkg/config"
	"nomad-mcp-builder/pkg/types"
)

const reviewConfigKey = "test/config/sourced_review"

func validReviewJob() *types.JobConfig {
	return &types.JobConfig{
		Kind:    types.JobKindAgent,
		Owner:   "factory",
		RepoURL: "https://github.com/example/service.git",
		GitRef:  "my-branch",
		Agent: &types.AgentConfig{
			Type:  types.AgentTypeSourcedReview,
			Image: "registry.example/sourced-review:latest",
		},
		Review: &types.ReviewConfig{
			Publish: &types.ReviewPublish{Bucket: "my-reviews", Prefix: "jobforge"},
		},
	}
}

// newReviewServer is a fake cluster whose Consul holds a review config.
func newReviewServer(t *testing.T) (*Server, *fakeCluster) {
	t.Helper()
	s, cluster := newFakeServer(t, "")
	cluster.kv[reviewConfigKey] = []byte(`{"default_connection":"large"}`)
	return s, cluster
}

func submit(t *testing.T, s *Server, cfg *types.JobConfig) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(types.SubmitJobRequest{JobConfig: *cfg})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.handleSubmitJob(rec, httptest.NewRequest(http.MethodPost, "/json/submitJob", bytes.NewReader(body)))
	return rec
}

func TestSubmitReviewJobValidation(t *testing.T) {
	no := false
	step := types.FlexibleDuration(time.Minute)
	for _, tt := range []struct {
		name   string
		change func(*types.JobConfig)
		want   string // the error names this; empty means accepted
	}{
		{"no operator note or output", func(*types.JobConfig) {}, ""},
		{"operator note", func(c *types.JobConfig) { c.Agent.Task = "Look at the retry logic" }, ""},
		{"base", func(c *types.JobConfig) { c.Review.Base = "develop" }, ""},
		{"pull request", func(c *types.JobConfig) { c.GitRef, c.Review.PR = "", 123 }, ""},

		{"pull request and git_ref", func(c *types.JobConfig) { c.Review.PR = 123 }, "review.pr replaces git_ref"},
		{"pull request and base", func(c *types.JobConfig) {
			c.GitRef, c.Review.PR, c.Review.Base = "", 123, "main"
		}, "review.pr replaces git_ref and review.base"},
		{"negative pull request", func(c *types.JobConfig) { c.GitRef, c.Review.PR = "", -1 }, "review.pr must be"},
		{"pull request on another host", func(c *types.JobConfig) {
			c.GitRef, c.Review.PR, c.RepoURL = "", 123, "https://forgejo.example/example/service.git"
		}, "use git_ref and review.base"},
		{"pull request on a lookalike host", func(c *types.JobConfig) {
			c.GitRef, c.Review.PR, c.RepoURL = "", 123, "https://github.com.example/example/service.git"
		}, "use git_ref and review.base"},
		{"image", func(c *types.JobConfig) { c.Agent.Image = "" }, "agent.image is required"},
		{"git_ref", func(c *types.JobConfig) { c.GitRef = "" }, "git_ref is required"},
		{"review", func(c *types.JobConfig) { c.Review = nil }, "review.publish.bucket is required"},
		{"publish", func(c *types.JobConfig) { c.Review.Publish = nil }, "review.publish.bucket is required"},
		{"bucket", func(c *types.JobConfig) { c.Review.Publish.Bucket = "" }, "review.publish.bucket is required"},
		{"bucket with path", func(c *types.JobConfig) { c.Review.Publish.Bucket = "s3://my-reviews" }, "review.publish.bucket"},
		{"prefix", func(c *types.JobConfig) { c.Review.Publish.Prefix = "/" }, "review.publish.prefix is required"},
		{"type", func(c *types.JobConfig) { c.Agent.Type = "bogus" }, "agent.type"},
		{"vault_policies", func(c *types.JobConfig) {
			c.Agent.VaultSecrets = []types.VaultSecret{{Path: "secret/data/s3", Fields: map[string]string{"key": "AWS_ACCESS_KEY_ID"}}}
		}, "agent.vault_policies"},
		{"negative timeout", func(c *types.JobConfig) {
			negative := -step
			c.Agent.Timeout = &negative
		}, "agent.timeout"},

		{"output", func(c *types.JobConfig) { c.Output = &types.OutputConfig{Provider: "github"} }, "output"},
		{"task_path", func(c *types.JobConfig) { c.Agent.TaskPath = "TASK.md" }, "agent.task_path"},
		{"cli", func(c *types.JobConfig) { c.Agent.CLI = "opencode" }, "agent.cli"},
		{"model", func(c *types.JobConfig) { c.Agent.Model = "large/large" }, "agent.model"},
		{"command_template", func(c *types.JobConfig) { c.Agent.CommandTemplate = "true" }, "agent.command_template"},
		{"step_timeout", func(c *types.JobConfig) { c.Agent.StepTimeout = &step }, "agent.step_timeout"},
		{"follow_up_build", func(c *types.JobConfig) { c.Agent.FollowUpBuild = &types.FollowUpBuildConfig{} }, "agent.follow_up_build"},
		{"connection", func(c *types.JobConfig) { c.Review.Connection.Model = "m" }, "review.connection"},
		{"check", func(c *types.JobConfig) { c.Review.Check = "local" }, "review.check"},
		{"fix_on", func(c *types.JobConfig) { c.Review.FixOn.BlocksMerge = &no }, "review.fix_on"},
		{"on_insufficient_evidence", func(c *types.JobConfig) { c.Review.OnInsufficientEvidence = "warn" }, "review.on_insufficient_evidence"},
		{"max_iterations", func(c *types.JobConfig) { c.Review.MaxIterations = 1 }, "review.max_iterations"},
		{"catalog_root", func(c *types.JobConfig) { c.Review.CatalogRoot = "/opt/x" }, "review.catalog_root"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, cluster := newReviewServer(t)
			cfg := validReviewJob()
			tt.change(cfg)
			rec := submit(t, s, cfg)
			if tt.want == "" {
				if rec.Code != http.StatusOK {
					t.Errorf("submit = %d %s, want 200", rec.Code, rec.Body)
				}
				return
			}
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tt.want) {
				t.Errorf("submit = %d %s, want 400 naming %q", rec.Code, rec.Body, tt.want)
			}
			if len(cluster.registered) != 0 {
				t.Errorf("a rejected job was registered: %v", cluster.registered)
			}
		})
	}
}

func submitOK(t *testing.T, s *Server, cfg *types.JobConfig) string {
	t.Helper()
	rec := submit(t, s, cfg)
	var resp types.SubmitJobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != http.StatusOK || resp.JobID == "" {
		t.Fatalf("submit = %d %s, want 200 with a job ID", rec.Code, rec.Body)
	}
	return resp.JobID
}

// renderTemplate renders a Nomad template that uses no Consul or Vault function.
func renderTemplate(t *testing.T, tmpl *nomadapi.Template) string {
	t.Helper()
	deref := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	parsed, err := template.New("nomad").Delims(deref(tmpl.LeftDelim), deref(tmpl.RightDelim)).Parse(deref(tmpl.EmbeddedTmpl))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := parsed.Execute(&out, nil); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestReviewJobSpec(t *testing.T) {
	s, cluster := newReviewServer(t)
	// Every delimiter that a Nomad template in this repository uses, quotes, and
	// characters that need escaping.
	document := "{\n  \"a\": \"{{ env \\\"HOME\\\" }} [% key %] ${x} `é\\n\"\n}\n"
	cluster.kv[reviewConfigKey] = []byte(document)
	cfg := validReviewJob()
	cfg.GitCredentialsPath = "secret/data/git"
	cfg.Agent.Task = "Look at ${retry} logic"
	cfg.Agent.VaultPolicies = []string{"review"}
	cfg.Agent.VaultSecrets = []types.VaultSecret{{Path: "secret/data/s3", Fields: map[string]string{"key": "AWS_ACCESS_KEY_ID"}}}
	submitOK(t, s, cfg)

	if len(cluster.specs) != 1 {
		t.Fatalf("registered %d Nomad jobs, want 1", len(cluster.specs))
	}
	task := cluster.specs[0].TaskGroups[0].Tasks[0]
	if task.Config["privileged"] != false || task.Config["image"] != cfg.Agent.Image {
		t.Errorf("task config = %v, want unprivileged with the job's image", task.Config)
	}
	raw, err := json.Marshal(cluster.specs[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "docker.sock") || task.Config["volumes"] != nil || task.Config["mount"] != nil {
		t.Errorf("the job mounts host paths: %s", raw)
	}
	for name, want := range map[string]string{
		"REPO_URL":      cfg.RepoURL,
		"GIT_REF":       "my-branch",
		"REVIEW_BASE":   "",
		"PUBLISH_S3":    "s3://my-reviews/jobforge",
		"NOTE_B64":      "TG9vayBhdCAke3JldHJ5fSBsb2dpYw==",
		"AGENT_TIMEOUT": "3600",
	} {
		if got, ok := task.Env[name]; !ok || got != want {
			t.Errorf("env %s = %q (set: %t), want %q", name, got, ok, want)
		}
	}
	if task.Vault == nil || !slices.Contains(task.Vault.Policies, "review") {
		t.Errorf("Vault block = %+v, want the job's policies", task.Vault)
	}

	templates := map[string]*nomadapi.Template{}
	for _, tmpl := range task.Templates {
		templates[*tmpl.DestPath] = tmpl
	}
	reviewConfig := templates["secrets/sourced-review.json"]
	if reviewConfig == nil {
		t.Fatalf("no review config template in %v", templates)
	}
	if got := renderTemplate(t, reviewConfig); got != document {
		t.Errorf("rendered review config = %q, want the Consul document %q", got, document)
	}
	// Nomad writes it as root; the image's user must be able to read it.
	if reviewConfig.Perms == nil || *reviewConfig.Perms != "0444" || reviewConfig.Envvars != nil {
		t.Errorf("review config template = %+v, want a file with perms 0444", reviewConfig)
	}
	if templates["secrets/vault-0.env"] == nil || templates["secrets/git-creds.env"] == nil {
		t.Errorf("templates = %v, want the Vault secrets and git credentials", templates)
	}
	args, _ := task.Config["args"].([]any)
	if len(args) != 1 {
		t.Fatalf("task args = %v, want the runner script", task.Config["args"])
	}
	script := templates[strings.TrimPrefix(args[0].(string), "/")]
	if script == nil {
		t.Fatalf("the task runs %v, which no template writes", args)
	}
	if body := renderTemplate(t, script); !strings.Contains(body, "--publish-s3") || strings.Contains(body, "opencode") {
		t.Errorf("the task does not run the review runner:\n%s", body)
	}
}

func TestReviewJobReadsConfigOnEverySubmit(t *testing.T) {
	for name, value := range map[string]string{
		"missing": "", "empty": " \n", "not_json": "default_connection: large", "not_an_object": "null",
	} {
		t.Run(name, func(t *testing.T) {
			s, cluster := newReviewServer(t)
			if name == "missing" {
				delete(cluster.kv, reviewConfigKey)
			} else {
				cluster.kv[reviewConfigKey] = []byte(value)
			}
			rec := submit(t, s, validReviewJob())
			if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), reviewConfigKey) {
				t.Errorf("submit = %d %s, want a failure that names %s", rec.Code, rec.Body, reviewConfigKey)
			}
			if len(cluster.registered) != 0 {
				t.Errorf("registered %v without a review config", cluster.registered)
			}

			// The next submit reads the key again, without a restart.
			cluster.kv[reviewConfigKey] = []byte(`{}`)
			submitOK(t, s, validReviewJob())
		})
	}
}

func TestReviewJobRecordOmitsConfig(t *testing.T) {
	s, cluster := newReviewServer(t)
	cluster.kv[reviewConfigKey] = []byte(`{"default_connection":"only-in-config"}`)
	submitOK(t, s, validReviewJob())
	for key, value := range cluster.kv {
		if key != reviewConfigKey && strings.Contains(string(value), "only-in-config") {
			t.Errorf("Consul key %s holds the review config: %s", key, value)
		}
	}
}

func TestReviewLock(t *testing.T) {
	s, cluster := newReviewServer(t)
	s.config.Build.MaxConcurrentBuildsPerOwner = 0
	submitOK(t, s, validReviewJob())
	other := validReviewJob()
	other.GitRef = "other-branch"
	submitOK(t, s, other)
	combined := validAgentConfig()
	combined.GitRef = "my-branch"
	submitOK(t, s, combined)

	locks := 0
	for key := range cluster.kv {
		if strings.HasPrefix(key, "test/locks/") {
			locks++
		}
	}
	if locks != 3 {
		t.Errorf("%d locks for two reviewed refs and a combined job, want 3: %v", locks, slices.Collect(maps.Keys(cluster.kv)))
	}
}

func TestReviewLockIdentity(t *testing.T) {
	job := func(repo, ref string, pr int) *types.JobConfig {
		cfg := validReviewJob()
		cfg.RepoURL, cfg.GitRef, cfg.Review.PR = "https://github.com/"+repo, ref, pr
		return cfg
	}
	for name, tt := range map[string]struct {
		one, two *types.JobConfig
		locks    int
	}{
		"repository and ref boundary": {job("acme/api", "gateway-main", 0), job("acme/api-gateway", "main", 0), 2},
		"slash and dash":              {job("acme/api", "feature/x", 0), job("acme/api", "feature-x", 0), 2},
		"ref case":                    {job("acme/api", "Fix", 0), job("acme/api", "fix", 0), 2},
		"pull request and branch":     {job("acme/api", "", 12), job("acme/api", "pull-12-head", 0), 2},
		"branch named like the pull":  {job("acme/api", "", 12), job("acme/api", "pull/12/head", 0), 2},
		"full branch ref":             {job("acme/api", "refs/heads/x", 0), job("acme/api", "x", 0), 1},
		"repository case and suffix":  {job("Acme/API.git", "x", 0), job("acme/api", "x", 0), 1},
		"same pull request":           {job("acme/api", "", 12), job("acme/api", "", 12), 1},
	} {
		t.Run(name, func(t *testing.T) {
			s, cluster := newReviewServer(t)
			s.config.Build.MaxConcurrentBuildsPerOwner = 0
			submitOK(t, s, tt.one)
			submitOK(t, s, tt.two) // the fake Consul lets a second session take the lock
			var keys []string
			for key := range cluster.kv {
				if strings.HasPrefix(key, "test/locks/") {
					keys = append(keys, key)
				}
			}
			if len(keys) != tt.locks {
				t.Errorf("lock keys = %q, want %d", keys, tt.locks)
			}
		})
	}
}

// jobStatus returns the status response of one job, decoded and as sent.
func jobStatus(t *testing.T, s *Server, jobID string) (types.GetStatusResponse, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleJobResource(rec, httptest.NewRequest(http.MethodGet, "/json/job/"+jobID+"/status", nil))
	var resp types.GetStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("status response %q: %v", rec.Body, err)
	}
	return resp, rec.Body.String()
}

func TestReviewJobStatus(t *testing.T) {
	received := make(chan string, 10)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("webhook body: %v", err)
		}
		received <- string(body)
	}))
	defer receiver.Close()
	s, cluster := newReviewServer(t)
	cfg := validReviewJob()
	cfg.WebhookURL = receiver.URL

	cluster.allocStatus = "running"
	cluster.agentLog = "JOBFORGE_PHASE AGENT_RUNNING\nJOBFORGE_PHASE REVIEWING\n"
	id := submitOK(t, s, cfg)
	if resp, _ := jobStatus(t, s, id); resp.Status != types.StatusReviewing {
		t.Errorf("status = %s, want REVIEWING", resp.Status)
	}

	cluster.allocStatus = "complete"
	cluster.agentLog += `JOBFORGE_RESULT {"run_id":"r1","verdict":"Ready","findings_count":0,"s3_uri":"s3://my-reviews/jobforge/r1/","status":"succeeded","error":""}` + "\n"
	resp, body := jobStatus(t, s, id)
	if resp.Status != types.StatusSucceeded || resp.Error != "" {
		t.Errorf("status = %s %q, want SUCCEEDED", resp.Status, resp.Error)
	}
	want := []string{`"run_id":"r1"`, `"verdict":"Ready"`, `"findings_count":0`, `"s3_uri":"s3://my-reviews/jobforge/r1/"`}
	bodies := map[string]string{"status": body}
	for _, event := range []string{"first webhook", "second webhook"} { // job.completed and agent.completed
		select {
		case bodies[event] = <-received:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s was not sent", event)
		}
	}
	for name, body := range bodies {
		for _, field := range want {
			if !strings.Contains(body, field) {
				t.Errorf("%s lacks %s:\n%s", name, field, body)
			}
		}
	}
}

func TestBuildWebhookHasNoReviewFields(t *testing.T) {
	raw, err := json.Marshal(types.WebhookPayload{JobID: "job-1"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "findings_count") {
		t.Errorf("a build webhook reports findings: %s", raw)
	}
}

func TestReviewJobFails(t *testing.T) {
	for _, tt := range []struct {
		name, allocStatus, log, want string
	}{
		{"no S3 URI", "complete", `JOBFORGE_RESULT {"run_id":"r1","verdict":"Ready","findings_count":0,"s3_uri":"","status":"succeeded"}`, "S3 URI"},
		{"failed step", "failed", `JOBFORGE_RESULT {"run_id":"","verdict":"","findings_count":0,"s3_uri":"","status":"failed","error":"clone failed (exit 128)"}`, "clone failed (exit 128)"},
		{"stopped", "complete", `JOBFORGE_RESULT {"run_id":"","verdict":"","findings_count":0,"s3_uri":"","status":"failed","error":"review stopped: killed"}`, "review stopped: killed"},
		{"failed without a result", "failed", "=== STEP clone ===", "Agent phase failed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, cluster := newReviewServer(t)
			id := submitOK(t, s, validReviewJob())
			cluster.allocStatus, cluster.agentLog = tt.allocStatus, "first line\n"+tt.log+"\n"
			resp, body := jobStatus(t, s, id)
			if resp.Status != types.StatusFailed || !strings.Contains(resp.Error, tt.want) {
				t.Errorf("status = %s %q, want FAILED naming %q\n%s", resp.Status, resp.Error, tt.want, body)
			}
			stored, err := s.storage.GetJob(id)
			if err != nil {
				t.Fatal(err)
			}
			if len(stored.Logs.Agent) != 2 || stored.FailedPhase != "agent" || stored.LockKey != "" && cluster.kv["test/locks/"+stored.LockKey] != nil {
				t.Errorf("stored job = %+v, want its log, the failed phase and a released lock", stored)
			}
		})
	}
}

const publishedReview = `JOBFORGE_RESULT {"run_id":"r1","verdict":"Ready","findings_count":0,"s3_uri":"s3://my-reviews/jobforge/r1/","status":"succeeded","error":""}` + "\n"

// The runner exits 0 only after it printed a result, so a missing one means that
// the log could not be read.
func TestReviewResultIsReadAgain(t *testing.T) {
	for name, breakLog := range map[string]func(*fakeCluster){
		"log read fails":       func(c *fakeCluster) { c.logsDown = true },
		"no result":            func(c *fakeCluster) { c.agentLog = "=== STEP review ===\n" },
		"incomplete result":    func(c *fakeCluster) { c.agentLog = publishedReview[:60] + "\n" },
		"log is not yet there": func(c *fakeCluster) { c.agentLog = "" },
	} {
		t.Run(name, func(t *testing.T) {
			s, cluster := newReviewServer(t)
			id := submitOK(t, s, validReviewJob())
			breakLog(cluster)
			if resp, _ := jobStatus(t, s, id); resp.Status.IsTerminal() || resp.Error != "" {
				t.Errorf("status = %s %q, want an unfinished job", resp.Status, resp.Error)
			}
			if stored, err := s.storage.GetJob(id); err != nil || cluster.kv["test/locks/"+stored.LockKey] == nil {
				t.Errorf("stored job = %+v, error %v, want its lock held", stored, err)
			}
			cluster.logsDown, cluster.agentLog = false, publishedReview
			resp, body := jobStatus(t, s, id)
			if resp.Status != types.StatusSucceeded || !strings.Contains(body, "s3://my-reviews/jobforge/r1/") {
				t.Errorf("status = %s %q, want SUCCEEDED with the S3 URI", resp.Status, resp.Error)
			}
		})
	}
}

func TestMonitorTimesOutReviewJob(t *testing.T) {
	for _, tt := range []struct {
		name, allocStatus, log string
		status                 types.JobStatus
		want                   string
	}{
		{"unreadable result", "complete", "=== STEP review ===\n", types.StatusFailed, "could not be read before agent.timeout; the report may exist under s3://my-reviews/jobforge/"},
		{"result readable again", "complete", publishedReview, types.StatusSucceeded, ""},
		{"still running", "running", "JOBFORGE_PHASE REVIEWING\n", types.StatusFailed, "exceeded agent timeout"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel() // the monitor waits before its first check
			s, cluster := newReviewServer(t)
			cluster.allocStatus, cluster.agentLog = tt.allocStatus, tt.log
			id := submitOK(t, s, validReviewJob())
			job, err := s.storage.GetJob(id)
			if err != nil {
				t.Fatal(err)
			}
			started := time.Now().Add(-2 * time.Hour)
			job.StartedAt = &started
			if err := s.storage.UpdateJob(job); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*monitorInterval)
			defer cancel()
			stopped := make(chan struct{})
			go func() { s.backgroundJobMonitor(ctx); close(stopped) }()
			for job.Status = ""; !job.Status.IsTerminal() && ctx.Err() == nil; time.Sleep(50 * time.Millisecond) {
				if job, err = s.storage.GetJob(id); err != nil {
					t.Fatal(err)
				}
			}
			cancel()
			<-stopped
			if job.Status != tt.status || !strings.Contains(job.Error, tt.want) || tt.want == "" && job.Error != "" {
				t.Errorf("job = %s %q, want %s %q", job.Status, job.Error, tt.status, tt.want)
			}
			if locks, err := s.storage.ListLocks(); err != nil || len(locks) != 0 {
				t.Errorf("locks = %+v, error %v, want none", locks, err)
			}
		})
	}
}

func TestReviewConfigSyntaxError(t *testing.T) {
	s, cluster := newReviewServer(t)
	cluster.kv[reviewConfigKey] = []byte(`{"a": 1, "hidden": Zebra}`)
	body := submit(t, s, validReviewJob()).Body.String()
	if !strings.Contains(body, "invalid JSON at byte 20") {
		t.Errorf("submit = %s, want the position of the syntax error", body)
	}
	if strings.Contains(body, "hidden") || strings.Contains(body, "Z") {
		t.Errorf("the error repeats the config: %s", body)
	}
}

func TestKillReviewJob(t *testing.T) {
	s, cluster := newReviewServer(t)
	cluster.allocStatus = "running"
	cluster.agentLog = "JOBFORGE_PHASE REVIEWING\n"
	id := submitOK(t, s, validReviewJob())
	rec := httptest.NewRecorder()
	s.handleKillJob(rec, httptest.NewRequest(http.MethodPost, "/json/killJob", strings.NewReader(`{"job_id":"`+id+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("killJob = %d %s, want 200", rec.Code, rec.Body)
	}
	cluster.allocStatus = "complete" // as Nomad reports a killed allocation
	resp, _ := jobStatus(t, s, id)
	stored, err := s.storage.GetJob(id)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != types.StatusFailed || !strings.Contains(resp.Error, "killed") || len(stored.Logs.Agent) == 0 {
		t.Errorf("killed job = %s %q with log %q, want FAILED with its log", resp.Status, resp.Error, stored.Logs.Agent)
	}
}

func TestExampleReviewJob(t *testing.T) {
	cfg, err := config.LoadJobConfigFromYAML("../../examples/review-job.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, cluster := newReviewServer(t)
	submitOK(t, s, cfg)
	env := cluster.specs[0].TaskGroups[0].Tasks[0].Env
	if env["REVIEW_BASE"] != "main" || env["PUBLISH_S3"] != "s3://my-reviews/jobforge" || env["AGENT_TIMEOUT"] != "7200" {
		t.Errorf("example job environment = %v", env)
	}
}

// A job without a git_ref names the pull request wherever a git ref is shown.
func TestReviewPullRequest(t *testing.T) {
	const want = "pull/123/head"
	received := make(chan types.WebhookPayload, 10)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload types.WebhookPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("webhook body: %v", err)
		}
		received <- payload
	}))
	defer receiver.Close()
	s, cluster := newReviewServer(t)
	s.config.Build.MaxConcurrentBuildsPerOwner = 0
	var log bytes.Buffer
	s.logger.SetOutput(&log)
	s.logger.SetLevel(logrus.DebugLevel)

	cfg := validReviewJob()
	cfg.GitRef, cfg.Review.PR = "", 123
	cfg.WebhookURL = receiver.URL
	id := submitOK(t, s, cfg)
	env := cluster.specs[0].TaskGroups[0].Tasks[0].Env
	if env["REVIEW_PR_URL"] != "https://github.com/example/service/pull/123" || env["GIT_REF"] != want {
		t.Errorf("job environment = %v, want the pull request's URL and ref", env)
	}
	if !strings.Contains(log.String(), want) {
		t.Errorf("the submit log does not name the pull request:\n%s", log.String())
	}
	active, err := s.storage.GetActiveJobsForOwner("factory")
	if err != nil || len(active) != 1 || active[0].GitRef != want {
		t.Errorf("active jobs = %+v, error %v, want git ref %s", active, err, want)
	}

	other := validReviewJob()
	other.GitRef, other.Review.PR = "", 124
	submitOK(t, s, other)
	locks, err := s.storage.ListLocks()
	if err != nil {
		t.Fatal(err)
	}
	var refs []string
	for _, lock := range locks {
		refs = append(refs, lock.GitRef)
	}
	slices.Sort(refs)
	if !slices.Equal(refs, []string{want, "pull/124/head"}) {
		t.Errorf("locks are for %q, want one for each pull request", refs)
	}

	cluster.agentLog = `JOBFORGE_RESULT {"run_id":"r1","verdict":"Ready","findings_count":0,"s3_uri":"s3://my-reviews/jobforge/r1/"}` + "\n"
	if _, body := jobStatus(t, s, id); !strings.Contains(body, `"pr":123`) {
		t.Errorf("status does not name the pull request:\n%s", body)
	}
	select {
	case payload := <-received:
		if payload.GitRef != want {
			t.Errorf("webhook git_ref = %q, want %q", payload.GitRef, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("webhook was not sent")
	}
}
