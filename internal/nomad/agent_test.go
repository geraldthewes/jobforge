package nomad

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/sirupsen/logrus"

	"nomad-mcp-builder/internal/config"
	"nomad-mcp-builder/pkg/types"
)

func TestCreateAgentJobSpec(t *testing.T) {
	nc := testNomadClient()
	job := &types.Job{
		ID: "job-123",
		Config: types.JobConfig{
			Kind:               types.JobKindAgent,
			Owner:              "factory",
			RepoURL:            "https://github.com/example/service.git",
			GitRef:             "main",
			GitCredentialsPath: "secret/data/git",
			Agent: &types.AgentConfig{
				Task:  "Add a health endpoint.",
				Image: "registry.example/jobforge-agent:latest",
				Model: "anthropic/claude-sonnet-4-5",
				VaultSecrets: []types.VaultSecret{{
					Path:   "secret/data/llm",
					Fields: map[string]string{"api_key": "ANTHROPIC_API_KEY"},
				}},
				VaultPolicies: []string{"nomad-agent"},
				FollowUpBuild: &types.FollowUpBuildConfig{
					Enabled:        true,
					DockerfilePath: "Dockerfile",
					ImageName:      "service",
					RegistryURL:    "registry.example/service",
				},
			},
			Review: &types.ReviewConfig{
				Connection: types.ReviewConnection{
					Provider:      "anthropic",
					Model:         "claude-sonnet-4-5",
					CredentialEnv: "ANTHROPIC_API_KEY",
				},
			},
			Output: &types.OutputConfig{Provider: "github", BaseBranch: "main"},
		},
	}

	spec, err := nc.createAgentJobSpec(job)
	if err != nil {
		t.Fatal(err)
	}
	task := spec.TaskGroups[0].Tasks[0]
	if task.Driver != "docker" {
		t.Errorf("driver = %q, want docker", task.Driver)
	}
	if task.Config["privileged"] != false {
		t.Errorf("privileged = %#v, want false", task.Config["privileged"])
	}
	if got, want := task.Config["image"], "registry.example/jobforge-agent:latest"; got != want {
		t.Errorf("image = %#v, want %q", got, want)
	}
	encoded, _ := json.Marshal(task.Config)
	if strings.Contains(string(encoded), "docker.sock") || strings.Contains(string(encoded), "privileged\":true") {
		t.Errorf("task config = %s, want no docker socket and no privileged mode", encoded)
	}
	if task.Vault == nil {
		t.Error("task has no Vault block")
	} else if got, want := task.Vault.Policies, []string{"nomad-agent", "nomad-build-service"}; !slices.Equal(got, want) {
		t.Errorf("Vault policies = %q, want %q", got, want)
	}
	for name, want := range map[string]string{
		"OUTPUT_PROVIDER":   "github",
		"REPO_OWNER":        "example",
		"REPO_NAME":         "service",
		"OPEN_PR":           "true",
		"SR_MAX_ITERATIONS": "2",
		// sourced-review looks for catalog/catalog.yaml below this directory.
		"SR_CATALOG":          "/opt/sourced-review",
		"FOLLOWUP_DOCKERFILE": "Dockerfile",
		"AGENT_MODEL":         "anthropic/claude-sonnet-4-5",
		"TASK_B64":            base64.StdEncoding.EncodeToString([]byte("Add a health endpoint.")),
		"STEP_TIMEOUT":        "1200",
		"AGENT_TIMEOUT":       "3600",
	} {
		if got := task.Env[name]; got != want {
			t.Errorf("env %s = %q, want %q", name, got, want)
		}
	}
	group := spec.TaskGroups[0]
	if group.RestartPolicy == nil || group.RestartPolicy.Attempts == nil || *group.RestartPolicy.Attempts != 0 {
		t.Errorf("restart attempts = %#v, want 0", group.RestartPolicy)
	}
	if group.ReschedulePolicy == nil || group.ReschedulePolicy.Attempts == nil || *group.ReschedulePolicy.Attempts != 0 || group.ReschedulePolicy.Unlimited == nil || *group.ReschedulePolicy.Unlimited {
		t.Errorf("reschedule policy = %#v, want 0 attempts and not unlimited", group.ReschedulePolicy)
	}

	var script string
	var sawGitToken bool
	for _, tmpl := range task.Templates {
		if tmpl.DestPath != nil && *tmpl.DestPath == "local/agent-runner.sh" {
			script = *tmpl.EmbeddedTmpl
			if tmpl.LeftDelim == nil || *tmpl.LeftDelim == "{{" {
				t.Error("runner template must not use consul-template delimiters")
			}
		}
		if tmpl.DestPath != nil && strings.HasPrefix(*tmpl.DestPath, "secrets/") {
			// Nomad writes the file as root and the agent image runs as uid
			// 1000, so the values must reach the task as environment variables.
			if tmpl.Perms == nil || *tmpl.Perms != "0400" || tmpl.Envvars == nil || !*tmpl.Envvars {
				t.Errorf("template %s = %+v, want perms 0400 and env = true", *tmpl.DestPath, tmpl)
			}
			if tmpl.EmbeddedTmpl != nil && strings.Contains(*tmpl.EmbeddedTmpl, "GIT_TOKEN") {
				sawGitToken = true
			}
		}
	}
	if script == "" {
		t.Fatal("runner script was not embedded")
	}
	if strings.Contains(script, "[%") || strings.Contains(script, "%]") {
		t.Error("runner script contains the Nomad template delimiter")
	}
	for _, needle := range []string{
		"JOBFORGE_RESULT",
		"opencode run --standalone --auto",
		"sourced-review catalog trust",
		"sourced-review run",
		"knowledge/reviews/",
		"timeout --signal=TERM",
		"trap on_term TERM",
		"normalize_gnu_interval",
		"x-access-token",
		"oauth2",
		"/api/v1/repos/",
		"application/vnd.github+json",
	} {
		if !strings.Contains(script, needle) {
			t.Errorf("runner script missing %q", needle)
		}
	}
	if !sawGitToken {
		t.Error("git credential template was not rendered")
	}
}

