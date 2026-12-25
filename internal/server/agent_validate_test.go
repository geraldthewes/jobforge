package server

import (
	"strings"
	"testing"
	"time"

	"nomad-mcp-builder/pkg/config"
	"nomad-mcp-builder/pkg/types"
)

func TestValidateBuildJobStillRequiresImageFields(t *testing.T) {
	err := validateJobConfig(&types.JobConfig{Owner: "owner", RepoURL: "https://github.com/acme/app.git", GitRef: "main"})
	if err == nil || !strings.Contains(err.Error(), "dockerfile_path") {
		t.Errorf("validateJobConfig(build job without dockerfile_path) = %v, want an error containing dockerfile_path", err)
	}

	err = validateJobConfig(&types.JobConfig{
		Owner:          "owner",
		RepoURL:        "https://github.com/acme/app.git",
		GitRef:         "main",
		DockerfilePath: "Dockerfile",
		ImageName:      "app",
		RegistryURL:    "registry.example:5000/app",
	})
	if err != nil {
		t.Errorf("validateJobConfig(valid build job) = %v, want nil", err)
	}
}

func TestValidateAgentJob(t *testing.T) {
	t.Run("defaults applied", func(t *testing.T) {
		cfg := validAgentConfig()
		if err := validateJobConfig(cfg); err != nil {
			t.Fatal(err)
		}
		for _, tt := range []struct {
			field     string
			got, want any
		}{
			{"agent.cli", cfg.Agent.CLI, "opencode"},
			{"output.branch_prefix", cfg.Output.BranchPrefix, "agent/"},
			{"output.api_url", cfg.Output.APIURL, "https://api.github.com"},
			{"review.max_iterations", cfg.Review.MaxIterations, 2},
			{"review.on_insufficient_evidence", cfg.Review.OnInsufficientEvidence, "fail"},
		} {
			if tt.got != tt.want {
				t.Errorf("default %s = %v, want %v", tt.field, tt.got, tt.want)
			}
		}
	})
	t.Run("missing image rejected", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.Image = ""
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "agent.image") {
			t.Errorf("validateJobConfig(empty agent.image) = %v, want an error containing agent.image", err)
		}
	})
	t.Run("task and task_path exclusive", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.TaskPath = "TASK.md"
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "agent.task_path") {
			t.Errorf("validateJobConfig(agent.task and agent.task_path) = %v, want an error containing agent.task_path", err)
		}
	})
	t.Run("gitea requires api_url", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Output.Provider = "gitea"
		cfg.Output.APIURL = ""
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "api_url") {
			t.Errorf("validateJobConfig(gitea without output.api_url) = %v, want an error containing api_url", err)
		}
	})
	t.Run("vault_policies required", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.VaultPolicies = nil
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "vault_policies") {
			t.Errorf("validateJobConfig(no agent.vault_policies) = %v, want an error containing vault_policies", err)
		}
	})
}

