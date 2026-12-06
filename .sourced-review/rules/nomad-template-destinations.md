---
id: jf.nomad-template-destinations
skill: correctness
scope: ["internal/nomad/*.go", "internal/nomad/scripts/**", "deploy/**"]
level: advisory
source: "Review lesson: user-supplied feedback on PR #2, finding correctness:b002:agent-runner-entrypoint-path"
exceptions:
  - "Non-docker task drivers (exec, raw_exec) lay out task directories differently; check the driver before applying this."
---
In a Nomad docker task, a template `DestPath` relative to the task working
directory (`local/x`, `secrets/x`) and the absolute in-container path (`/local/x`,
`/secrets/x`) name the same file. Nomad renders relative destinations under the
task directory, and the docker driver bind-mounts that directory's `local/` at
`/local` and `secrets/` at `/secrets`. Do not report a mismatch between the two
forms as a defect. A real path defect needs a destination outside those
directories, a different task, or a non-docker driver.

Evidence:
- Feedback: a review of PR #2 (run 20261205T151100-7ddb095f1f, head 1b7713e)
  blocked on `DestPath: local/agent-runner.sh` (internal/nomad/agent.go:294)
  versus the task argument `/local/agent-runner.sh` (internal/nomad/agent.go:220).
  The user rejected it on verification.
- Base convention at 6de4fd5: internal/nomad/jobs.go:1060 renders the relative
  `secrets/vault-%d.env`, alongside absolute `/secrets/...` destinations such as
  internal/nomad/jobs.go:987.
- Nomad docs: the template `destination` is "relative to the task working
  directory" (https://developer.hashicorp.com/nomad/docs/job-specification/template).
  The filesystem concepts page shows a docker container's binds as
  `<alloc>/<task>/local:/local` and `<alloc>/<task>/secrets:/secrets`
  (https://developer.hashicorp.com/nomad/docs/concepts/filesystem).

Limitations: the mount layout comes from an example in the docs, not a stated
guarantee. No allocation was run to confirm it, so code that must be portable
should read `NOMAD_TASK_DIR` and `NOMAD_SECRETS_DIR`.