func TestGitCredentialsTemplateOmitsAbsentFields(t *testing.T) {
	render := func(tmplText string, fields map[string]any) string {
		t.Helper()
		secret := func(string) map[string]any {
			return map[string]any{"Data": map[string]any{"data": fields}}
		}
		// consul-template resolves .Data on a struct; a map behaves the same here.
		toJSON := func(v any) (string, error) {
			out, err := json.Marshal(v)
			return string(out), err
		}
		tmpl, err := template.New("creds").Funcs(template.FuncMap{"secret": secret, "toJSON": toJSON}).Parse(tmplText)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := tmpl.Execute(&out, nil); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String())
	}
	file := *gitCredentialsTemplate("secret/data/git").EmbeddedTmpl
	if got, want := render(file, map[string]any{"username": "u", "password": "p"}), "export GIT_USERNAME=\"u\"\nexport GIT_PASSWORD=\"p\""; got != want {
		t.Errorf("password secret rendered %q, want %q", got, want)
	}
	if got, want := render(file, map[string]any{"token": "t"}), "export GIT_TOKEN=\"t\""; got != want {
		t.Errorf("token secret rendered %q, want %q", got, want)
	}
	env := *gitCredentialsEnvTemplate("secret/data/git").EmbeddedTmpl
	if got, want := render(env, map[string]any{"username": "u", "password": `p"$`}), "GIT_USERNAME=\"u\"\nGIT_PASSWORD=\"p\\\"$\""; got != want {
		t.Errorf("agent password secret rendered %q, want %q", got, want)
	}
	if got, want := render(env, map[string]any{"ssh_key": "line1\nline2"}), `GIT_SSH_KEY="line1\nline2"`; got != want {
		t.Errorf("agent key secret rendered %q, want %q", got, want)
	}
}

func TestBuildSpecUsesGitCredentials(t *testing.T) {
	nc := testNomadClient()
	job := &types.Job{
		ID: "build-1",
		Config: types.JobConfig{
			Owner:              "factory",
			RepoURL:            "https://github.com/example/service.git",
			GitRef:             "main",
			DockerfilePath:     "Dockerfile",
			ImageName:          "service",
			ImageTags:          []string{"latest"},
			RegistryURL:        "registry.example/service",
			GitCredentialsPath: "secret/data/git",
		},
	}
	spec, err := nc.createBuildJobSpec(job)
	if err != nil {
		t.Fatal(err)
	}
	for _, tmpl := range spec.TaskGroups[0].Tasks[0].Templates {
		if *tmpl.DestPath == "/secrets/git-creds" && (tmpl.Perms == nil || *tmpl.Perms != "0400") {
			t.Errorf("git credentials template = %+v, want perms 0400", tmpl)
		}
	}
	script := spec.TaskGroups[0].Tasks[0].Config["args"].([]string)[1]
	if !strings.Contains(script, "/secrets/git-creds") || !strings.Contains(script, "x-access-token") {
		t.Errorf("build script does not clone with git credentials:\n%s", script)
	}
	if !strings.Contains(script, "https://github.com/example/service.git") {
		t.Errorf("build script does not contain the repository URL:\n%s", script)
	}
}