func TestValidateAgentJobRejects(t *testing.T) {
	t.Run("credentials in repo_url", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.RepoURL = "https://user:s3cret@github.com/example/service.git"
		err := validateJobConfig(cfg)
		if err == nil || !strings.Contains(err.Error(), "credentials") {
			t.Errorf("validateJobConfig(repo_url with a password) = %v, want an error containing credentials", err)
		}
	})
	t.Run("repo_url the runner cannot clone", func(t *testing.T) {
		for _, raw := range []string{"git@github.com:example/service.git", "ssh://github.com/example/service.git", "example/service"} {
			cfg := validAgentConfig()
			cfg.RepoURL = raw
			if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "http(s)") {
				t.Errorf("validateJobConfig(repo_url %q) = %v, want an error containing http(s)", raw, err)
			}
		}
	})
	t.Run("review check", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Review.Check = "bogus"
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "review.check") {
			t.Errorf("validateJobConfig(review.check bogus) = %v, want an error containing review.check", err)
		}
	})
	t.Run("output provider", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Output.Provider = "gitlab"
		if err := validateJobConfig(cfg); err == nil {
			t.Error("validateJobConfig(output.provider gitlab) = nil, want an error")
		}
	})
	t.Run("review provider", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Review.Connection.Provider = "vertex"
		if err := validateJobConfig(cfg); err == nil {
			t.Error("validateJobConfig(review.connection.provider vertex) = nil, want an error")
		}
	})
	t.Run("custom cli requires command", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.CLI = "codex"
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "command_template") {
			t.Errorf("validateJobConfig(agent.cli codex without command_template) = %v, want an error containing command_template", err)
		}
	})
	t.Run("follow-up image", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.FollowUpBuild = &types.FollowUpBuildConfig{Enabled: true, RegistryURL: "registry.example/service"}
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "image_name") {
			t.Errorf("validateJobConfig(follow_up_build without image_name) = %v, want an error containing image_name", err)
		}
	})
	t.Run("follow-up registry", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.FollowUpBuild = &types.FollowUpBuildConfig{Enabled: true, ImageName: "service"}
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "registry_url") {
			t.Errorf("validateJobConfig(follow_up_build without registry_url) = %v, want an error containing registry_url", err)
		}
	})
	t.Run("negative timeout", func(t *testing.T) {
		cfg := validAgentConfig()
		neg := types.FlexibleDuration(-time.Minute)
		cfg.Agent.Timeout = &neg
		err := validateJobConfig(cfg)
		if err == nil || !strings.Contains(err.Error(), "must not be negative") {
			t.Errorf("validateJobConfig(agent.timeout -1m) = %v, want an error containing 'must not be negative'", err)
		}
	})
	t.Run("zero timeout uses default", func(t *testing.T) {
		cfg := validAgentConfig()
		zero := types.FlexibleDuration(0)
		cfg.Agent.Timeout = &zero
		cfg.Agent.StepTimeout = &zero
		if err := validateJobConfig(cfg); err != nil {
			t.Errorf("validateJobConfig(agent.timeout and agent.step_timeout 0) = %v, want nil", err)
		}
	})
}

func TestValidateReviewConnection(t *testing.T) {
	for _, tc := range []struct {
		name       string
		connection types.ReviewConnection
		wantErr    bool
	}{
		{"omitted uses the image's config", types.ReviewConnection{}, false},
		{"complete", types.ReviewConnection{Provider: "openai", Model: "m", CredentialEnv: "K"}, false},
		{"partial", types.ReviewConnection{Model: "m"}, true},
		{"missing credential", types.ReviewConnection{Provider: "openai", Model: "m"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validAgentConfig()
			cfg.Review.Connection = tc.connection
			if err := validateJobConfig(cfg); (err != nil) != tc.wantErr {
				t.Errorf("validateJobConfig(review.connection %+v) = %v, want error: %t", tc.connection, err, tc.wantErr)
			}
		})
	}
}

func TestValidateExampleAgentYAML(t *testing.T) {
	cfg, err := config.LoadJobConfigFromYAML("../../examples/agent-job.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateJobConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Agent.Timeout.Std() != 120*time.Minute {
		t.Errorf("example agent.timeout = %s, want 2h0m0s", cfg.Agent.Timeout.Std())
	}
	if cfg.Output.Provider != "github" {
		t.Errorf("example output.provider = %q, want github", cfg.Output.Provider)
	}
	if cfg.Agent.FollowUpBuild == nil || !cfg.Agent.FollowUpBuild.Enabled {
		t.Errorf("example agent.follow_up_build = %+v, want it enabled", cfg.Agent.FollowUpBuild)
	}
}

func validAgentConfig() *types.JobConfig {
	return &types.JobConfig{
		Kind:    types.JobKindAgent,
		Owner:   "factory",
		RepoURL: "https://github.com/example/service.git",
		GitRef:  "main",
		Agent: &types.AgentConfig{
			Task:  "Add a health endpoint.",
			Image: "registry.example/jobforge-agent:latest",
			VaultSecrets: []types.VaultSecret{{
				Path:   "secret/data/llm",
				Fields: map[string]string{"api_key": "ANTHROPIC_API_KEY"},
			}},
			VaultPolicies: []string{"nomad-agent"},
		},
		Review: &types.ReviewConfig{
			Connection: types.ReviewConnection{
				Provider:      "anthropic",
				Model:         "claude-sonnet-4-5",
				CredentialEnv: "ANTHROPIC_API_KEY",
			},
		},
		Output: &types.OutputConfig{Provider: "github"},
	}
}
