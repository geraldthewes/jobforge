# Change: Add an agent job kind

## Why
Jobforge can build, test, and publish an image, but it cannot run a coding agent that implements a task, reviews the diff, and opens a pull request.

## What Changes
- Add `kind: agent` beside the existing build pipeline. Build jobs stay the default.
- Run clone, opencode, sourced-review, push, and pull-request creation in one unprivileged Nomad allocation.
- Use only the local `large` and `fast` models by default, configured in the agent image.
- Record `JOBFORGE_RESULT`, enforce `agent.timeout`, and emit `agent.completed` / `agent.failed`.
- Optionally submit the existing build/test job on the pushed branch when a Dockerfile is present.

## Impact
- Affected specs: agent-pipeline, nomad-build-service
- Affected code: `pkg/types`, `internal/githost`, `internal/nomad`, `internal/server`, `deploy/agent`, `examples/agent-job.yaml`

## Approval
Approved by Gerald on 2026-12-25, after implementation.
