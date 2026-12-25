## ADDED Requirements

### Requirement: Build clone credentials
When a build job renders git credentials to `/secrets/git-creds`, the build phase MUST use the token or password from that file for an http(s) clone. The repository URL and git ref MUST be shell-quoted.

#### Scenario: Credentials file present
- **WHEN** a build job renders `/secrets/git-creds` and that file exports `GIT_TOKEN` or `GIT_PASSWORD`
- **THEN** an https clone URL embeds that secret and the checkout uses the configured git ref

#### Scenario: Credentials file absent
- **WHEN** a build job has no rendered git credentials file
- **THEN** the build clones the configured repository URL directly

#### Scenario: Credentials file without a token or password
- **WHEN** a build job renders `/secrets/git-creds` and that file exports neither `GIT_TOKEN` nor `GIT_PASSWORD`
- **THEN** the build clones the configured repository URL directly, so a private repository fails at the clone

### Requirement: Final job status
The system MUST NOT change the status of a job that is `SUCCEEDED` or `FAILED` when its status is read.

#### Scenario: Status of a killed job
- **WHEN** a job was marked `FAILED` and Nomad reports its stopped allocation as complete
- **THEN** a status request returns `FAILED` and the stored job is unchanged
