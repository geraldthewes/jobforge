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
		t.Fatalf("expected dockerfile_path error, got %v", err)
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
		t.Fatalf("valid build config: %v", err)
	}
}

func TestValidateAgentJob(t *testing.T) {
	t.Run("defaults applied", func(t *testing.T) {
		cfg := validAgentConfig()
		if err := validateJobConfig(cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Agent.CLI != "opencode" {
			t.Errorf("cli default %s", cfg.Agent.CLI)
		}
		if cfg.Output.BranchPrefix != "agent/" || cfg.Output.APIURL != "https://api.github.com" {
			t.Errorf("defaults were not applied: %+v", cfg.Output)
		}
		if cfg.Review.MaxIterations != 2 || cfg.Review.OnInsufficientEvidence != "fail" {
			t.Errorf("review defaults %+v", cfg.Review)
		}
	})
	t.Run("missing image rejected", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.Image = ""
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "agent.image") {
			t.Errorf("expected agent.image error, got %v", err)
		}
	})
	t.Run("task and task_path exclusive", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.TaskPath = "TASK.md"
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "agent.task_path") {
			t.Errorf("expected agent.task_path error, got %v", err)
		}
	})
	t.Run("gitea requires api_url", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Output.Provider = "gitea"
		cfg.Output.APIURL = ""
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "api_url") {
			t.Errorf("expected gitea api_url error, got %v", err)
		}
	})
	t.Run("vault_policies required", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.VaultPolicies = nil
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "vault_policies") {
			t.Errorf("expected vault policy error, got %v", err)
		}
	})
}

func TestValidateAgentJobRejects(t *testing.T) {
	t.Run("credentials in repo_url", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.RepoURL = "https://user:s3cret@github.com/example/service.git"
		err := validateJobConfig(cfg)
		if err == nil || !strings.Contains(err.Error(), "credentials") {
			t.Fatalf("error = %v, want credentials rejection", err)
		}
	})
	t.Run("repo_url the runner cannot clone", func(t *testing.T) {
		for _, raw := range []string{"git@github.com:example/service.git", "ssh://github.com/example/service.git", "example/service"} {
			cfg := validAgentConfig()
			cfg.RepoURL = raw
			if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "http(s)") {
				t.Errorf("%s: error = %v, want http(s) rejection", raw, err)
			}
		}
	})
	t.Run("review check", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Review.Check = "bogus"
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "review.check") {
			t.Fatalf("error = %v, want review.check", err)
		}
	})
	t.Run("output provider", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Output.Provider = "gitlab"
		if err := validateJobConfig(cfg); err == nil {
			t.Fatal("expected output.provider to be rejected")
		}
	})
	t.Run("review provider", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Review.Connection.Provider = "vertex"
		if err := validateJobConfig(cfg); err == nil {
			t.Fatal("expected review provider to be rejected")
		}
	})
	t.Run("custom cli requires command", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.CLI = "codex"
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "command_template") {
			t.Fatalf("error = %v, want command_template", err)
		}
	})
	t.Run("follow-up image", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.FollowUpBuild = &types.FollowUpBuildConfig{Enabled: true, RegistryURL: "registry.example/service"}
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "image_name") {
			t.Fatalf("error = %v, want image_name", err)
		}
	})
	t.Run("follow-up registry", func(t *testing.T) {
		cfg := validAgentConfig()
		cfg.Agent.FollowUpBuild = &types.FollowUpBuildConfig{Enabled: true, ImageName: "service"}
		if err := validateJobConfig(cfg); err == nil || !strings.Contains(err.Error(), "registry_url") {
			t.Fatalf("error = %v, want registry_url", err)
		}
	})
	t.Run("negative timeout", func(t *testing.T) {
		cfg := validAgentConfig()
		neg := types.FlexibleDuration(-time.Minute)
		cfg.Agent.Timeout = &neg
		err := validateJobConfig(cfg)
		if err == nil || !strings.Contains(err.Error(), "must not be negative") {
			t.Fatalf("error = %v, want negative timeout rejection", err)
		}
	})
	t.Run("zero timeout uses default", func(t *testing.T) {
		cfg := validAgentConfig()
		zero := types.FlexibleDuration(0)
		cfg.Agent.Timeout = &zero
		cfg.Agent.StepTimeout = &zero
		if err := validateJobConfig(cfg); err != nil {
			t.Fatal(err)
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
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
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
		t.Fatalf("timeout %s", cfg.Agent.Timeout.Std())
	}
	if cfg.Output.Provider != "github" || cfg.Agent.FollowUpBuild == nil || !cfg.Agent.FollowUpBuild.Enabled {
		t.Fatalf("example did not decode follow-up or provider: %+v", cfg)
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
