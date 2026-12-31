package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	nomadapi "github.com/hashicorp/nomad/api"
	"github.com/sirupsen/logrus"

	"nomad-mcp-builder/internal/config"
	"nomad-mcp-builder/internal/nomad"
	"nomad-mcp-builder/internal/storage"
	"nomad-mcp-builder/pkg/types"
)

// fakeCluster serves the parts of the Consul KV and Nomad job APIs the server
// uses. Every Nomad job reports allocStatus, including after it is stopped,
// because Nomad reports a killed allocation as complete.
type fakeCluster struct {
	mu          sync.Mutex
	kv          map[string][]byte
	jobWrites   int
	registered  []string
	specs       []*nomadapi.Job // the registered jobs, in the order of registered
	allocStatus string
	agentLog    string
	logsDown    bool // reading a log fails
}

func (f *fakeCluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	path := r.URL.Path

	switch {
	case path == "/v1/session/create":
		reply(map[string]string{"ID": "session"})
	case strings.HasPrefix(path, "/v1/session/destroy"):
		reply(true)
	case strings.HasPrefix(path, "/v1/kv/"):
		key := strings.TrimPrefix(path, "/v1/kv/")
		switch r.Method {
		case http.MethodPut:
			if strings.HasPrefix(key, "test/jobs/") {
				f.jobWrites++
			}
			f.kv[key] = body
			reply(true)
		case http.MethodDelete:
			delete(f.kv, key)
			reply(true)
		default:
			pairs := []map[string]any{}
			for k, value := range f.kv {
				if k == key || (r.URL.Query().Has("recurse") && strings.HasPrefix(k, key)) {
					pairs = append(pairs, map[string]any{"Key": k, "Value": value})
				}
			}
			if len(pairs) == 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			reply(pairs)
		}
	case path == "/v1/jobs":
		var req struct{ Job struct{ ID string } }
		_ = json.Unmarshal(body, &req)
		f.registered = append(f.registered, req.Job.ID)
		var spec struct{ Job *nomadapi.Job }
		_ = json.Unmarshal(body, &spec)
		f.specs = append(f.specs, spec.Job)
		reply(map[string]string{"EvalID": "eval"})
	case strings.HasPrefix(path, "/v1/client/fs/logs/") && f.logsDown:
		w.WriteHeader(http.StatusInternalServerError)
	case strings.HasPrefix(path, "/v1/client/fs/logs/"):
		if r.URL.Query().Get("type") == "stdout" {
			reply(map[string]any{"Data": []byte(f.agentLog), "File": "stdout"})
		}
	case strings.HasPrefix(path, "/v1/node/"):
		reply(map[string]string{"ID": "node"})
	case strings.HasPrefix(path, "/v1/allocation/"):
		reply(f.alloc())
	case strings.HasSuffix(path, "/allocations"):
		reply([]any{f.alloc()})
	case strings.HasPrefix(path, "/v1/job/"):
		reply(map[string]string{"ID": "job", "Status": "dead", "EvalID": "eval"})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeCluster) alloc() map[string]any {
	return map[string]any{
		"ID": "11111111-2222-3333-4444-555555555555", "NodeID": "node", "ClientStatus": f.allocStatus,
		"TaskStates": map[string]any{"main": map[string]any{"State": "dead"}},
	}
}

func (f *fakeCluster) builds() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, id := range f.registered {
		if strings.HasPrefix(id, "build-") {
			n++
		}
	}
	return n
}

func newFakeServer(t *testing.T, agentStatus string) (*Server, *fakeCluster) {
	t.Helper()
	cluster := &fakeCluster{
		kv:          map[string][]byte{},
		allocStatus: "complete",
		agentLog:    `JOBFORGE_RESULT {"branch":"agent/jobforge-1","status":"` + agentStatus + `","dockerfile_present":true}` + "\n",
	}
	ts := httptest.NewServer(cluster)
	t.Cleanup(ts.Close)

	store, err := storage.NewConsulStorage(strings.TrimPrefix(ts.URL, "http://"), "", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Nomad: config.NomadConfig{Address: ts.URL, Region: "global", Namespace: "default"}}
	cfg.Consul.KeyPrefix = "test"
	cfg.Build.MaxConcurrentBuildsPerOwner = 1
	cfg.Logging.Level = "panic"
	nc, err := nomad.NewClient(cfg, store)
	if err != nil {
		t.Fatal(err)
	}
	logger := logrus.New()
	logger.SetOutput(io.Discard)
	return NewServer(cfg, nc, store, logger), cluster
}

