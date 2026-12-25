package nomad

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nomad-mcp-builder/internal/githost"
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
		t.Fatalf("runner did not exit after SIGTERM (err=%v):\n%s", err, output.String())
	}
	text := output.String()
	if !strings.Contains(text, "AGENT_TIMEOUT 1 exceeded") {
		t.Errorf("watchdog did not fire (err=%v):\n%s", err, text)
	}
	if !strings.Contains(text, "JOBFORGE_RESULT") || !strings.Contains(text, `"status":"failed"`) {
		t.Errorf("runner output missing failed JOBFORGE_RESULT (err=%v):\n%s", err, text)
	}
}

// runPipeline runs the whole runner script and expects it to succeed. It returns
// the runner output, the pull request payload, and the files on the pushed branch.
func runPipeline(t *testing.T, task, verdict string, extraEnv ...string) (string, map[string]string, string) {
	t.Helper()
	root, out, err := execRunner(t, task, verdict, extraEnv...)
	if err != nil {
		t.Fatalf("runner: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(filepath.Join(root, "payload.json"))
	if err != nil {
		t.Fatalf("no pull request was sent: %v\n%s", err, out)
	}
	var payload map[string]string
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	files, err := exec.Command("git", "--git-dir", filepath.Join(root, "origin.git"), "ls-tree", "--name-only", "agent/jobforge-job-123").CombinedOutput()
	if err != nil {
		t.Fatalf("git ls-tree: %v\n%s", err, files)
	}
	return out, payload, string(files)
}

// execRunner runs the runner script against a local repository. Git is real;
// opencode, sourced-review, and curl are stubs. The clone only works when the
// script builds the same URL as githost.AuthenticatedCloneURL. It returns the
// temporary directory, the runner output, and the runner's error.
func execRunner(t *testing.T, task, verdict string, extraEnv ...string) (string, string, error) {
	t.Helper()
	for _, tool := range []string{"bash", "git", "jq", "python3", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	root := t.TempDir()
	path := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	for _, dir := range []string{"bin", "home"} {
		if err := os.MkdirAll(path(dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stubs := map[string]string{
		"opencode": `echo change >> "$REPO/change.txt"
case "$*" in *fix-prompt*) echo "F1 is intentional" > "$REPO/.jobforge-fix-notes.md" ;; esac`,
		"sourced-review": `case "$1" in
configure) echo "configure args: $*" ;;
catalog) echo "The active catalog is not in the repository" >&2; exit 1 ;;
run)
  [ ! -f "$SOURCED_REVIEW_CONFIG" ] || jq -r '"review config: \(.marker) \(.catalog_root)"' "$SOURCED_REVIEW_CONFIG" >&2
  mkdir -p "$REPO/.git/sourced-review/r1"
  echo '{"state":{"synthesis":{"candidates":[{"disposition":"confirmed","severity":"high"}]}},"gaps":["tests: CI was not checked"]}' > "$REPO/.git/sourced-review/r1/report.json"
  printf '{"id":"r1","verdict":"%s"}' "$VERDICT" ;;
esac`,
		"curl": `[ -z "$CURL_ARGS" ] || printf '%s\n' "$@" > "$CURL_ARGS"
while [ $# -gt 0 ]; do
  case "$1" in
    -o) printf '%s' "$PR_RESPONSE" > "$2" ;;
    --data) printf '%s' "$2" > "$PAYLOAD" ;;
  esac
  shift
done
printf 201`,
	}
	for name, body := range stubs {
		if err := os.WriteFile(path("bin", name), []byte("#!/bin/bash\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(path("home", ".config", "sourced-review"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path("home", ".config", "sourced-review", "config.json"), []byte(`{"marker":"large","catalog_root":"/elsewhere"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	env := append([]string{
		"PATH=" + path("bin") + ":" + os.Getenv("PATH"),
		"HOME=" + path("home"),
		"JOBFORGE_ALLOC_DIR=" + path("alloc"),
		"JOBFORGE_WORK_DIR=" + path("work"),
		"REPO=" + path("work", "repo"),
		"PAYLOAD=" + path("payload.json"),
		`PR_RESPONSE={"html_url":"https://example.test/pull/1"}`,
		"VERDICT=" + verdict,
		"TASK_B64=" + base64.StdEncoding.EncodeToString([]byte(task)),
		"GH_TOKEN=test-token", "TOKEN_ENV=GH_TOKEN", "JOB_ID=job-123",
		"REPO_URL=https://github.com/example/service.git", "REPO_OWNER=example", "REPO_NAME=service",
		"GIT_REF=main", "BASE_BRANCH=main", "BRANCH_PREFIX=agent/", "OUTPUT_PROVIDER=github",
		"SR_PROVIDER=anthropic", "SR_MODEL=m", "SR_CREDENTIAL_ENV=K", "SR_CATALOG=/opt/sourced-review",
		"STEP_TIMEOUT=20",
	}, extraEnv...)
	value := map[string]string{}
	for _, entry := range env {
		name, v, _ := strings.Cut(entry, "=")
		value[name] = v
	}
	cloneURL, err := githost.AuthenticatedCloneURL(githost.Provider(value["OUTPUT_PROVIDER"]), value["REPO_URL"], value[value["TOKEN_ENV"]])
	if err != nil {
		t.Fatal(err)
	}
	gitconfig := "[url \"" + path("origin.git") + "\"]\n\tinsteadOf = " + cloneURL + "\n"
	if err := os.WriteFile(path("home", ".gitconfig"), []byte(gitconfig), 0o644); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "--bare", "-b", "main", path("origin.git"))
	git("init", "-q", "-b", "main", path("seed"))
	git("-C", path("seed"), "commit", "-q", "--allow-empty", "-m", "init")
	git("-C", path("seed"), "push", "-q", path("origin.git"), "main")

	cmd := exec.Command("bash", "scripts/agent-runner.sh")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return root, string(out), err
}

func TestRunnerPullRequestTitleComesFromTask(t *testing.T) {
	for _, tt := range []struct{ name, task, want string }{
		{"first_line", "Add a /health endpoint\nand a test", "jobforge: Add a /health endpoint"},
		{"heading_after_blank_lines", "\r\n\n##  Fix login \r\n\nDetails", "jobforge: Fix login "},
		{"long_line_is_cut", strings.Repeat("é", 100), "jobforge: " + strings.Repeat("é", 72)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// The stub repository has no review catalog, so this also covers
			// skipping the trust step.
			_, payload, _ := runPipeline(t, tt.task, "Ready")
			if payload["title"] != tt.want {
				t.Errorf("title for task %q = %q, want %q", tt.task, payload["title"], tt.want)
			}
		})
	}
}

func TestRunnerKeepsFixNotesOutOfCommits(t *testing.T) {
	out, payload, files := runPipeline(t, "Add a thing", "Changes required")
	if !strings.Contains(out, `"status":"changes_required"`) {
		t.Errorf("result does not report changes_required:\n%s", out)
	}
	if strings.TrimSpace(files) != "change.txt" {
		t.Errorf("pushed files = %q, want only change.txt", files)
	}
	if !strings.Contains(payload["body"], "F1 is intentional") {
		t.Errorf("pull request body is missing the fix notes:\n%s", payload["body"])
	}
}

func TestRunnerReviewConfig(t *testing.T) {
	out, _, _ := runPipeline(t, "Add a thing", "Ready")
	if !strings.Contains(out, "configure args: configure --provider anthropic") {
		t.Errorf("review.connection was not passed to sourced-review configure:\n%s", out)
	}
	out, _, _ = runPipeline(t, "Add a thing", "Ready", "SR_PROVIDER=")
	if strings.Contains(out, "configure args:") {
		t.Errorf("configure ran without a review.connection:\n%s", out)
	}
	if !strings.Contains(out, "review config: large /opt/sourced-review") {
		t.Errorf("the image's review config was not used:\n%s", out)
	}
}

func TestRunnerExplainsInsufficientEvidence(t *testing.T) {
	out, payload, _ := runPipeline(t, "Add a thing", "Insufficient evidence", "SR_ON_INSUFFICIENT=warn")
	if !strings.Contains(out, "  - tests: CI was not checked") {
		t.Errorf("the log does not say why evidence was insufficient:\n%s", out)
	}
	if !strings.Contains(payload["body"], "Verdict: Insufficient evidence") {
		t.Errorf("pull request body does not show the verdict:\n%s", payload["body"])
	}
}

func TestRunnerOpensGiteaPullRequest(t *testing.T) {
	for name, apiURL := range map[string]string{
		"server_root":    "https://gitea.example.com",
		"trailing_slash": "https://gitea.example.com/",
		"api_suffix":     "https://gitea.example.com/api/v1",
	} {
		t.Run(name, func(t *testing.T) {
			argsFile := filepath.Join(t.TempDir(), "curl-args")
			_, payload, _ := runPipeline(t, "Add a thing", "Ready",
				"OUTPUT_PROVIDER=gitea", "API_URL="+apiURL, "REPO_URL=https://gitea.example.com/example/service.git",
				"TOKEN_ENV=GITEA_TOKEN", "GITEA_TOKEN=test-token", "GH_TOKEN=", "CURL_ARGS="+argsFile)
			raw, err := os.ReadFile(argsFile)
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(string(raw), "\n")
			for _, want := range []string{
				"https://gitea.example.com/api/v1/repos/example/service/pulls",
				"Authorization: token test-token",
				"Accept: application/json",
			} {
				if !slices.Contains(args, want) {
					t.Errorf("API_URL=%s: curl arguments %q do not contain %q", apiURL, args, want)
				}
			}
			if payload["base"] != "main" || payload["head"] != "agent/jobforge-job-123" {
				t.Errorf("API_URL=%s: pull request payload = %q, want base main and head agent/jobforge-job-123", apiURL, payload)
			}
		})
	}
}

// The script and internal/githost implement the same rules twice. A failing
// clone here means that they build different authenticated URLs.
func TestRunnerMatchesGithost(t *testing.T) {
	for _, tt := range []struct {
		name, provider, apiURL, repoURL, response string
	}{
		{"github", "github", "", "https://github.com/example/service.git",
			`{"url":"https://api.github.com/repos/example/service/pulls/7","html_url":"https://github.com/example/service/pull/7"}`},
		{"github_enterprise", "github", "https://ghe.example.com/api/v3/", "https://ghe.example.com/example/service.git",
			`{"html_url":"https://ghe.example.com/example/service/pull/7"}`},
		{"gitea", "gitea", "https://gitea.example.com/api/v1/", "https://gitea.example.com:3000/org/team/service.git",
			`{"url":"https://gitea.example.com/org/team/service/pulls/7"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const token = "to/k@n:1" // needs escaping in a URL
			repo, err := githost.ParseRepoURL(tt.repoURL)
			if err != nil {
				t.Fatal(err)
			}
			argsFile := filepath.Join(t.TempDir(), "curl-args")
			out, payload, _ := runPipeline(t, "Add a thing", "Ready",
				"OUTPUT_PROVIDER="+tt.provider, "API_URL="+tt.apiURL, "REPO_URL="+tt.repoURL,
				"REPO_OWNER="+repo.EscapedOwner(), "REPO_NAME="+repo.EscapedName(),
				"GH_TOKEN="+token, "CURL_ARGS="+argsFile, "PR_RESPONSE="+tt.response)

			want, err := githost.CreatePullRequest(githost.Provider(tt.provider), tt.apiURL, token, repo, githost.PullRequest{
				Title: payload["title"], Body: payload["body"], Head: payload["head"], Base: payload["base"],
			})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(argsFile)
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(string(raw), "\n")
			wantArgs := []string{want.Method, want.URL}
			for name, value := range want.Headers {
				wantArgs = append(wantArgs, name+": "+value)
			}
			for _, arg := range wantArgs {
				if !slices.Contains(args, arg) {
					t.Errorf("curl arguments %q do not contain %q", args, arg)
				}
			}

			prURL, err := githost.DecodePullRequestURL([]byte(tt.response))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, `"pr_url":"`+prURL+`"`) {
				t.Errorf("runner result does not report pr_url %q:\n%s", prURL, out)
			}
		})
	}
}

func TestRunnerRejectsGiteaWithoutAPIURL(t *testing.T) {
	root, out, err := execRunner(t, "Add a thing", "Ready", "OUTPUT_PROVIDER=gitea", "API_URL=")
	if err == nil || !strings.Contains(out, "gitea api_url is required") {
		t.Errorf("runner error = %v, want a failure that names api_url:\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, "payload.json")); err == nil {
		t.Error("a pull request was sent without an api_url")
	}
}
