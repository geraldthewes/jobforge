package nomad

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	_ "embed"

	"github.com/google/uuid"
	nomadapi "github.com/hashicorp/nomad/api"
	"github.com/sirupsen/logrus"

	"nomad-mcp-builder/internal/githost"
	"nomad-mcp-builder/pkg/types"
)

//go:embed scripts/agent-runner.sh
var agentRunnerScript string

// GenerateAgentLockKey locks one repository ref so two agent jobs cannot
// push the same base at the same time. The key uses the parsed host and
// path, so a credential in the URL cannot change the lock or land in it.
func GenerateAgentLockKey(repoURL, gitRef string) string {
	return fmt.Sprintf("agent-%s-%s", sanitizeLockPart(repoLockIdentity(repoURL)), sanitizeLockPart(gitRef))
}

// repoLockIdentity is the host/owner/name of a repository URL.
// Userinfo is dropped. An unparseable URL becomes a fixed placeholder so
// the raw value, which may contain a token, is not stored.
func repoLockIdentity(raw string) string {
	repo, err := githost.ParseRepoURL(raw)
	if err != nil {
		return "invalid-repo"
	}
	return repo.Host + "/" + repo.Owner + "/" + repo.Name
}

func sanitizeLockPart(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.TrimPrefix(value, "https://")
	value = strings.TrimPrefix(value, "http://")
	value = strings.NewReplacer(
		"/", "-",
		":", "-",
		".", "-",
		"@", "-",
		"_", "-",
		" ", "-",
	).Replace(value)
	return value
}

// createAgentJob submits the single-allocation agent pipeline.
func (nc *Client) createAgentJob(jobConfig *types.JobConfig) (*types.Job, error) {
	types.ApplyAgentDefaults(jobConfig)

	lockKey, lockName := GenerateAgentLockKey(jobConfig.RepoURL, jobConfig.GitRef), "agent"
	reviewConfig := ""
	if jobConfig.IsSourcedReview() {
		lockKey, lockName = generateReviewLockKey(jobConfig), "review"
		var err error
		if reviewConfig, err = nc.loadReviewConfig(); err != nil {
			return nil, err
		}
	}

	jobID := uuid.New().String()
	lockTTL := defaultAgentTimeout + 15*time.Minute
	if jobConfig.Agent != nil && jobConfig.Agent.Timeout.Std() > lockTTL {
		lockTTL = jobConfig.Agent.Timeout.Std() + 15*time.Minute
	}
	repoIdentity := repoLockIdentity(jobConfig.RepoURL)
	lockMetadata := &types.LockMetadata{
		JobID:       jobID,
		Owner:       jobConfig.Owner,
		RegistryURL: repoIdentity,
		ImageName:   lockName,
		GitRef:      jobConfig.SourceRef(),
	}

	sessionID, err := nc.storage.AcquireLockWithMetadata(lockKey, lockTTL, lockMetadata)
	if err != nil {
		nc.logger.WithFields(logrus.Fields{
			"lock_key": lockKey,
			"job_id":   jobID,
			"repo":     repoIdentity,
			"git_ref":  jobConfig.SourceRef(),
		}).Warn("Failed to acquire agent lock - another agent job may be in progress")
		return nil, fmt.Errorf("cannot start agent job: %w", err)
	}

	now := time.Now()
	job := &types.Job{
		ID:            jobID,
		Config:        *jobConfig,
		Status:        types.StatusPending,
		CreatedAt:     now,
		UpdatedAt:     now,
		CurrentPhase:  "agent",
		Logs:          types.JobLogs{},
		Metrics:       types.JobMetrics{JobStart: &now},
		LockKey:       lockKey,
		LockSessionID: sessionID,
	}

	jobSpec, err := nc.createAgentJobSpec(job)
	if err != nil {
		nc.releaseBuildLock(job)
		return nil, fmt.Errorf("failed to create agent job spec: %w", err)
	}

	nc.logJobSpec(jobSpec, "agent")
	if jobConfig.IsSourcedReview() {
		// Added after logging: the config belongs in Consul, not in the service's
		// log. It names credentials by environment variable and holds no secrets.
		task := jobSpec.TaskGroups[0].Tasks[0]
		task.Templates = append(task.Templates, reviewConfigTemplate(reviewConfig))
	}
	registerOpts := &nomadapi.RegisterOptions{}
	writeOpts := &nomadapi.WriteOptions{
		Region:    nc.config.Nomad.Region,
		Namespace: nc.config.Nomad.Namespace,
	}
	evalID, _, err := nc.client.Jobs().RegisterOpts(jobSpec, registerOpts, writeOpts)
	if err != nil {
		nc.releaseBuildLock(job)
		return nil, fmt.Errorf("failed to submit agent job to Nomad: %w", err)
	}

	job.AgentJobID = *jobSpec.ID
	job.Status = types.StatusAgentRunning
	job.StartedAt = &now

	nc.logger.WithFields(logrus.Fields{
		"job_id":    jobID,
		"nomad_job": *jobSpec.ID,
		"eval_id":   evalID,
	}).Info("Agent job submitted to Nomad")
	return job, nil
}

