package storage

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"nomad-mcp-builder/pkg/types"
)

// consulMaxValueBytes is Consul's default limit for one KV value.
const consulMaxValueBytes = 512 * 1024

// fakeConsul serves the parts of the Consul KV API that ConsulStorage uses.
type fakeConsul struct {
	mu sync.Mutex
	kv map[string][]byte
}

func (f *fakeConsul) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key, isKV := strings.CutPrefix(r.URL.Path, "/v1/kv/")
	if !isKV {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch r.Method {
	case http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		if len(body) > consulMaxValueBytes {
			http.Error(w, "value exceeds the size limit", http.StatusRequestEntityTooLarge)
			return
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
}

func newTestStorage(t *testing.T) (*ConsulStorage, *fakeConsul) {
	t.Helper()
	consul := &fakeConsul{kv: map[string][]byte{}}
	ts := httptest.NewServer(consul)
	t.Cleanup(ts.Close)
	cs, err := NewConsulStorage(strings.TrimPrefix(ts.URL, "http://"), "", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	cs.logger.SetOutput(io.Discard)
	return cs, consul
}

func TestStoreJobBoundsLogs(t *testing.T) {
	cs, _ := newTestStorage(t)
	big := make([]string, 4000)
	for i := range big {
		big[i] = strings.Repeat("x", 100)
	}
	pythonOutput := append([]string{"=== Python Test Output (stdout) ==="}, big...)
	job := &types.Job{ID: "job-1", Status: types.StatusFailed, Logs: types.JobLogs{
		Build:   big,
		Test:    append(append([]string{}, big...), append(pythonOutput, "1 failed")...),
		Publish: []string{"pushed"},
	}}
	if err := cs.UpdateJob(job); err != nil {
		t.Fatalf("UpdateJob with oversize logs: %v", err)
	}
	if len(job.Logs.Build) != len(big) {
		t.Errorf("UpdateJob changed the caller's build log to %d lines, want %d", len(job.Logs.Build), len(big))
	}
	stored, err := cs.GetJob("job-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Logs.Build) == 0 || len(stored.Logs.Build) >= len(big) {
		t.Errorf("stored build log has %d lines, want a truncated log", len(stored.Logs.Build))
	}
	if len(stored.Logs.Publish) != 1 || stored.Logs.Publish[0] != "pushed" {
		t.Errorf("stored publish log = %q, want it unchanged", stored.Logs.Publish)
	}
	// handleGetLogs finds the CLI-reported output by this marker.
	test := strings.Join(stored.Logs.Test, "\n")
	for _, want := range []string{"=== Python Test Output (stdout) ===", "1 failed"} {
		if !strings.Contains(test, want) {
			t.Errorf("stored test log lost %q", want)
		}
	}
}

func TestGetActiveJobsForOwnerStatuses(t *testing.T) {
	wantActive := map[types.JobStatus]bool{
		types.StatusPending:         true,
		types.StatusBuilding:        true,
		types.StatusTesting:         true,
		types.StatusTestingExternal: true,
		types.StatusPublishing:      true,
		types.StatusAgentRunning:    true,
		types.StatusReviewing:       true,
		types.StatusSucceeded:       false,
		types.StatusFailed:          false,
	}
	cs, _ := newTestStorage(t)
	for status := range wantActive {
		for _, owner := range []string{"factory", "other"} {
			job := &types.Job{ID: owner + "-" + string(status), Status: status, Config: types.JobConfig{Owner: owner}}
			if err := cs.StoreJob(job); err != nil {
				t.Fatal(err)
			}
		}
	}

	active, err := cs.GetActiveJobsForOwner("factory")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]types.JobStatus{}
	for _, job := range active {
		got[job.JobID] = job.Status
	}
	for status, want := range wantActive {
		if _, ok := got["factory-"+string(status)]; ok != want {
			t.Errorf("GetActiveJobsForOwner(factory) lists the %s job = %t, want %t", status, ok, want)
		}
		if _, ok := got["other-"+string(status)]; ok {
			t.Errorf("GetActiveJobsForOwner(factory) lists the %s job of another owner", status)
		}
	}
}