func TestParseAgentResultAndPhase(t *testing.T) {
	logs := []string{
		"[main/stdout] JOBFORGE_PHASE AGENT_RUNNING",
		"[main/stdout] cloning",
		"[main/stdout] JOBFORGE_PHASE REVIEWING",
		`[main/stdout] JOBFORGE_RESULT {"branch":"agent/jobforge-abc","pr_url":"https://github.com/example/service/pull/4","verdict":"Ready","iterations":2,"findings_count":3,"status":"succeeded","dockerfile_present":true}`,
		`[main/stdout] JOBFORGE_RESULT {"branch":"agent/jobforge-abc","pr_url":"https://github.com/example/service/pull/4","verdict":"Ready","iterations":2,"findings_count":1,"status":"succeeded","dockerfile_present":false}`,
	}
	if got := parseAgentPhaseFromLogs(logs); got != types.StatusReviewing {
		t.Errorf("parseAgentPhaseFromLogs() = %q, want the last phase %q", got, types.StatusReviewing)
	}
	result, err := parseAgentResultFromLogs(logs)
	if err != nil {
		t.Fatal(err)
	}
	want := types.AgentResult{
		Branch: "agent/jobforge-abc", PRURL: "https://github.com/example/service/pull/4", Verdict: "Ready",
		Iterations: 2, FindingsCount: 1, Status: "succeeded",
	}
	if result == nil || *result != want {
		t.Errorf("parseAgentResultFromLogs() = %+v, want the last result line %+v", result, want)
	}

	if _, err := parseAgentResultFromLogs([]string{"[main/stdout] JOBFORGE_RESULT {not-json"}); err == nil {
		t.Error("parseAgentResultFromLogs(malformed JSON) returned no error")
	}
	missing, err := parseAgentResultFromLogs([]string{"[main/stdout] no result"})
	if err != nil || missing != nil {
		t.Errorf("parseAgentResultFromLogs(no result line) = %+v, %v, want nil, nil", missing, err)
	}
}

func TestTruncateLogLinesKeepsHeadAndTail(t *testing.T) {
	var lines []string
	for i := 0; i < 100; i++ {
		lines = append(lines, strings.Repeat("x", 40)+"-"+strings.Repeat("0123456789", 2)+"-"+string(rune('A'+i%26)))
	}
	lines[0] = "HEAD-MARKER"
	lines[len(lines)-1] = "TAIL-MARKER JOBFORGE_RESULT {}"
	truncated := truncateLogLines(lines, 400)
	joined := strings.Join(truncated, "\n")
	if !strings.Contains(joined, "HEAD-MARKER") || !strings.Contains(joined, "TAIL-MARKER") {
		t.Errorf("head or tail missing: %s", joined)
	}
	if !strings.Contains(joined, "truncated") {
		t.Errorf("no truncation marker in: %s", joined)
	}
	if len(joined) > 400 {
		t.Errorf("truncated log is %d bytes, want at most 400", len(joined))
	}

	short := truncateLogLines([]string{"only"}, 1000)
	if len(short) != 1 || short[0] != "only" {
		t.Errorf("truncateLogLines(short log) = %q, want it unchanged", short)
	}
}

func TestTruncateLogLinesAtStoredLimit(t *testing.T) {
	line := strings.Repeat("x", 99)
	lines := []string{"HEAD-MARKER"}
	for i := 0; i < 2*maxStoredLogBytes/len(line); i++ {
		lines = append(lines, line)
	}
	lines = append(lines, "JOBFORGE_RESULT {}")

	joined := strings.Join(truncateLogLines(lines, maxStoredLogBytes), "\n")
	// Only whole lines are kept, so each half can miss up to one line.
	if len(joined) > maxStoredLogBytes || len(joined) < maxStoredLogBytes-2*(len(line)+1) {
		t.Errorf("truncated log is %d bytes, want just under %d", len(joined), maxStoredLogBytes)
	}
	if !strings.HasPrefix(joined, "HEAD-MARKER\n") || !strings.HasSuffix(joined, "\nJOBFORGE_RESULT {}") {
		t.Errorf("truncated log lost its first or last line")
	}
}