// createAgentJobSpec builds one unprivileged batch job that runs the agent pipeline.
func (nc *Client) createAgentJobSpec(job *types.Job) (*nomadapi.Job, error) {
	var env map[string]string
	var err error
	if job.Config.IsSourcedReview() {
		env, err = reviewJobEnv(job)
	} else {
		env, err = agentPipelineEnv(job)
	}
	if err != nil {
		return nil, err
	}

	defaults := types.PhaseResourceLimits{CPU: "2000", Memory: "4096", Disk: "20480"}
	limits := defaults
	if job.Config.Agent.ResourceLimits != nil {
		limits = *job.Config.Agent.ResourceLimits
		if limits.CPU == "" {
			limits.CPU = defaults.CPU
		}
		if limits.Memory == "" {
			limits.Memory = defaults.Memory
		}
		if limits.Disk == "" {
			limits.Disk = defaults.Disk
		}
	}
	cpu := nc.agentResourceLimit(limits.CPU, "cpu", 2000)
	memory := nc.agentResourceLimit(limits.Memory, "memory", 4096)
	disk := nc.agentResourceLimit(limits.Disk, "disk", 20480)

	jobID := fmt.Sprintf("agent-%s", job.ID)
	dockerConfig := map[string]any{
		"image":      job.Config.Agent.Image,
		"command":    "/bin/bash",
		"args":       []string{"/local/agent-runner.sh"},
		"privileged": false,
		"logging": map[string]any{
			"type": "json-file",
			"config": []map[string]any{
				{
					"max-file": fmt.Sprintf("%d", nc.config.Build.DockerLogMaxFiles),
					"max-size": nc.config.Build.DockerLogMaxFileSize,
				},
			},
		},
	}

	task := &nomadapi.Task{
		Name:   "main",
		Driver: "docker",
		Config: dockerConfig,
		Env:    env,
		Resources: &nomadapi.Resources{
			CPU:      intPtr(cpu),
			MemoryMB: intPtr(memory),
			DiskMB:   intPtr(disk),
		},
		KillTimeout: &nc.config.Build.KillTimeout,
		LogConfig: &nomadapi.LogConfig{
			MaxFiles:      intPtr(logFileCount(nc.config.Build.DockerLogMaxFiles)),
			MaxFileSizeMB: intPtr(10),
		},
		Templates: agentTemplates(job),
	}
	if policies := agentVaultPolicies(job); len(policies) > 0 {
		task.Vault = &nomadapi.Vault{
			Policies:   policies,
			ChangeMode: stringPtr("restart"),
			Role:       "nomad-workloads",
		}
	}

	return &nomadapi.Job{
		ID:          &jobID,
		Name:        &jobID,
		Type:        stringPtr("batch"),
		Namespace:   stringPtr(nc.config.Nomad.Namespace),
		Region:      stringPtr(nc.config.Nomad.Region),
		Datacenters: nc.config.Nomad.Datacenters,
		Meta: map[string]string{
			"build-service-job-id": job.ID,
			"phase":                "agent",
			"kind":                 types.JobKindAgent,
		},
		TaskGroups: []*nomadapi.TaskGroup{
			{
				Name:  stringPtr("agent"),
				Count: intPtr(1),
				RestartPolicy: &nomadapi.RestartPolicy{
					Attempts: intPtr(0),
				},
				ReschedulePolicy: &nomadapi.ReschedulePolicy{
					Attempts:  intPtr(0),
					Unlimited: boolPtr(false),
				},
				Tasks: []*nomadapi.Task{task},
				EphemeralDisk: &nomadapi.EphemeralDisk{
					SizeMB: intPtr(disk),
				},
			},
		},
		Stop: boolPtr(false),
	}, nil
}