func storeAgentJob(t *testing.T, s *Server, status types.JobStatus) {
	t.Helper()
	cfg := validAgentConfig()
	cfg.Agent.FollowUpBuild = &types.FollowUpBuildConfig{Enabled: true, ImageName: "service", RegistryURL: "registry.example/service"}
	if err := validateJobConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.storage.StoreJob(&types.Job{ID: "job-1", Config: *cfg, Status: status, AgentJobID: "agent-job-1"}); err != nil {
		t.Fatal(err)
	}
}

func getStatus(t *testing.T, s *Server) types.GetStatusResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleGetStatus(rec, httptest.NewRequest(http.MethodPost, "/json/getStatus", strings.NewReader(`{"job_id":"job-1"}`)))
	var resp types.GetStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("status response %q: %v", rec.Body.String(), err)
	}
	return resp
}

func TestGetStatusSubmitsFollowUpBuildOnce(t *testing.T) {
	s, cluster := newFakeServer(t, "succeeded")
	storeAgentJob(t, s, types.StatusReviewing)

	first := getStatus(t, s)
	if first.Status != types.StatusSucceeded || first.FollowUpJobID == "" {
		t.Fatalf("status=%s follow-up=%q, want SUCCEEDED with a follow-up build", first.Status, first.FollowUpJobID)
	}
	second := getStatus(t, s)
	if second.FollowUpJobID != first.FollowUpJobID || cluster.builds() != 1 {
		t.Fatalf("second poll: follow-up=%q builds=%d, want the same single build", second.FollowUpJobID, cluster.builds())
	}
}

func TestChangesRequiredDoesNotSubmitFollowUpBuild(t *testing.T) {
	s, cluster := newFakeServer(t, types.AgentStatusChangesRequired)
	storeAgentJob(t, s, types.StatusReviewing)

	resp := getStatus(t, s)
	if resp.Status != types.StatusSucceeded || resp.FollowUpJobID != "" || cluster.builds() != 0 {
		t.Fatalf("status=%s follow-up=%q builds=%d, want SUCCEEDED and no build", resp.Status, resp.FollowUpJobID, cluster.builds())
	}
}

func TestFinishedJobKeepsItsStatus(t *testing.T) {
	s, cluster := newFakeServer(t, "succeeded")
	storeAgentJob(t, s, types.StatusFailed)

	if resp := getStatus(t, s); resp.Status != types.StatusFailed {
		t.Fatalf("status = %s, want FAILED", resp.Status)
	}
	stored, err := s.storage.GetJob("job-1")
	if err != nil || stored.Status != types.StatusFailed || cluster.builds() != 0 {
		t.Fatalf("stored=%+v err=%v builds=%d, want FAILED and no build", stored, err, cluster.builds())
	}
}

func TestAgentJobsCountTowardOwnerLimit(t *testing.T) {
	for _, status := range []types.JobStatus{types.StatusAgentRunning, types.StatusReviewing} {
		s, _ := newFakeServer(t, "succeeded")
		storeAgentJob(t, s, status)
		if err := s.checkOwnerBuildLimit("factory"); err == nil {
			t.Errorf("%s job did not count toward the owner limit", status)
		}
	}
	s, _ := newFakeServer(t, "succeeded")
	storeAgentJob(t, s, types.StatusSucceeded)
	if err := s.checkOwnerBuildLimit("factory"); err != nil {
		t.Errorf("finished job counted toward the owner limit: %v", err)
	}
}

func TestUnchangedRunningJobIsNotStoredAgain(t *testing.T) {
	s, cluster := newFakeServer(t, "succeeded")
	cluster.allocStatus = "running"
	cluster.agentLog = "JOBFORGE_PHASE AGENT_RUNNING\n"
	storeAgentJob(t, s, types.StatusAgentRunning)

	getStatus(t, s) // stores the first log lines
	writes := cluster.jobWrites
	getStatus(t, s)
	if cluster.jobWrites != writes {
		t.Errorf("a status request without changes wrote the job record %d times, want 0", cluster.jobWrites-writes)
	}

	cluster.agentLog += "JOBFORGE_PHASE REVIEWING\n"
	if resp := getStatus(t, s); resp.Status != types.StatusReviewing {
		t.Errorf("status = %s, want REVIEWING", resp.Status)
	}
	if stored, err := s.storage.GetJob("job-1"); err != nil || stored.Status != types.StatusReviewing || len(stored.Logs.Agent) != 2 {
		t.Errorf("stored job = %+v, err %v, want REVIEWING with 2 log lines", stored, err)
	}
}
