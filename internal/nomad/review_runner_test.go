package nomad

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"nomad-mcp-builder/pkg/types"
)

const finishedReview = `{"id":"r1","verdict":"Ready","findings_count":0,"s3_uri":"s3://my-reviews/jobforge/r1/"}`

// reviewRun is the setup and outcome of one review-runner.sh run. Git is real,
// behind a wrapper that records its arguments, and clones over HTTP. The
// sourced-review stub records its input and then runs the script in SR_STUB.
type reviewRun struct {
	root   string
	origin string
	out    string
	err    error
	result types.AgentResult
}

func (r *reviewRun) path(parts ...string) string {
	return filepath.Join(append([]string{r.root}, parts...)...)
}

func (r *reviewRun) read(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(r.path(name))
	if err != nil {
		t.Fatalf("%v\n%s", err, r.out)
	}
	return string(raw)
}

func (r *reviewRun) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// serveGit serves the origin repository. With a password, it wants basic auth.
func serveGit(t *testing.T, root, password string) string {
	t.Helper()
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	backend := filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git-http-backend is not installed")
	}
	handler := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, got, _ := r.BasicAuth(); password != "" && (user == "" || got != password) {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL + "/origin.git"
}

func runReview(t *testing.T, password string, extraEnv ...string) *reviewRun {
	t.Helper()
	if testing.Short() {
		t.Skip("runs real git over HTTP and the runner script")
	}
	for _, tool := range []string{"bash", "git", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	r := &reviewRun{root: t.TempDir()}
	r.origin = r.path("origin.git")
	for _, dir := range []string{"bin", "home", "work", "secrets"} {
		if err := os.Mkdir(r.path(dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"bin/git": "#!/bin/bash\necho \"$*\" >> \"$ROOT/git-args\"\nexec " + realGit + " \"$@\"\n",
		"bin/sourced-review": `#!/bin/bash
echo "$*" > "$ROOT/sr-args"
cp "$SOURCED_REVIEW_CONFIG" "$ROOT/sr-config.json"
while [ $# -gt 0 ]; do
  case "$1" in
    --repo) git -C "$2" log -1 --format=%s > "$ROOT/sr-head"; cp "$2/.git/config" "$ROOT/repo-git-config" ;;
    --context-file) cp "$2" "$ROOT/sr-note" ;;
    --artifact-dir) ARTIFACTS="$2" ;;
  esac
  shift
done
echo "review progress" >&2
eval "$SR_STUB"
`,
		"bin/gh":                      "#!/bin/bash\nexit 0\n",
		"secrets/sourced-review.json": `{"catalog_root":"/elsewhere","default_connection":"large {{ x }}"}`,
	} {
		if err := os.WriteFile(r.path(name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	r.git(t, "init", "-q", "--bare", "-b", "main", r.origin)
	seed := r.path("seed")
	r.git(t, "init", "-q", "-b", "main", seed)
	r.git(t, "-C", seed, "commit", "-q", "--allow-empty", "-m", "on main")
	r.git(t, "-C", seed, "checkout", "-q", "-b", "develop")
	r.git(t, "-C", seed, "checkout", "-q", "-b", "feature/one")
	r.git(t, "-C", seed, "commit", "-q", "--allow-empty", "-m", "tagged")
	r.git(t, "-C", seed, "tag", "v1")
	r.git(t, "-C", seed, "commit", "-q", "--allow-empty", "-m", "on feature")
	r.git(t, "-C", seed, "push", "-q", r.origin, "--all")
	r.git(t, "-C", seed, "push", "-q", r.origin, "--tags")
	r.git(t, "-C", seed, "checkout", "-q", "--detach", "main")
	r.git(t, "-C", seed, "commit", "-q", "--allow-empty", "-m", "pull request")
	r.git(t, "-C", seed, "push", "-q", r.origin, "HEAD:refs/pull/7/head")
	refs := r.git(t, "-C", r.origin, "for-each-ref")
	for i, entry := range extraEnv { // "$v1" stands for the tagged commit
		extraEnv[i] = strings.Replace(entry, "GIT_REF=$v1", "GIT_REF="+r.git(t, "-C", seed, "rev-parse", "v1"), 1)
	}

	cmd := exec.Command("bash", "scripts/review-runner.sh")
	cmd.Env = append([]string{
		"PATH=" + r.path("bin") + ":" + os.Getenv("PATH"),
		"HOME=" + r.path("home"),
		"ROOT=" + r.root,
		"JOBFORGE_WORK_DIR=" + r.path("work"),
		"NOMAD_SECRETS_DIR=" + r.path("secrets"),
		"JOB_ID=job-123",
		"REPO_URL=" + serveGit(t, r.root, password),
		"GIT_REF=feature/one", "REVIEW_BASE=", "NOTE_B64=", "REVIEW_PR_URL=",
		"PUBLISH_S3=s3://my-reviews/jobforge",
		"AGENT_TIMEOUT=60",
		"SR_STUB=echo '" + finishedReview + "'",
	}, extraEnv...)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // the watchdog signals the group
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	hung := time.AfterFunc(20*time.Second, func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	r.err = cmd.Wait()
	hung.Stop()
	r.out = output.String()

	if after := r.git(t, "-C", r.origin, "for-each-ref"); after != refs {
		t.Errorf("the review changed the repository from\n%s\nto\n%s", refs, after)
	}
	result, err := parseAgentResultFromLogs(strings.Split(r.out, "\n"))
	if err != nil || result == nil {
		t.Fatalf("no JOBFORGE_RESULT (%v, runner error %v):\n%s", err, r.err, r.out)
	}
	r.result = *result
	return r
}

func TestReviewRunnerReportsResult(t *testing.T) {
	for _, tt := range []struct {
		name, stub string
		want       types.AgentResult
	}{
		{"ready", "echo '" + finishedReview + "'",
			types.AgentResult{Status: "succeeded", RunID: "r1", Verdict: "Ready", S3URI: "s3://my-reviews/jobforge/r1/"}},
		{"changes_required_exits_2", `echo '{"id":"r2","verdict":"Changes required","findings_count":3,"s3_uri":"s3://my-reviews/jobforge/r2/"}'; exit 2`,
			types.AgentResult{Status: "succeeded", RunID: "r2", Verdict: "Changes required", FindingsCount: 3, S3URI: "s3://my-reviews/jobforge/r2/"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := runReview(t, "", "SR_STUB="+tt.stub)
			if diff := cmp.Diff(tt.want, r.result); r.err != nil || diff != "" {
				t.Errorf("error %v, result mismatch (-want +got):\n%s\n%s", r.err, diff, r.out)
			}
			if !strings.Contains(r.out, `"findings_count":`) || !strings.Contains(r.out, "review progress") {
				t.Errorf("output lacks the findings count or the review's progress:\n%s", r.out)
			}
			if phase := parseAgentPhaseFromLogs(strings.Split(r.out, "\n")); phase != types.StatusReviewing {
				t.Errorf("last phase = %q, want REVIEWING", phase)
			}
		})
	}
}

func TestReviewRunnerNamesTheFailedStep(t *testing.T) {
	for _, tt := range []struct {
		name string
		env  []string
		want string
	}{
		{"clone", []string{"REPO_URL=http://127.0.0.1:1/none.git"}, "clone failed"},
		{"git_ref", []string{"GIT_REF=no-such-branch"}, "checkout failed: git_ref no-such-branch"},
		{"base", []string{"REVIEW_BASE=no-such-base"}, "checkout failed: review.base no-such-base"},
		{"review", []string{"SR_STUB=exit 1"}, "review failed: sourced-review exited 1"},
		{"incomplete", []string{`SR_STUB=echo '{"id":"r1","s3_uri":null}'; exit 3`}, "review failed: sourced-review exited 3"},
		{"usage", []string{"SR_STUB=exit 127"}, "review failed: sourced-review exited 127"},
		{"no_json", []string{"SR_STUB=echo oops"}, "review failed: sourced-review printed no JSON result"},
		{"publish", []string{`SR_STUB=mkdir -p "$ARTIFACTS/r1"; touch "$ARTIFACTS/r1/round.json"; exit 1`}, "publish failed: sourced-review exited 1"},
		{"no_uri", []string{`SR_STUB=echo '{"id":"r1","verdict":"Ready","findings_count":0}'`}, "publish failed: sourced-review reported no S3 URI"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := runReview(t, "", tt.env...)
			if r.err == nil || r.result.Status != "failed" || !strings.HasPrefix(r.result.Error, tt.want) {
				t.Errorf("result = %+v, error %v, want a failure starting %q\n%s", r.result, r.err, tt.want, r.out)
			}
		})
	}
}

func TestReviewRunnerSourcedReviewArguments(t *testing.T) {
	r := runReview(t, "", "SOURCED_REVIEW_CATALOG_ROOT=/image/catalog",
		"NOTE_B64="+base64.StdEncoding.EncodeToString([]byte("Look at `retry` $HOME")))
	args := " " + strings.TrimSpace(r.read(t, "sr-args")) + " "
	for _, want := range []string{" run ", " --no-tui ", " --publish-s3 s3://my-reviews/jobforge ", " --on-failed-work proceed ",
		" --repo " + r.path("work", "repo") + " ", " --artifact-dir " + r.path("work", "artifacts") + " "} {
		if !strings.Contains(args, want) {
			t.Errorf("sourced-review arguments %q lack %q", args, want)
		}
	}
	if note := r.read(t, "sr-note"); note != "Look at `retry` $HOME" || strings.Contains(args, "--no-note") {
		t.Errorf("operator note = %q with arguments %q", note, args)
	}
	var config map[string]string
	if err := json.Unmarshal([]byte(r.read(t, "sr-config.json")), &config); err != nil {
		t.Fatal(err)
	}
	if config["catalog_root"] != "/image/catalog" || config["default_connection"] != "large {{ x }}" {
		t.Errorf("review config = %v, want the injected one with the image's catalog root", config)
	}

	r = runReview(t, "")
	if args := r.read(t, "sr-args"); !strings.Contains(args, "--no-note") || strings.Contains(args, "--context-file") {
		t.Errorf("arguments without an operator note = %q, want --no-note", args)
	}
	if config := r.read(t, "sr-config.json"); !strings.Contains(config, `"/opt/sourced-review"`) {
		t.Errorf("review config = %s, want the default catalog root", config)
	}
}

// sourced-review reviews the worktree of a local branch, or HEAD when detached.
func TestReviewRunnerRefs(t *testing.T) {
	for _, tt := range []struct{ name, ref, base, head, branch, wantBase string }{
		{"branch", "feature/one", "", "on feature", "feature/one", "origin/main"},
		{"full_branch_ref", "refs/heads/feature/one", "refs/heads/develop", "on feature", "feature/one", "origin/develop"},
		{"default_branch", "main", "develop", "on main", "main", "origin/develop"},
		{"head", "HEAD", "develop", "on main", "HEAD", "origin/develop"},
		{"head_base", "feature/one", "HEAD", "on feature", "feature/one", "origin/HEAD"},
		{"tag", "v1", "develop", "tagged", "HEAD", "origin/develop"},
		{"tag_base", "feature/one", "v1", "on feature", "feature/one", "v1"},
		{"commit", "$v1", "", "tagged", "HEAD", "origin/main"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env := []string{"GIT_REF=" + tt.ref, "REVIEW_BASE=" + tt.base}
			r := runReview(t, "", env...)
			if r.err != nil {
				t.Fatalf("%v\n%s", r.err, r.out)
			}
			if head := strings.TrimSpace(r.read(t, "sr-head")); head != tt.head {
				t.Errorf("reviewed commit %q, want %q", head, tt.head)
			}
			if args := r.read(t, "sr-args"); !strings.Contains(args, "--branch "+tt.branch+" --base "+tt.wantBase+" ") {
				t.Errorf("sourced-review arguments %q, want --branch %s --base %s", args, tt.branch, tt.wantBase)
			}
		})
	}
}

func TestReviewRunnerCredentials(t *testing.T) {
	const token = "to/k@n:1$x" // a URL or a shell would change it
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GITEA_TOKEN", "GIT_TOKEN", "GIT_PASSWORD"} {
		t.Run(name, func(t *testing.T) {
			r := runReview(t, token, name+"="+token, "GIT_USERNAME=someone")
			if r.err != nil {
				t.Fatalf("%v\n%s", r.err, r.out)
			}
			for place, text := range map[string]string{
				"output": r.out, "git arguments": r.read(t, "git-args"),
				".git/config": r.read(t, "repo-git-config"), "sourced-review arguments": r.read(t, "sr-args"),
			} {
				if strings.Contains(text, token) {
					t.Errorf("the token is in the %s:\n%s", place, text)
				}
			}
		})
	}
	if r := runReview(t, token); r.err == nil || !strings.HasPrefix(r.result.Error, "clone failed") {
		t.Errorf("private clone without a token: result %+v, error %v, want a failed clone", r.result, r.err)
	}
}

// A branch review needs no git token after the clone, unless the review config
// names its variable as a model credential.
func TestReviewRunnerDropsGitTokenAfterClone(t *testing.T) {
	const token = "to/k@n:1$x"
	const stub = `env > "$ROOT/sr-env"; echo '` + finishedReview + `'`
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GITEA_TOKEN", "GIT_TOKEN", "GIT_PASSWORD"} {
		t.Run(name, func(t *testing.T) {
			r := runReview(t, token, name+"="+token, "AWS_ACCESS_KEY_ID=s3-key", "SR_STUB="+stub)
			if r.err != nil {
				t.Fatalf("%v\n%s", r.err, r.out)
			}
			env := r.read(t, "sr-env")
			if strings.Contains(env, token) {
				t.Errorf("sourced-review's environment has the git token in %s", name)
			}
			if !strings.Contains(env, "AWS_ACCESS_KEY_ID=s3-key\n") {
				t.Error("sourced-review's environment lacks the S3 key")
			}
		})
	}
	t.Run("model credential", func(t *testing.T) {
		secrets := t.TempDir()
		config := `{"connections":{"primary":{"provider":"openai","credential_env":"GITHUB_TOKEN"}}}`
		if err := os.WriteFile(filepath.Join(secrets, "sourced-review.json"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		r := runReview(t, token, "GH_TOKEN="+token, "GITHUB_TOKEN=model-key", "NOMAD_SECRETS_DIR="+secrets, "SR_STUB="+stub)
		if r.err != nil {
			t.Fatalf("%v\n%s", r.err, r.out)
		}
		if env := r.read(t, "sr-env"); !strings.Contains(env, "GITHUB_TOKEN=model-key\n") || strings.Contains(env, token) {
			t.Error("sourced-review's environment must have the model credential and not the git token")
		}
	})
}

func TestReviewRunnerStopsAtTimeout(t *testing.T) {
	start := time.Now()
	r := runReview(t, "", "AGENT_TIMEOUT=2", "SR_STUB=sleep 30")
	if r.err == nil || r.result.Status != "failed" || !strings.HasPrefix(r.result.Error, "review stopped") {
		t.Errorf("result = %+v, error %v, want a review stopped at the timeout\n%s", r.result, r.err, r.out)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("the runner took %s to stop", took)
	}
}

// A setup failure stops the watchdog right after it started. The watchdog must not
// run the runner's exit trap and print a second result, which would replace the
// error. That is a race, so many runs compete for the CPU.
func TestReviewRunnerPrintsOneResult(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the runner script many times")
	}
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	tools := t.TempDir()
	if err := os.WriteFile(filepath.Join(tools, "gh"), []byte("#!/bin/bash\n"), 0o755); err != nil {
		t.Fatalf("write the gh stub: %v", err)
	}
	const runs = 200
	outputs := make(chan string, runs)
	slots := make(chan struct{}, 4*runtime.NumCPU())
	for range runs {
		go func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			cmd := exec.Command("bash", "scripts/review-runner.sh")
			cmd.Env = []string{
				"PATH=" + tools + ":" + os.Getenv("PATH"), "JOBFORGE_WORK_DIR=" + tools, "AGENT_TIMEOUT=5",
				"JOB_ID=job-123", "REPO_URL=https://github.com/example/service.git", "GIT_REF=pull/7/head",
				"REVIEW_PR_URL=https://github.com/example/service/pull/7",
			}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // the watchdog signals the group
			out, err := cmd.CombinedOutput()
			if err == nil {
				out = append(out, "the runner exited 0"...)
			}
			outputs <- string(out)
		}()
	}
	bad := 0
	var example string
	for range runs {
		out := <-outputs
		if strings.Count(out, "JOBFORGE_RESULT ") != 1 || !strings.Contains(out, `"error":"setup failed: `) || strings.Contains(out, "exited 0") {
			bad, example = bad+1, out
		}
	}
	if bad > 0 {
		t.Errorf("%d of %d runs did not fail with one result that has the error, for example:\n%s", bad, runs, example)
	}
}

// sourced-review fetches the pull request's commits itself, from the clone URL
// that the GitHub API reports, and calls gh.
func TestReviewRunnerPullRequest(t *testing.T) {
	const token = "to/k@n:1$x"
	const prURL = "https://github.com/example/service/pull/7"
	const stub = `printenv GH_TOKEN > "$ROOT/sr-gh-token"
git -C "$ROOT/work/repo" fetch -q --no-tags -- "$REPO_URL" refs/pull/7/head:refs/sourced-review/x/head || exit 1
git -C "$ROOT/work/repo" log -1 --format=%s refs/sourced-review/x/head > "$ROOT/sr-head"
echo '` + finishedReview + `'`
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GIT_TOKEN", "GIT_PASSWORD"} {
		t.Run(name, func(t *testing.T) {
			r := runReview(t, token, name+"="+token, "REVIEW_PR_URL="+prURL, "GIT_REF=pull/7/head", "SR_STUB="+stub)
			if r.err != nil || r.result.S3URI == "" {
				t.Fatalf("result %+v, error %v\n%s", r.result, r.err, r.out)
			}
			if head := strings.TrimSpace(r.read(t, "sr-head")); head != "pull request" {
				t.Errorf("fetched commit %q, want the pull request's", head)
			}
			if got := strings.TrimSpace(r.read(t, "sr-gh-token")); got != token {
				t.Errorf("GH_TOKEN = %q, want the job's token", got)
			}
			args := r.read(t, "sr-args")
			if !strings.Contains(args, " --pr "+prURL+" --source published ") || strings.Contains(args, "--branch") || strings.Contains(args, "--base") {
				t.Errorf("sourced-review arguments = %q, want the published pull request", args)
			}
			for place, text := range map[string]string{
				"output": r.out, "git arguments": r.read(t, "git-args"),
				".git/config": r.read(t, "repo-git-config"), "sourced-review arguments": args,
			} {
				if strings.Contains(text, token) {
					t.Errorf("the token is in the %s:\n%s", place, text)
				}
			}
		})
	}

	t.Run("no token", func(t *testing.T) {
		r := runReview(t, "", "REVIEW_PR_URL="+prURL)
		if r.err == nil || !strings.Contains(r.result.Error, "no GitHub token") {
			t.Errorf("result = %+v, error %v, want a failure about the token\n%s", r.result, r.err, r.out)
		}
	})
	t.Run("no gh", func(t *testing.T) {
		tools := t.TempDir() // a PATH without the developer's gh
		for _, tool := range []string{"jq", "sleep", "cat", "git"} {
			path, err := exec.LookPath(tool)
			if err != nil {
				t.Skipf("%s is not installed", tool)
			}
			if err := os.Symlink(path, filepath.Join(tools, tool)); err != nil {
				t.Fatal(err)
			}
		}
		r := runReview(t, "", "REVIEW_PR_URL="+prURL, "GH_TOKEN="+token, "PATH="+tools)
		if r.err == nil || !strings.Contains(r.result.Error, "no gh") {
			t.Errorf("result = %+v, error %v, want a failure about gh\n%s", r.result, r.err, r.out)
		}
	})
}
