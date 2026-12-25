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

func TestCreateJobRoutesByKind(t *testing.T) {
	var registered string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Job struct{ ID string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
		registered = req.Job.ID
		_ = json.NewEncoder(w).Encode(map[string]string{"EvalID": "eval"})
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
			name: "empty kind",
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