func TestFollowUpBuildJobConfig(t *testing.T) {
	parent := &types.Job{
		Config: types.JobConfig{
			Kind:               types.JobKindAgent,
			Owner:              "factory",
			RepoURL:            "https://github.com/example/service.git",
			GitRef:             "main",
			GitCredentialsPath: "secret/data/git",
			Agent: &types.AgentConfig{
				FollowUpBuild: &types.FollowUpBuildConfig{
					Enabled:        true,
					DockerfilePath: "Dockerfile",
					ImageName:      "service",
					RegistryURL:    "registry.example/service",
					ImageTags:      []string{"latest"},
				},
			},
		},
		AgentResult: &types.AgentResult{Branch: "agent/jobforge-abc", DockerfilePresent: true},
	}
	cfg, err := FollowUpBuildJobConfig(parent)
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil || cfg.Kind != types.JobKindBuild || cfg.GitRef != "agent/jobforge-abc" || cfg.ImageName != "service" {
		t.Errorf("follow-up = %+v, want a build of service from agent/jobforge-abc", cfg)
	}
	parent.AgentResult.Status = types.AgentStatusChangesRequired
	if cfg, err = FollowUpBuildJobConfig(parent); err != nil || cfg != nil {
		t.Errorf("expected skip when the review requires changes, cfg=%+v err=%v", cfg, err)
	}
	parent.AgentResult.Status = "succeeded"
	parent.AgentResult.DockerfilePresent = false
	cfg, err = FollowUpBuildJobConfig(parent)
	if err != nil || cfg != nil {
		t.Errorf("expected skip when dockerfile is absent, cfg=%+v err=%v", cfg, err)
	}
}

func followUpParent() *types.Job {
	return &types.Job{
		Config: types.JobConfig{
			Kind:                    types.JobKindAgent,
			Owner:                   "factory",
			RepoURL:                 "https://github.com/example/service.git",
			GitRef:                  "main",
			RegistryCredentialsPath: "secret/data/registry",
			WebhookURL:              "https://hooks.example/jobforge",
			WebhookSecret:           "hmac-key",
			WebhookOnSuccess:        true,
			WebhookOnFailure:        true,
			WebhookHeaders:          map[string]string{"X-Team": "factory"},
			Agent:                   &types.AgentConfig{FollowUpBuild: &types.FollowUpBuildConfig{Enabled: true}},
		},
		AgentResult: &types.AgentResult{Branch: "agent/jobforge-abc", DockerfilePresent: true},
	}
}

func TestFollowUpBuildJobConfigSkips(t *testing.T) {
	if cfg, err := FollowUpBuildJobConfig(followUpParent()); err != nil || cfg == nil {
		t.Fatalf("FollowUpBuildJobConfig(unchanged parent) = %+v, %v, want a config", cfg, err)
	}
	if cfg, err := FollowUpBuildJobConfig(nil); err != nil || cfg != nil {
		t.Errorf("FollowUpBuildJobConfig(nil) = %+v, %v, want nil, nil", cfg, err)
	}
	for name, change := range map[string]func(*types.Job){
		"build_job":     func(j *types.Job) { j.Config.Kind = types.JobKindBuild },
		"no_agent":      func(j *types.Job) { j.Config.Agent = nil },
		"not_requested": func(j *types.Job) { j.Config.Agent.FollowUpBuild = nil },
		"disabled":      func(j *types.Job) { j.Config.Agent.FollowUpBuild.Enabled = false },
		"no_result":     func(j *types.Job) { j.AgentResult = nil },
		"no_branch":     func(j *types.Job) { j.AgentResult.Branch = "" },
	} {
		t.Run(name, func(t *testing.T) {
			parent := followUpParent()
			change(parent)
			if cfg, err := FollowUpBuildJobConfig(parent); err != nil || cfg != nil {
				t.Errorf("FollowUpBuildJobConfig(%s) = %+v, %v, want nil, nil", name, cfg, err)
			}
		})
	}
}

