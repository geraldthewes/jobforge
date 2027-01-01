package nomad

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nomad-mcp-builder/internal/config"
	"nomad-mcp-builder/pkg/types"
)

// fakeLocks grants every lock.
type fakeLocks struct{}

func (fakeLocks) AcquireLock(string, time.Duration) (string, error) { return "session", nil }
func (fakeLocks) AcquireLockWithMetadata(string, time.Duration, *types.LockMetadata) (string, error) {
	return "session", nil
}
func (fakeLocks) ReleaseLock(string, string) error { return nil }
func (fakeLocks) GenerateImageLockKey(registryURL, imageName, branch string) string {
	return "image-" + imageName
}
func (fakeLocks) GetConfiguration(string) (string, error) { return "{}", nil }

func TestCreateJobRoutesByKind(t *testing.T) {
	var registered string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Job struct{ ID string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
		registered = req.Job.ID
		if err := json.NewEncoder(w).Encode(map[string]string{"EvalID": "eval"}); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
	}))
	defer ts.Close()
	cfg := &config.Config{Nomad: config.NomadConfig{Address: ts.URL, Region: "global", Namespace: "default"}}
	cfg.Logging.Level = "panic"
	nc, err := NewClient(cfg, fakeLocks{})
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name       string
		config     types.JobConfig
		wantPrefix string
		wantStatus types.JobStatus
		wantLock   string
	}{
		{
			name: "agent",
			config: types.JobConfig{
				Kind: types.JobKindAgent, RepoURL: "https://github.com/example/service.git", GitRef: "main",
				Agent:  &types.AgentConfig{Task: "Add a health endpoint.", Image: "registry.example/jobforge-agent"},
				Review: &types.ReviewConfig{},
				Output: &types.OutputConfig{Provider: "github"},
			},
			wantPrefix: "agent-",
			wantStatus: types.StatusAgentRunning,
			wantLock:   "agent-github-com-example-service-main",
		},
		{
			name: "empty_kind",
			config: types.JobConfig{
				RepoURL: "https://github.com/example/service.git", GitRef: "main",
				DockerfilePath: "Dockerfile", ImageName: "service", RegistryURL: "registry.example/service",
			},
			wantPrefix: "build-",
			wantStatus: types.StatusBuilding,
			wantLock:   "image-service",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			job, err := nc.CreateJob(&tt.config)
			if err != nil {
				t.Fatalf("CreateJob(%s): %v", tt.name, err)
			}
			if !strings.HasPrefix(registered, tt.wantPrefix) {
				t.Errorf("CreateJob(%s) registered Nomad job %q, want prefix %q", tt.name, registered, tt.wantPrefix)
			}
			if job.Status != tt.wantStatus {
				t.Errorf("CreateJob(%s) status = %s, want %s", tt.name, job.Status, tt.wantStatus)
			}
			if job.LockKey != tt.wantLock {
				t.Errorf("CreateJob(%s) lock key = %q, want %q", tt.name, job.LockKey, tt.wantLock)
			}
		})
	}
}

func TestRunningAgentLogHeadIsReadOnce(t *testing.T) {
	var headReads, tailReads int
	allocStatus, tail := "running", "JOBFORGE_PHASE AGENT_RUNNING"
	head := "HEAD-MARKER\n" + strings.Repeat(strings.Repeat("x", 99)+"\n", agentLogHeadBytes/100+1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		alloc := map[string]any{
			"ID": "11111111-2222-3333-4444-555555555555", "NodeID": "node", "ClientStatus": allocStatus,
			"TaskStates": map[string]any{"main": map[string]any{"State": "running"}},
		}
		var reply any
		switch path := r.URL.Path; {
		case strings.HasPrefix(path, "/v1/client/fs/logs/"):
			if r.URL.Query().Get("type") != "stdout" {
				return
			}
			data := head
			if r.URL.Query().Get("origin") == "end" {
				tailReads++
				data = tail + "\n"
			} else {
				headReads++
			}
			reply = map[string]any{"Data": []byte(data), "File": "stdout"}
		case strings.HasPrefix(path, "/v1/node/"):
			reply = map[string]string{"ID": "node"}
		case strings.HasPrefix(path, "/v1/allocation/"):
			reply = alloc
		case strings.HasSuffix(path, "/allocations"):
			reply = []any{alloc}
		default:
			reply = map[string]string{"ID": "job", "Status": "running"}
		}
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
	}))
	defer ts.Close()
	cfg := &config.Config{Nomad: config.NomadConfig{Address: ts.URL, Region: "global", Namespace: "default"}}
	cfg.Logging.Level = "panic"
	nc, err := NewClient(cfg, fakeLocks{})
	if err != nil {
		t.Fatal(err)
	}
	job := &types.Job{ID: "job-1", AgentJobID: "agent-job-1", Status: types.StatusAgentRunning, Config: types.JobConfig{Kind: types.JobKindAgent}}
	update := func() {
		t.Helper()
		if _, err := nc.UpdateJobStatus(job); err != nil {
			t.Fatal(err)
		}
	}

	update()
	tail = "JOBFORGE_PHASE REVIEWING"
	update()
	update()
	if headReads != 1 || tailReads != 3 {
		t.Errorf("3 status updates read the head %d times and the tail %d times, want 1 and 3", headReads, tailReads)
	}
	if job.Status != types.StatusReviewing {
		t.Errorf("status = %s, want REVIEWING from the new tail", job.Status)
	}
	if logs := strings.Join(job.Logs.Agent, "\n"); !strings.Contains(logs, "HEAD-MARKER") || !strings.Contains(logs, tail) {
		t.Errorf("stored agent log lost its head or tail")
	}

	// The final capture reads everything again and drops the cached head.
	allocStatus = "complete"
	update()
	if headReads != 2 || len(nc.agentLogHeads) != 0 {
		t.Errorf("after the job finished: head reads = %d, cached heads = %d, want 2 and 0", headReads, len(nc.agentLogHeads))
	}
}
