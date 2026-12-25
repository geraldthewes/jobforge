## ADDED Requirements

### Requirement: Agent job kind
The system MUST accept a job whose kind is `agent` and MUST keep a job with an empty kind on the build pipeline.

Code: `internal/server/server.go:1360`. Introduced in https://github.com/geraldthewes/jobforge/pull/2

#### Scenario: Build job without kind
- **WHEN** a job configuration omits `kind` and includes the build fields
- **THEN** validation uses the build rules and requires `dockerfile_path`, `image_name`, and `registry_url`

#### Scenario: Agent job
- **WHEN** a job configuration sets `kind` to `agent` with a task, image, review configuration, and `output.provider` of `github` or `gitea`
- **THEN** validation does not require `dockerfile_path`, `image_name`, or `registry_url`

### Requirement: Single-allocation agent pipeline
The system MUST run an agent job as one unprivileged Nomad batch allocation that clones the repository, runs the coding agent, reviews the result, pushes a branch, and can open a pull request.

Code: `internal/nomad/agent.go:132`, `internal/nomad/scripts/agent-runner.sh:20`

#### Scenario: Unprivileged container
- **WHEN** an agent job spec is generated
- **THEN** the Docker task sets `privileged` to false and does not mount a Docker socket

#### Scenario: Result line
- **WHEN** the runner finishes
- **THEN** it prints one `JOBFORGE_RESULT` JSON line containing the branch, pull request URL, verdict, iteration count, findings count, and status

#### Scenario: Signal still reports a result
- **WHEN** the runner receives SIGTERM
- **THEN** it prints a `JOBFORGE_RESULT` line with status `failed` before exiting

#### Scenario: Repository without a review catalog
- **WHEN** the checkout has no `.sourced-review/catalog.yaml`
- **THEN** the runner skips the trust step and reviews with the central catalog

#### Scenario: Review connection omitted
- **WHEN** an agent job has no `review.connection`
- **THEN** the runner reviews with the sourced-review configuration in the agent image

#### Scenario: Insufficient evidence
- **WHEN** the review verdict is `Insufficient evidence`
- **THEN** the runner logs the evidence gaps, and pushes the branch only when `review.on_insufficient_evidence` is `warn`

#### Scenario: Pull request content
- **WHEN** the runner opens a pull request
- **THEN** the title contains the first non-empty line of the task, and the agent's notes on rejected findings are in the description and not in a commit

### Requirement: Agent jobs count toward the owner limit
The system MUST count a job in `AGENT_RUNNING` or `REVIEWING` toward the owner's concurrent job limit.

Code: `internal/storage/consul.go:699`

#### Scenario: Limit reached by an agent job
- **WHEN** an owner with a limit of one has an agent job in `REVIEWING` and submits another job
- **THEN** the submission is rejected

### Requirement: Timeout enforcement
The system MUST kill an agent job that is still running after its configured timeout.

Code: `internal/nomad/timeout.go:49`, `internal/server/server.go:907`

#### Scenario: Agent timeout
- **WHEN** an agent job stays in `AGENT_RUNNING` or `REVIEWING` past `agent.timeout`
- **THEN** the monitor marks the job failed and kills the Nomad allocation

#### Scenario: Step deadline is a GNU interval
- **WHEN** an agent job spec is generated
- **THEN** `STEP_TIMEOUT` and `AGENT_TIMEOUT` are whole seconds, which GNU `timeout` and `sleep` accept

### Requirement: Agent webhooks
The system MUST emit `agent.completed` when an agent job succeeds and `agent.failed` when it fails.

Code: `internal/server/server.go:2140`

#### Scenario: Successful agent job
- **WHEN** an agent job transitions to `SUCCEEDED`
- **THEN** a webhook is sent with event `agent.completed` when a webhook URL is configured

#### Scenario: Last review still requires changes
- **WHEN** an agent job finishes with result status `changes_required`
- **THEN** the job is `SUCCEEDED` and the webhook event is `agent.completed`

#### Scenario: Failed agent job
- **WHEN** the runner fails or the monitor kills the job after `agent.timeout`, so that the job transitions to `FAILED`
- **THEN** a webhook is sent with event `agent.failed` when a webhook URL is configured

### Requirement: Follow-up build
The system MUST submit a build job on the agent's pushed branch when follow-up is enabled, the result names that branch, and the checkout contains the configured Dockerfile. The system MUST skip the follow-up when the agent result is missing or its status is `changes_required`. The follow-up MUST be submitted once, whichever of the monitor and the status endpoints observes the completion first.

Code: `internal/nomad/agent.go:471`, `internal/server/server.go:2073`

#### Scenario: Dockerfile present
- **WHEN** an agent job succeeds with follow-up enabled, a branch in the result, and the Dockerfile present
- **THEN** a build job is submitted for that branch

#### Scenario: Review still requires changes
- **WHEN** an agent job finishes with follow-up enabled and result status `changes_required`
- **THEN** the pull request is opened and no follow-up build is submitted

#### Scenario: Result missing
- **WHEN** an agent job finishes with follow-up enabled and no parsed agent result
- **THEN** no follow-up build is submitted