func TestFollowUpBuildJobConfigCopiesParentSettings(t *testing.T) {
	parent := followUpParent()
	timeout := types.FlexibleDuration(25 * time.Minute)
	parent.Config.Agent.FollowUpBuild.BuildTimeout = &timeout
	cfg, err := FollowUpBuildJobConfig(parent)
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil {
		t.Fatal("FollowUpBuildJobConfig returned no config")
	}
	if cfg.WebhookURL != parent.Config.WebhookURL || cfg.WebhookSecret != parent.Config.WebhookSecret ||
		!maps.Equal(cfg.WebhookHeaders, parent.Config.WebhookHeaders) {
		t.Errorf("webhook = %q %q %v, want the parent's %q %q %v", cfg.WebhookURL, cfg.WebhookSecret, cfg.WebhookHeaders,
			parent.Config.WebhookURL, parent.Config.WebhookSecret, parent.Config.WebhookHeaders)
	}
	if !cfg.WebhookOnSuccess || !cfg.WebhookOnFailure {
		t.Errorf("webhook_on_success = %t, webhook_on_failure = %t, want both true", cfg.WebhookOnSuccess, cfg.WebhookOnFailure)
	}
	if cfg.RegistryCredentialsPath != "secret/data/registry" {
		t.Errorf("registry credentials path = %q, want the parent's secret/data/registry", cfg.RegistryCredentialsPath)
	}
	if cfg.BuildTimeout == nil || *cfg.BuildTimeout != 25*time.Minute {
		t.Errorf("build timeout = %v, want 25m", cfg.BuildTimeout)
	}

	parent.Config.WebhookOnFailure = false
	parent.Config.Agent.FollowUpBuild.RegistryCredentialsPath = "secret/data/follow-up"
	parent.Config.Agent.FollowUpBuild.BuildTimeout = nil
	cfg, err = FollowUpBuildJobConfig(parent)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.WebhookOnSuccess || cfg.WebhookOnFailure {
		t.Errorf("webhook_on_success = %t, webhook_on_failure = %t, want true and false", cfg.WebhookOnSuccess, cfg.WebhookOnFailure)
	}
	if cfg.RegistryCredentialsPath != "secret/data/follow-up" {
		t.Errorf("registry credentials path = %q, want the follow-up's own secret/data/follow-up", cfg.RegistryCredentialsPath)
	}
	if cfg.BuildTimeout != nil {
		t.Errorf("build timeout = %v, want nil when unset", *cfg.BuildTimeout)
	}
}

func TestFollowUpBuildConfigCoversJobConfig(t *testing.T) {
	timeout := types.FlexibleDuration(time.Minute)
	parent := followUpParent()
	parent.Config.Agent.FollowUpBuild = &types.FollowUpBuildConfig{
		Enabled:                 true,
		DockerfilePath:          "build/Dockerfile",
		DockerfileContext:       "build",
		ImageName:               "service",
		ImageTags:               []string{"v1"},
		RegistryURL:             "registry.example/service",
		RegistryCredentialsPath: "secret/data/follow-up",
		Test:                    &types.TestConfig{EntryPoint: true},
		BuildTimeout:            &timeout,
	}
	cfg, err := FollowUpBuildJobConfig(parent)
	if err != nil {
		t.Fatal(err)
	}
	follow, got := reflect.ValueOf(*parent.Config.Agent.FollowUpBuild), reflect.ValueOf(*cfg)
	covered := map[string]bool{}
	for i := 0; i < follow.NumField(); i++ {
		name := follow.Type().Field(i).Name
		if name == "Enabled" {
			continue
		}
		covered[name] = true
		if follow.Field(i).IsZero() {
			t.Errorf("FollowUpBuildConfig.%s is not set in this test", name)
		}
		want := follow.Field(i).Interface()
		if name == "BuildTimeout" {
			buildTimeout := timeout.Std() // JobConfig uses another duration type
			want = &buildTimeout
		}
		if field := got.FieldByName(name); !field.IsValid() || !reflect.DeepEqual(field.Interface(), want) {
			t.Errorf("follow-up build %s = %v, want %v", name, field, want)
		}
	}

	// Fields that a follow-up build takes from the parent job or its result.
	for _, name := range []string{"Kind", "Owner", "RepoURL", "GitRef", "GitCredentialsPath",
		"WebhookURL", "WebhookSecret", "WebhookOnSuccess", "WebhookOnFailure", "WebhookHeaders"} {
		covered[name] = true
	}
	// Fields that follow_up_build does not offer.
	for _, name := range []string{"ResourceLimits", "ClearCache", "DeployDir", "Agent", "Review", "Output"} {
		covered[name] = true
	}
	for i := 0; i < got.NumField(); i++ {
		if name := got.Type().Field(i).Name; !covered[name] {
			t.Errorf("JobConfig.%s is new: add it to FollowUpBuildConfig and FollowUpBuildJobConfig, or list it here", name)
		}
	}
}

