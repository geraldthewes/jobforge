package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"nomad-mcp-builder/pkg/client"
	"nomad-mcp-builder/pkg/types"
)

func TestHandleGetLogsPhase(t *testing.T) {
	var got *types.GetLogsRequest
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = &types.GetLogsRequest{}
		if err := json.NewDecoder(r.Body).Decode(got); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
		if err := json.NewEncoder(w).Encode(types.GetLogsResponse{JobID: got.JobID}); err != nil {
			t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
		}
	}))
	defer ts.Close()
	c := client.NewClient(ts.URL)

	for _, phase := range []string{"build", "test", "publish", "agent"} {
		for name, args := range map[string][]string{
			"flag":       {"--phase", phase, "job-1"},
			"equals":     {"--phase=" + phase, "job-1"},
			"positional": {"job-1", phase},
		} {
			t.Run(phase+"_"+name, func(t *testing.T) {
				got = nil
				if err := handleGetLogs(c, args); err != nil {
					t.Fatalf("handleGetLogs(%q): %v", args, err)
				}
				if got == nil || got.JobID != "job-1" || got.Phase != phase {
					t.Errorf("handleGetLogs(%q) requested %+v, want job-1 and phase %s", args, got, phase)
				}
			})
		}
	}

	want := "invalid phase: agnet (must be build, test, publish, or agent)"
	for name, args := range map[string][]string{
		"invalid_flag":   {"--phase", "agnet", "job-1"},
		"invalid_equals": {"--phase=agnet", "job-1"},
	} {
		t.Run(name, func(t *testing.T) {
			got = nil
			if err := handleGetLogs(c, args); err == nil || err.Error() != want {
				t.Errorf("handleGetLogs(%q) = %v, want %q", args, err, want)
			}
			if got != nil {
				t.Errorf("handleGetLogs(%q) sent a request for an invalid phase", args)
			}
		})
	}
}