// agentPipelineEnv is the environment of agent-runner.sh.
func agentPipelineEnv(job *types.Job) (map[string]string, error) {
	if job.Config.Agent == nil || job.Config.Review == nil || job.Config.Output == nil {
		return nil, fmt.Errorf("agent jobs require agent, review, and output configuration")
	}
	types.ApplyAgentDefaults(&job.Config)

	repo, err := githost.ParseRepoURL(job.Config.RepoURL)
	if err != nil {
		return nil, err
	}

	stepTimeout := defaultStepTimeout
	if job.Config.Agent.StepTimeout.Std() > 0 {
		stepTimeout = job.Config.Agent.StepTimeout.Std()
	}

	taskB64 := ""
	if job.Config.Agent.Task != "" {
		taskB64 = base64.StdEncoding.EncodeToString([]byte(job.Config.Agent.Task))
	}
	followDockerfile := ""
	if job.Config.Agent.FollowUpBuild != nil && job.Config.Agent.FollowUpBuild.Enabled {
		followDockerfile = job.Config.Agent.FollowUpBuild.DockerfilePath
	}

	review := job.Config.Review
	output := job.Config.Output
	return map[string]string{
		"JOB_ID":              job.ID,
		"REPO_URL":            job.Config.RepoURL,
		"GIT_REF":             job.Config.GitRef,
		"REPO_OWNER":          repo.EscapedOwner(),
		"REPO_NAME":           repo.EscapedName(),
		"OUTPUT_PROVIDER":     output.Provider,
		"API_URL":             output.APIURL,
		"BRANCH_PREFIX":       output.BranchPrefix,
		"BASE_BRANCH":         agentBaseBranch(review, output),
		"OPEN_PR":             boolString(output.OpenPR != nil && *output.OpenPR),
		"TOKEN_ENV":           output.TokenEnv,
		"TASK_B64":            taskB64,
		"TASK_PATH":           job.Config.Agent.TaskPath,
		"AGENT_COMMAND":       job.Config.Agent.CommandTemplate,
		"AGENT_MODEL":         job.Config.Agent.Model,
		"STEP_TIMEOUT":        gnuTimeInterval(stepTimeout),
		"AGENT_TIMEOUT":       gnuTimeInterval(agentTimeout(job)),
		"SR_PROVIDER":         review.Connection.Provider,
		"SR_MODEL":            review.Connection.Model,
		"SR_CREDENTIAL_ENV":   review.Connection.CredentialEnv,
		"SR_BASE_URL":         review.Connection.BaseURL,
		"SR_CATALOG":          review.CatalogRoot,
		"SR_CHECK":            review.Check,
		"SR_MAX_ITERATIONS":   fmt.Sprintf("%d", review.MaxIterations),
		"SR_ON_INSUFFICIENT":  review.OnInsufficientEvidence,
		"FIX_DISPOSITIONS":    mustJSON(review.FixOn.Dispositions),
		"FIX_SEVERITIES":      mustJSON(review.FixOn.Severities),
		"FIX_BLOCKS_MERGE":    boolString(review.FixOn.BlocksMerge != nil && *review.FixOn.BlocksMerge),
		"FOLLOWUP_DOCKERFILE": followDockerfile,
		"XDG_DATA_HOME":       "/alloc/sr",
	}, nil
}

