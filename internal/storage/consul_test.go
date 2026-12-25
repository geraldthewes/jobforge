package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sirupsen/logrus"

	"nomad-mcp-builder/pkg/types"
)

// consulMaxValueBytes is Consul's default limit for one KV value.
const consulMaxValueBytes = 512 * 1024

type fakePair struct {
	Key     string
	Value   []byte
	Session string `json:",omitempty"`
}

// fakeConsul serves the parts of the Consul KV and session APIs that
// ConsulStorage uses.
type fakeConsul struct {
	t        *testing.T
	mu       sync.Mutex
	kv       map[string]fakePair
	sessions int
	jobReads int // reads of single job records
}

func (f *fakeConsul) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(v any) {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			f.t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
	}
	if r.URL.Path == "/v1/session/create" {
		f.sessions++
		reply(map[string]string{"ID": fmt.Sprintf("session-%d", f.sessions)})
		return
	}
	if session, ok := strings.CutPrefix(r.URL.Path, "/v1/session/destroy/"); ok {
		for key, pair := range f.kv {
			if pair.Session == session {
				pair.Session = ""
				f.kv[key] = pair
			}
		}
		reply(true)
		return
	}
	key, isKV := strings.CutPrefix(r.URL.Path, "/v1/kv/")
	if !isKV {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch r.Method {
	case http.MethodPut:
		body, err := io.ReadAll(r.Body)
		if err != nil {
			f.t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(body) > consulMaxValueBytes {
			http.Error(w, "value exceeds the size limit", http.StatusRequestEntityTooLarge)
			return
		}
		pair := fakePair{Key: key, Value: body, Session: f.kv[key].Session}
		if session := r.URL.Query().Get("acquire"); session != "" {
			if pair.Session != "" && pair.Session != session {
				reply(false)
				return
			}
			pair.Session = session
		}
		if session := r.URL.Query().Get("release"); session != "" {
			if pair.Session != session {
				reply(false)
				return
			}
			pair.Session = ""
		}
		f.kv[key] = pair
		reply(true)
	case http.MethodDelete:
		delete(f.kv, key)
		reply(true)
	default:
		if strings.HasPrefix(key, "test/jobs/") && !r.URL.Query().Has("recurse") {
			f.jobReads++
		}
		pairs := []fakePair{}
		for k, pair := range f.kv {
			if k == key || (r.URL.Query().Has("recurse") && strings.HasPrefix(k, key)) {
				pairs = append(pairs, pair)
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
	consul := &fakeConsul{t: t, kv: map[string]fakePair{}}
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

func TestSetConfigurationDoesNotLogTheValue(t *testing.T) {
	cs, consul := newTestStorage(t)
	var logs bytes.Buffer
	cs.logger.SetOutput(&logs)
	cs.logger.SetLevel(logrus.DebugLevel)
	if err := cs.SetConfiguration("api_token", "s3cret"); err != nil {
		t.Fatal(err)
	}
	if got := string(consul.kv["test/config/api_token"].Value); got != "s3cret" {
		t.Errorf("stored value = %q, want s3cret", got)
	}
	if !strings.Contains(logs.String(), "api_token") || strings.Contains(logs.String(), "s3cret") {
		t.Errorf("log = %q, want the key without the value", logs.String())
	}
}

func activeJobIDs(t *testing.T, cs *ConsulStorage) []string {
	t.Helper()
	ids, err := cs.ListActiveJobs()
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	return ids
}

func TestActiveJobIndexSkipsFinishedJobs(t *testing.T) {
	cs, consul := newTestStorage(t)
	for id, owner := range map[string]string{"running": "factory", "finished": "factory", "deleted": "factory", "other": "other"} {
		if err := cs.StoreJob(&types.Job{ID: id, Status: types.StatusAgentRunning, Config: types.JobConfig{Owner: owner}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := cs.UpdateJob(&types.Job{ID: "finished", Status: types.StatusSucceeded, Config: types.JobConfig{Owner: "factory"}}); err != nil {
		t.Fatal(err)
	}
	if err := cs.DeleteJob("deleted"); err != nil {
		t.Fatal(err)
	}
	if got, want := activeJobIDs(t, cs), []string{"other", "running"}; !slices.Equal(got, want) {
		t.Errorf("ListActiveJobs() = %q, want %q", got, want)
	}

	consul.jobReads = 0
	active, err := cs.GetActiveJobsForOwner("factory")
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].JobID != "running" {
		t.Errorf("GetActiveJobsForOwner(factory) = %+v, want only the running job", active)
	}
	if consul.jobReads != 1 {
		t.Errorf("GetActiveJobsForOwner(factory) read %d job records, want 1", consul.jobReads)
	}
}

func TestRebuildActiveJobIndex(t *testing.T) {
	cs, consul := newTestStorage(t)
	for id, status := range map[string]types.JobStatus{"running": types.StatusReviewing, "finished": types.StatusSucceeded} {
		if err := cs.StoreJob(&types.Job{ID: id, Status: status, Config: types.JobConfig{Owner: "factory"}}); err != nil {
			t.Fatal(err)
		}
	}
	// A job from before the index existed, and entries left by failed deletes.
	delete(consul.kv, "test/active/running")
	for _, id := range []string{"finished", "missing"} {
		key := "test/active/" + id
		consul.kv[key] = fakePair{Key: key, Value: []byte("factory")}
	}

	if err := cs.RebuildActiveJobIndex(); err != nil {
		t.Fatal(err)
	}
	if got, want := activeJobIDs(t, cs), []string{"running"}; !slices.Equal(got, want) {
		t.Errorf("ListActiveJobs() after a rebuild = %q, want %q", got, want)
	}
}

func TestRebuildActiveJobIndexReturnsGetJobError(t *testing.T) {
	cs, consul := newTestStorage(t)
	if err := cs.StoreJob(&types.Job{ID: "running", Status: types.StatusReviewing, Config: types.JobConfig{Owner: "factory"}}); err != nil {
		t.Fatal(err)
	}
	key := "test/jobs/running"
	consul.kv[key] = fakePair{Key: key, Value: []byte("{")}
	if err := cs.RebuildActiveJobIndex(); err == nil {
		t.Fatal("RebuildActiveJobIndex() = nil, want an error when a stored job cannot be read")
	}
}

func acquireAgentLock(t *testing.T, cs *ConsulStorage, lockKey, jobID string) string {
	t.Helper()
	session, err := cs.AcquireLockWithMetadata(lockKey, time.Hour, &types.LockMetadata{JobID: jobID, Owner: "factory", ImageName: "agent"})
	if err != nil {
		t.Fatalf("AcquireLockWithMetadata(%s): %v", lockKey, err)
	}
	return session
}

func lockKeys(t *testing.T, cs *ConsulStorage) []string {
	t.Helper()
	locks, err := cs.ListLocks()
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for _, lock := range locks {
		keys = append(keys, lock.LockKey)
	}
	slices.Sort(keys)
	return keys
}

func TestAgentLockAcquireAndRelease(t *testing.T) {
	cs, _ := newTestStorage(t)
	session := acquireAgentLock(t, cs, "agent-repo-main", "job-1")

	if _, err := cs.AcquireLockWithMetadata("agent-repo-main", time.Hour, &types.LockMetadata{JobID: "job-2"}); err == nil {
		t.Error("AcquireLockWithMetadata on a held lock returned no error")
	}
	if err := cs.ReleaseLock("agent-repo-main", session); err != nil {
		t.Errorf("ReleaseLock: %v", err)
	}
	// Another job can take the lock now.
	acquireAgentLock(t, cs, "agent-repo-main", "job-2")
}

func TestForceReleaseLock(t *testing.T) {
	cs, _ := newTestStorage(t)
	acquireAgentLock(t, cs, "agent-repo-main", "job-1")

	if err := cs.ForceReleaseLock("agent-repo-main"); err != nil {
		t.Errorf("ForceReleaseLock on a held lock: %v", err)
	}
	if keys := lockKeys(t, cs); len(keys) != 0 {
		t.Errorf("locks after a forced release = %q, want none", keys)
	}
	if err := cs.ForceReleaseLock("agent-repo-main"); err == nil {
		t.Error("ForceReleaseLock on a missing lock returned no error")
	}
}

func TestCleanupStaleLocks(t *testing.T) {
	cs, _ := newTestStorage(t)
	for jobID, status := range map[string]types.JobStatus{
		"running":   types.StatusAgentRunning,
		"reviewing": types.StatusReviewing,
		"succeeded": types.StatusSucceeded,
		"failed":    types.StatusFailed,
	} {
		if err := cs.StoreJob(&types.Job{ID: jobID, Status: status}); err != nil {
			t.Fatal(err)
		}
		acquireAgentLock(t, cs, "agent-"+jobID, jobID)
	}
	acquireAgentLock(t, cs, "agent-missing", "missing")

	cleaned, err := cs.CleanupStaleLocks()
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(cleaned)
	if want := []string{"agent-failed", "agent-missing", "agent-succeeded"}; !slices.Equal(cleaned, want) {
		t.Errorf("CleanupStaleLocks() = %q, want %q", cleaned, want)
	}
	if got, want := lockKeys(t, cs), []string{"agent-reviewing", "agent-running"}; !slices.Equal(got, want) {
		t.Errorf("locks after cleanup = %q, want %q", got, want)
	}
}
