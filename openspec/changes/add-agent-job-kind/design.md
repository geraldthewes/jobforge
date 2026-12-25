## Context
Jobforge is a build → test → publish state machine. Agent work needs a different job shape: one checkout, one allocation, and a git host at the end.

## Goals / Non-Goals
- Goals: one batch allocation; opencode headless; sourced-review loop; GitHub and Gitea pull requests; backward-compatible build jobs.
- Non-Goals: multi-allocation stages, parallel agents, issue queues, cost accounting, an external log store, devpod integration.

## Decisions
- Decision: `kind` defaults to `build`. Agent jobs validate `agent`, `review`, and `output` instead of image fields.
- Decision: the runner is an embedded shell script. Git host HTTP calls live in `internal/githost` and are mirrored by the script.
- Decision: opencode is `opencode run --standalone --auto`. The agent image configures opencode and sourced-review for the local `large` and `fast` models only, so no provider key is needed and code does not leave the cluster. A job can still set `review.connection` with a key from Vault.
- Decision: review verdicts come from the JSON document, not the process exit code.
- Decision: Consul log values keep a head and a tail under 256KB. The limit covers all phases of a job together, for build jobs too. The logs endpoint still returns full build, test, and publish logs while Nomad has them.
- Decision: the monitor kills agent jobs that pass `agent.timeout`.
- Decision: the monitor and the status endpoints share one locked refresh, and a finished job is never re-evaluated. Nomad reports a killed allocation as complete.
- Decision: Consul keeps an index of unfinished jobs, one key per job under `active/` with the owner as its value. The monitor and the owner limit read it instead of every stored job. The server rebuilds it at startup and every 15 minutes, so jobs stored by an older version are found.
- Decision: a branch whose last review requires changes gets a pull request but no follow-up build.

## Risks / Trade-offs
- OpenCode flags and the `@opencode/cli` package name follow the published docs and can move.
- Build and test timeouts stay unenforced. Enforcing them can stop builds that work today, so it is a separate change.
- A follow-up build clones with git credentials when `/secrets/git-creds` exists. Public clones are unchanged.

## Migration Plan
Existing job specs omit `kind` and keep the current pipeline. No stored job rewrite is required.

## Open Questions
- None for the MVP. Multi-allocation fan-out stays deferred.