func agentTemplates(job *types.Job) []*nomadapi.Template {
	script := agentRunnerScript
	if job.Config.IsSourcedReview() {
		script = reviewRunnerScript
	}
	templates := []*nomadapi.Template{
		{
			DestPath:     stringPtr("local/agent-runner.sh"),
			EmbeddedTmpl: stringPtr(script),
			ChangeMode:   stringPtr("noop"),
			Perms:        stringPtr("0755"),
			LeftDelim:    stringPtr("[%"),
			RightDelim:   stringPtr("%]"),
		},
	}
	if job.Config.Agent != nil {
		for i, secret := range job.Config.Agent.VaultSecrets {
			templates = append(templates, generateVaultSecretTemplate(secret, i))
		}
	}
	// Last, so that git_credentials_path wins when both set the same variable.
	if job.Config.GitCredentialsPath != "" {
		templates = append(templates, gitCredentialsEnvTemplate(job.Config.GitCredentialsPath))
	}
	return templates
}

func agentVaultPolicies(job *types.Job) []string {
	var policies []string
	if job.Config.Agent != nil {
		policies = append(policies, job.Config.Agent.VaultPolicies...)
	}
	if job.Config.GitCredentialsPath != "" && !containsString(policies, "nomad-build-service") {
		policies = append(policies, "nomad-build-service")
	}
	if len(policies) == 0 && job.Config.Agent != nil && len(job.Config.Agent.VaultSecrets) > 0 {
		policies = append(policies, "nomad-build-service")
	}
	return policies
}