func TestInvalidAgentCPUUsesDefault(t *testing.T) {
	nc := testNomadClient()
	job := &types.Job{
		ID: "job-123",
		Config: types.JobConfig{
			Kind:    types.JobKindAgent,
			RepoURL: "https://github.com/example/service.git",
			GitRef:  "main",
			Agent: &types.AgentConfig{
				Task:  "Add a health endpoint.",
				Image: "registry.example/jobforge-agent:latest",
				ResourceLimits: &types.PhaseResourceLimits{
					CPU:    "nope",
					Memory: "512",
					Disk:   "100",
				},
			},
			Review: &types.ReviewConfig{Connection: types.ReviewConnection{
				Provider: "anthropic", Model: "m", CredentialEnv: "ANTHROPIC_API_KEY",
			}},
			Output: &types.OutputConfig{Provider: "github"},
		},
	}
	spec, err := nc.createAgentJobSpec(job)
	if err != nil {
		t.Fatal(err)
	}
	res := spec.TaskGroups[0].Tasks[0].Resources
	if res == nil || res.CPU == nil || *res.CPU != 2000 || res.MemoryMB == nil || *res.MemoryMB != 512 || res.DiskMB == nil || *res.DiskMB != 100 {
		t.Errorf("resources = %#v, want cpu 2000, memory 512, disk 100", res)
	}
}

func TestGenerateAgentLockKey(t *testing.T) {
	key := GenerateAgentLockKey("https://github.com/example/service.git", "feature/one")
	if want := "agent-github-com-example-service-feature-one"; key != want {
		t.Errorf("lock key = %s, want %s", key, want)
	}
	withCreds := GenerateAgentLockKey("https://user:s3cret@github.com/example/service.git", "feature/one")
	if withCreds != key {
		t.Errorf("credential URL lock key %s, want %s", withCreds, key)
	}
	if strings.Contains(withCreds, "s3cret") {
		t.Errorf("lock key contains a credential: %s", withCreds)
	}
	other := GenerateAgentLockKey("https://github.com/example/service.git", "main")
	if key == other {
		t.Errorf("refs feature/one and main share the lock key %s", key)
	}
}

func TestAgentRunnerScriptParses(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	cmd := exec.Command(bash, "-n")
	cmd.Stdin = strings.NewReader(agentRunnerScript)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
}

func testNomadClient() *Client {
	logger := logrus.New()
	logger.SetLevel(logrus.PanicLevel)
	return &Client{
		config: &config.Config{
			Nomad: config.NomadConfig{
				Namespace:   "default",
				Region:      "global",
				Datacenters: []string{"dc1"},
			},
			Build: config.BuildConfig{
				KillTimeout:          30 * time.Second,
				DockerLogMaxFiles:    4,
				DockerLogMaxFileSize: "10m",
			},
		},
		logger: logger,
	}
}

// Nomad parses ${...} in the task config as HCL. Shell forms such as
// ${VAR:-default} fail that parse, so they must reach Nomad as $${...}.
func TestBuildScriptEscapesNomadInterpolation(t *testing.T) {
	nc := &Client{config: &config.Config{}, logger: logrus.New()}
	spec, err := nc.createBuildJobSpec(&types.Job{ID: "job-1", Config: types.JobConfig{
		RepoURL: "https://github.com/example/service.git", GitRef: "main",
		DockerfilePath: "Dockerfile", ImageName: "service", ImageTags: []string{"v1"},
		RegistryURL: "registry.example/service",
	}})
	if err != nil {
		t.Fatal(err)
	}
	script := spec.TaskGroups[0].Tasks[0].Config["args"].([]string)[1]
	if !strings.Contains(script, "$${GIT_TOKEN:-") {
		t.Errorf("the credentials lines are not escaped:\n%s", script)
	}
	if strings.Contains(strings.ReplaceAll(script, "$${", ""), "${") {
		t.Errorf("the script has an unescaped ${:\n%s", script)
	}
}
