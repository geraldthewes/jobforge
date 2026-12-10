## ADDED Requirements

### Requirement: Build clone credentials
When a build job renders git credentials to `/secrets/git-creds`, the build phase MUST use the token or password from that file for an http(s) clone. The repository URL and git ref MUST be shell-quoted.

#### Scenario: Credentials file present
- **WHEN** a build job renders `/secrets/git-creds` and that file exports `GIT_TOKEN` or `GIT_PASSWORD`
- **THEN** an https clone URL embeds that secret and the checkout uses the configured git ref

#### Scenario: Credentials file absent
- **WHEN** a build job has no rendered git credentials file
- **THEN** the build clones the configured repository URL directly

### Requirement: Phase timeout enforcement
The monitor MUST fail and kill a build job that stays in `BUILDING` past `build_timeout`, in `TESTING` past `test_timeout`, or in `PUBLISHING` past the build timeout.

#### Scenario: Build phase exceeds its timeout
- **WHEN** a build job remains in `BUILDING` longer than `build_timeout`
- **THEN** the monitor marks the job failed and kills the Nomad allocation