func agentBaseBranch(review *types.ReviewConfig, output *types.OutputConfig) string {
	if review != nil && review.Base != "" {
		return review.Base
	}
	if output != nil {
		return output.BaseBranch
	}
	return ""
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func (nc *Client) updateAgentJobStatus(job *types.Job) (*types.Job, error) {
	if job.AgentJobID == "" {
		return job, nil
	}
	status, err := nc.getJobStatus(job.AgentJobID)
	if err != nil || (status != "pending" && status != "running") {
		nc.forgetAgentLogHeads(job.AgentJobID)
	}
	if err != nil {
		return job, fmt.Errorf("failed to get agent job status: %w", err)
	}

	switch status {
	case "pending", "running":
		if err := nc.captureAgentLogs(job, nc.runningAgentLogHeads(job.AgentJobID)); err != nil {
			nc.logger.WithError(err).WithField("job_id", job.ID).Warn("Failed to capture agent logs")
		}
		nc.applyAgentPhase(job)
	case "complete":
		if err := nc.captureAgentLogs(job, nil); err != nil {
			nc.logger.WithError(err).WithField("job_id", job.ID).Warn("Failed to capture agent logs")
		}
		nc.storeAgentResult(job)
		now := time.Now()
		// The review runner exits 0 only after it printed its result, so a missing
		// one means that the log could not be read. The report can be in S3.
		unread := job.Config.IsSourcedReview() && job.AgentResult == nil
		if unread && !JobExceededTimeout(job, now) {
			nc.logger.WithField("job_id", job.ID).Warn("The review finished but its result could not be read; the next refresh tries again")
			break
		}
		job.Status = types.StatusSucceeded
		job.CurrentPhase = "agent"
		if unread {
			job.Status = types.StatusFailed
			job.FailedPhase = "agent"
			job.Error = "Agent phase failed: the review finished, but its result could not be read before agent.timeout; the report may exist under " + reviewPublishURI(job.Config.Review.Publish) + "/"
		} else if job.Config.IsSourcedReview() && job.AgentResult.S3URI == "" {
			job.Status = types.StatusFailed
			job.FailedPhase = "agent"
			job.Error = "Agent phase failed: the review ended without an S3 URI, so no report was published"
			if job.AgentResult.Error != "" {
				job.Error = "Agent phase failed: " + job.AgentResult.Error
			}
		}
		if job.FinishedAt == nil {
			job.FinishedAt = &now
		}
		job.Metrics.JobEnd = &now
		if job.Metrics.JobStart != nil {
			job.Metrics.TotalDuration = now.Sub(*job.Metrics.JobStart)
		}
		nc.releaseBuildLock(job)
	case "failed":
		if err := nc.captureAgentLogs(job, nil); err != nil {
			nc.logger.WithError(err).WithField("job_id", job.ID).Warn("Failed to capture failed agent logs")
		}
		nc.storeAgentResult(job)
		now := time.Now()
		job.Status = types.StatusFailed
		job.CurrentPhase = "agent"
		job.FailedPhase = "agent"
		errorMsg, err := nc.getJobErrorDetails(job.AgentJobID)
		if job.AgentResult != nil && job.AgentResult.Error != "" {
			errorMsg, err = job.AgentResult.Error, nil // the runner knows the step
		}
		if err != nil || errorMsg == "" {
			job.Error = "Agent phase failed"
		} else {
			job.Error = fmt.Sprintf("Agent phase failed: %s", errorMsg)
		}
		if job.FinishedAt == nil {
			job.FinishedAt = &now
		}
		job.Metrics.JobEnd = &now
		if job.Metrics.JobStart != nil {
			job.Metrics.TotalDuration = now.Sub(*job.Metrics.JobStart)
		}
		nc.releaseBuildLock(job)
	}
	job.UpdatedAt = time.Now()
	return job, nil
}

func (nc *Client) applyAgentPhase(job *types.Job) {
	phase := parseAgentPhaseFromLogs(job.Logs.Agent)
	switch phase {
	case types.StatusReviewing:
		job.Status = types.StatusReviewing
		job.CurrentPhase = "review"
	default:
		if job.Status != types.StatusReviewing {
			job.Status = types.StatusAgentRunning
			job.CurrentPhase = "agent"
		}
	}
}

func (nc *Client) storeAgentResult(job *types.Job) {
	result, err := parseAgentResultFromLogs(job.Logs.Agent)
	if err != nil {
		nc.logger.WithError(err).WithField("job_id", job.ID).Warn("Failed to parse JOBFORGE_RESULT")
		return
	}
	if result == nil {
		nc.logger.WithField("job_id", job.ID).Warn("Agent job finished without a JOBFORGE_RESULT line; an enabled follow-up build will be skipped")
		return
	}
	job.AgentResult = result
}

// runningAgentLogHeads returns the cached log heads of a running agent job. The
// caller must hold the job lock while it uses the map.
func (nc *Client) runningAgentLogHeads(nomadJobID string) map[string]string {
	nc.agentLogHeadsMu.Lock()
	defer nc.agentLogHeadsMu.Unlock()
	if nc.agentLogHeads == nil {
		nc.agentLogHeads = map[string]map[string]string{}
	}
	if nc.agentLogHeads[nomadJobID] == nil {
		nc.agentLogHeads[nomadJobID] = map[string]string{}
	}
	return nc.agentLogHeads[nomadJobID]
}

func (nc *Client) forgetAgentLogHeads(nomadJobID string) {
	nc.agentLogHeadsMu.Lock()
	defer nc.agentLogHeadsMu.Unlock()
	delete(nc.agentLogHeads, nomadJobID)
}

// captureAgentLogs reads the agent log into the job. heads is passed on to
// getWindowedJobLogs.
func (nc *Client) captureAgentLogs(job *types.Job, heads map[string]string) error {
	if job.AgentJobID == "" {
		return nil
	}
	logs, err := nc.getWindowedJobLogs(job.AgentJobID, "agent", heads)
	if err != nil {
		return err
	}
	job.Logs.Agent = truncateLogLines(logs, maxStoredLogBytes)
	return nil
}

// FollowUpBuildJobConfig builds a normal build job for the agent's pushed branch.
// It returns nil when the follow-up is disabled, the checkout has no Dockerfile,
// or the review still requires changes. It must copy every field of
// types.FollowUpBuildConfig.
func FollowUpBuildJobConfig(parent *types.Job) (*types.JobConfig, error) {
	if parent == nil || !parent.Config.IsAgent() {
		return nil, nil
	}
	agent := parent.Config.Agent
	if agent == nil || agent.FollowUpBuild == nil || !agent.FollowUpBuild.Enabled {
		return nil, nil
	}
	if parent.AgentResult == nil || !parent.AgentResult.DockerfilePresent || parent.AgentResult.Branch == "" {
		return nil, nil
	}
	if parent.AgentResult.Status == types.AgentStatusChangesRequired {
		return nil, nil
	}
	follow := agent.FollowUpBuild
	cfg := &types.JobConfig{
		Kind:                    types.JobKindBuild,
		Owner:                   parent.Config.Owner,
		RepoURL:                 parent.Config.RepoURL,
		GitRef:                  parent.AgentResult.Branch,
		GitCredentialsPath:      parent.Config.GitCredentialsPath,
		DockerfilePath:          follow.DockerfilePath,
		DockerfileContext:       follow.DockerfileContext,
		ImageName:               follow.ImageName,
		ImageTags:               append([]string{}, follow.ImageTags...),
		RegistryURL:             follow.RegistryURL,
		RegistryCredentialsPath: follow.RegistryCredentialsPath,
		Test:                    follow.Test,
		WebhookURL:              parent.Config.WebhookURL,
		WebhookSecret:           parent.Config.WebhookSecret,
		WebhookOnSuccess:        parent.Config.WebhookOnSuccess,
		WebhookOnFailure:        parent.Config.WebhookOnFailure,
		WebhookHeaders:          parent.Config.WebhookHeaders,
	}
	if cfg.RegistryCredentialsPath == "" {
		cfg.RegistryCredentialsPath = parent.Config.RegistryCredentialsPath
	}
	if follow.BuildTimeout.Std() > 0 {
		timeout := follow.BuildTimeout.Std()
		cfg.BuildTimeout = &timeout
	}
	return cfg, nil
}

func parseAgentResultFromLogs(logs []string) (*types.AgentResult, error) {
	var last string
	for _, line := range logs {
		content := strings.TrimSpace(logLineContent(line))
		if strings.HasPrefix(content, "JOBFORGE_RESULT ") {
			last = strings.TrimSpace(strings.TrimPrefix(content, "JOBFORGE_RESULT "))
		}
	}
	if last == "" {
		return nil, nil
	}
	var result types.AgentResult
	if err := json.Unmarshal([]byte(last), &result); err != nil {
		return nil, fmt.Errorf("parse JOBFORGE_RESULT: %w", err)
	}
	return &result, nil
}

func parseAgentPhaseFromLogs(logs []string) types.JobStatus {
	var phase types.JobStatus
	for _, line := range logs {
		content := strings.TrimSpace(logLineContent(line))
		if !strings.HasPrefix(content, "JOBFORGE_PHASE ") {
			continue
		}
		switch strings.TrimSpace(strings.TrimPrefix(content, "JOBFORGE_PHASE ")) {
		case "REVIEWING":
			phase = types.StatusReviewing
		case "AGENT_RUNNING":
			phase = types.StatusAgentRunning
		}
	}
	return phase
}

// getWindowedJobLogs reads the head and tail of each task log. When heads is not
// nil, a full head is stored there and taken from there on the next call.
func (nc *Client) getWindowedJobLogs(nomadJobID, phase string, heads map[string]string) ([]string, error) {
	allocs, _, err := nc.client.Jobs().Allocations(nomadJobID, false, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get allocations for job %s: %w", nomadJobID, err)
	}
	if len(allocs) == 0 {
		return []string{"No allocations found - job may have failed to schedule"}, nil
	}

	var all []string
	for _, allocStub := range allocs {
		alloc, _, err := nc.client.Allocations().Info(allocStub.ID, nil)
		if err != nil {
			nc.logger.WithError(err).WithField("alloc_id", allocStub.ID).Warn("Failed to read allocation for agent logs")
			continue
		}
		taskNames := make([]string, 0, len(alloc.TaskStates))
		for name := range alloc.TaskStates {
			taskNames = append(taskNames, name)
		}
		if len(taskNames) == 0 {
			taskNames = []string{"main"}
		}
		for _, taskName := range taskNames {
			for _, logType := range []string{"stdout", "stderr"} {
				stream := alloc.ID + "/" + taskName + "/" + logType
				head, truncated := heads[stream]
				var err error
				if !truncated {
					head, truncated, err = nc.readTaskLogWindow(alloc, taskName, logType, "start", 0, agentLogHeadBytes)
				}
				if err != nil {
					nc.logger.WithError(err).WithFields(logrus.Fields{
						"alloc_id": alloc.ID,
						"task":     taskName,
						"log_type": logType,
					}).Warn("Failed to read agent log head")
					continue
				}
				if heads != nil && len(head) >= agentLogHeadBytes {
					heads[stream] = head
				}
				content := head
				if truncated {
					tail, _, tailErr := nc.readTaskLogWindow(alloc, taskName, logType, "end", -agentLogTailBytes, agentLogTailBytes)
					if tailErr != nil {
						nc.logger.WithError(tailErr).WithField("task", taskName).Warn("Failed to read agent log tail")
					} else if tail != "" {
						content = head + "\n... log truncated; tail follows ...\n" + tail
					}
				}
				for _, line := range splitLogLines(content) {
					all = append(all, fmt.Sprintf("[%s/%s] %s", taskName, logType, line))
				}
			}
		}
	}
	if len(all) == 0 {
		return []string{fmt.Sprintf("No %s logs were available yet", phase)}, nil
	}
	return all, nil
}

func (nc *Client) readTaskLogWindow(alloc *nomadapi.Allocation, taskName, logType, origin string, offset int64, maxBytes int) (string, bool, error) {
	cancelCh := make(chan struct{})
	defer close(cancelCh)

	frames, errCh := nc.client.AllocFS().Logs(alloc, false, taskName, logType, origin, offset, cancelCh, nil)
	if frames == nil {
		if errCh != nil {
			err := <-errCh
			if err != nil {
				return "", false, err
			}
		}
		return "", false, fmt.Errorf("log stream was not started")
	}

	var buf strings.Builder
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case frame, ok := <-frames:
			if !ok {
				return buf.String(), false, nil
			}
			if frame != nil && len(frame.Data) > 0 {
				buf.Write(frame.Data)
				if maxBytes > 0 && buf.Len() >= maxBytes {
					return buf.String(), true, nil
				}
			}
		case err, ok := <-errCh:
			if !ok || err == nil {
				return buf.String(), false, nil
			}
			if buf.Len() > 0 {
				return buf.String(), buf.Len() >= maxBytes, nil
			}
			return "", false, err
		case <-timer.C:
			return buf.String(), buf.Len() >= maxBytes || buf.Len() > 0, nil
		}
	}
}

func mustJSON(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

func (nc *Client) agentResourceLimit(raw, field string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		nc.logger.WithError(err).WithFields(logrus.Fields{
			"field": field,
			"value": raw,
		}).Warn("invalid agent resource limit; using default")
		return fallback
	}
	return n
}

func boolString(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func logFileCount(configured int) int {
	if configured <= 0 {
		return 5
	}
	return configured
}
