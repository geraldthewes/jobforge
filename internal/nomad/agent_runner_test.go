package nomad

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunnerNormalizesGoDurations(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	if _, err := exec.LookPath("timeout"); err != nil {
		t.Skip("GNU timeout is not installed")
	}
	script := `
set -euo pipefail
eval "$(sed -n '/^normalize_gnu_interval()/,/^}/p' scripts/agent-runner.sh)"
[ "$(normalize_gnu_interval 20m0s)" = 1200 ]
[ "$(normalize_gnu_interval 1h0m0s)" = 3600 ]
[ "$(normalize_gnu_interval 1h30m0s)" = 5400 ]
[ "$(normalize_gnu_interval 20m)" = 20m ]
[ "$(normalize_gnu_interval 1200)" = 1200 ]
timeout --signal=TERM "$(normalize_gnu_interval 20m0s)" true
timeout --signal=TERM "$(normalize_gnu_interval 1h0m0s)" true
`
	cmd := exec.Command(bash, "-c", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("normalize: %v\n%s", err, out)
	}
}

func TestRunnerEmitsResultOnTerm(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not installed")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	stub := "#!/bin/bash\nif [ \"$1\" = clone ]; then\n  mkdir -p \"${@: -1}\"\n  sleep 30\nfi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "scripts/agent-runner.sh")
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	cmd.Env = []string{
		"PATH=" + binDir + ":" + os.Getenv("PATH"),
		"HOME=" + home,
		"JOBFORGE_ALLOC_DIR=" + filepath.Join(root, "alloc"),
		"JOBFORGE_WORK_DIR=" + filepath.Join(root, "work"),
		"GH_TOKEN=test-token",
		"JOB_ID=job-123",
		"REPO_URL=https://github.com/example/service.git",
		"GIT_REF=main",
		"OUTPUT_PROVIDER=github",
		"TOKEN_ENV=GH_TOKEN",
		"BASE_BRANCH=main",
		"BRANCH_PREFIX=agent/",
		"STEP_TIMEOUT=20m0s",
		"AGENT_TIMEOUT=1",
		"SR_PROVIDER=anthropic",
		"SR_MODEL=test-model",
		"SR_CREDENTIAL_ENV=ANTHROPIC_API_KEY",
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(6 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		err = <-done
		t.Fatalf("runner did not exit after SIGTERM:\n%s", output.String())
	}
	text := output.String()
	if !strings.Contains(text, "AGENT_TIMEOUT 1 exceeded") {
		t.Fatalf("watchdog did not fire (err=%v):\n%s", err, text)
	}
	if !strings.Contains(text, "JOBFORGE_RESULT") || !strings.Contains(text, `"status":"failed"`) {
		t.Fatalf("runner output missing failed JOBFORGE_RESULT (err=%v):\n%s", err, text)
	}
}
