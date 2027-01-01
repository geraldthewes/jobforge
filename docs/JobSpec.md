# Job Specification

This document describes the complete job configuration schema for the Nomad Build Service.

## Overview

Job configurations can be provided in either **JSON** or **YAML** format. The CLI tool supports YAML with a two-file approach (global + per-build), while the JSON-RPC APIs accept either format.

## Job kind

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `kind` | string | `build` | `build` runs the build/test/publish pipeline. `agent` runs the coding-agent pipeline, or only a review when `agent.type` is `sourced-review`. |

Build jobs use the required fields below. Agent jobs require `owner`, `repo_url`, `git_ref`, `agent`, `review`, and `output` instead of `dockerfile_path`, `image_name`, and `registry_url`. [Review jobs](#review-jobs) are agent jobs without `output`.

## Required Fields

These fields **must** be provided in every **build** job:

| Field | Type | Description | Example |
|-------|------|-------------|---------|
| `owner` | string | Job owner/team identifier | `"myteam"` |
| `repo_url` | string | Git repository URL (HTTP/HTTPS) | `"https://github.com/org/repo.git"` |
| `image_name` | string | Base name for Docker image | `"myservice"` |
| `image_tags` | array[string] | Image tags to apply | `["v1.0.0", "latest"]` |
| `registry_url` | string | Target registry URL | `"registry.example.com:5000/myapp"` |

## Optional Fields with Defaults

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `git_ref` | string | `"main"` | Git branch, tag, or commit SHA |
| `dockerfile_path` | string | `"Dockerfile"` | Path to Dockerfile in repo |
| `dockerfile_context` | string | `"."` | Build context directory (see below) |
| `git_credentials_path` | string | - | Vault path for Git credentials |
| `registry_credentials_path` | string | - | Vault path for registry credentials |

### Dockerfile Context

The `dockerfile_context` field specifies the build context directory for Docker builds. This is essential when:
- Your Dockerfile is in a subdirectory
- The Dockerfile contains `COPY` or `ADD` commands that reference files relative to its own directory

**Example:** If your Dockerfile is at `myapp/Dockerfile` and contains `COPY requirements.txt .`, by default the build will fail because it looks for `requirements.txt` at the repository root. Setting `dockerfile_context: myapp/` fixes this by making the build context the `myapp/` directory.

```yaml
# Dockerfile in subdirectory with relative COPY commands
dockerfile_path: nvidia-privacy-model-service/Dockerfile.gpu
dockerfile_context: nvidia-privacy-model-service/
```

This generates the equivalent of:
```bash
docker build -f nvidia-privacy-model-service/Dockerfile.gpu -t image nvidia-privacy-model-service/
```

**Validation rules:**
- Must be a relative path (cannot start with `/`)
- Cannot contain `..` (path traversal is not allowed)
- Defaults to `.` (repository root) if not specified

## Optional Fields

### Testing Configuration

Test configuration is specified under the `test` key, which groups all test-related settings.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `test.commands` | array[string] | `[]` | Commands to run in test phase |
| `test.entry_point` | boolean | `false` | Test container's ENTRYPOINT |
| `test.env` | map[string]string | `{}` | Environment variables for test containers |
| `test.vault_policies` | array[string] | `[]` | Vault policies for secret access |
| `test.vault_secrets` | array[VaultSecret] | `[]` | Vault secrets to inject as env vars |
| `test.resource_limits` | ResourceLimits | - | Per-test resource overrides |
| `test.timeout` | duration | `15m` | Maximum test phase duration |

**Note**: If both `test.commands` and `test.entry_point` are empty/false, the test phase is **skipped**.

#### GPU and Node Constraint Configuration

For GPU-accelerated workloads or specific node targeting, additional test configuration options are available:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `test.gpu_required` | boolean | `false` | Enable NVIDIA GPU runtime and automatically constrain to GPU-capable nodes |
| `test.gpu_count` | integer | `0` | **Deprecated** - GPU allocation is controlled via `NVIDIA_VISIBLE_DEVICES` env var |
| `test.gpu_compute_capability` | string | - | Minimum GPU compute capability (e.g., "7.5" for Turing+). Requires nodes to have `meta.gpu_compute_capability` set. |
| `test.gpu_node_pin` | string | - | Pin to a specific GPU node (e.g., "gpu005") for dedicated workloads. Bypasses shared/dedicated scheduling. |
| `test.constraints` | array[Constraint] | `[]` | Custom Nomad node constraints for test job placement |

**Constraint Type**:

Each constraint specifies a Nomad node attribute to match:

| Field | Type | Description |
|-------|------|-------------|
| `attribute` | string | Node attribute to match (e.g., `"${meta.gpu-capable}"`, `"${node.datacenter}"`) |
| `value` | string | Expected attribute value |
| `operand` | string | Comparison operator: `"="`, `"!="`, `"regexp"`, `">="`, `"<="`, etc. |

**GPU Requirements**:
- GPU-capable Nomad nodes must have the `meta.gpu-capable = "true"` attribute set
- The Docker driver must support the NVIDIA runtime (`runtime = "nvidia"`)
- GPU tests automatically get the GPU capability constraint added
- **GPU allocation** is controlled via environment variables, NOT Nomad device plugins:
  - `NVIDIA_VISIBLE_DEVICES` defaults to `"all"` when `gpu_required: true`
  - You can override by setting `NVIDIA_VISIBLE_DEVICES` in `test.env` (e.g., `"0"`, `"0,1"`)
  - This approach works without requiring Nomad NVIDIA device plugins

**GPU Compute Capability**:

The `gpu_compute_capability` field allows specifying a minimum GPU architecture requirement. This is useful when your workload requires specific CUDA features only available on newer GPUs.

| Compute Capability | Architecture | Example GPUs |
|-------------------|--------------|--------------|
| 6.1 | Pascal | GTX 1080Ti, GTX 1070 |
| 7.0 | Volta | Tesla V100 |
| 7.5 | Turing | RTX 2080, RTX 2070 |
| 8.0 | Ampere | A100 |
| 8.6 | Ampere | RTX 3080, RTX 3090 |
| 8.9 | Ada Lovelace | RTX 4090, RTX 4080 |

**Node Setup**: Nomad nodes with GPUs should have appropriate metadata configured:
```hcl
client {
  meta {
    "gpu-capable" = "true"
    "gpu_compute_capability" = "7.5"  # For RTX 2080
    "gpu-dedicated" = "true"          # Set only on dedicated GPU nodes
  }
}
```

**GPU Node Scheduling**:

GPU jobs are scheduled using static node metadata constraints, providing clean and predictable scheduling:

| Node Type | Nodes | `meta.gpu-dedicated` | Purpose |
|-----------|-------|---------------------|---------|
| Shared | gpu001, gpu003, gpu006, gpu007 | (not set) | General GPU jobs from jobforge |
| Dedicated | gpu002, gpu005, gx10-d8ce | `"true"` | Reserved for ollama, nemotron, llama-swap |

**How it works**:
- When `gpu_required: true`, jobforge adds a constraint: `${meta.gpu-dedicated} != "true"`
- This automatically excludes dedicated nodes and schedules on shared GPU nodes
- No prestart tasks or Consul KV polling - just clean Nomad constraints
- If you need to run on a dedicated node, use `gpu_node_pin` to override

**GPU Node Pinning**:

Use `gpu_node_pin` when you need to run a job on a specific GPU node:

```yaml
test:
  entry_point: true
  gpu_required: true
  gpu_node_pin: "gpu005"  # Run specifically on gpu005
```

When `gpu_node_pin` is set:
- The job is pinned to the specified node via `${node.unique.name} = "<node-name>"`
- The `gpu-dedicated` exclusion constraint is NOT added (since you're explicitly choosing the node)
- The `gpu-capable` constraint is still added

**Use cases for node pinning**:
- Testing with specific GPU hardware configurations
- Running on dedicated nodes with special permissions
- Debugging node-specific issues

**Examples**:

```yaml
# Run specific test commands
test:
  commands:
    - /app/run-tests.sh
    - /app/validate.sh

# Test the entrypoint
test:
  entry_point: true

# Test with environment variables
test:
  entry_point: true
  env:
    S3_TRANSCRIBER_BUCKET: "ai-storage"
    S3_TRANSCRIBER_PREFIX: "transcriber"
    OLLAMA_HOST: "http://10.0.1.12:11434"
    AWS_REGION: "us-east-1"
    NVIDIA_VISIBLE_DEVICES: "all"

# Complete test configuration
test:
  commands:
    - npm test
    - npm run lint
  env:
    NODE_ENV: "test"
    DATABASE_URL: "postgres://test:test@localhost/testdb"
  resource_limits:
    cpu: "2000"
    memory: "4096"
    disk: "10240"
  timeout: 20m

# Test with Vault secrets
test:
  entry_point: true
  vault_policies:
    - transcription-policy
  vault_secrets:
    - path: "secret/data/aws/transcription"
      fields:
        access_key_id: "AWS_ACCESS_KEY_ID"
        secret_access_key: "AWS_SECRET_ACCESS_KEY"
        region: "AWS_DEFAULT_REGION"
    - path: "secret/data/ml/tokens"
      fields:
        hf_token: "HUGGING_FACE_HUB_TOKEN"

# GPU-accelerated test (ML/AI workload)
test:
  entry_point: true
  gpu_required: true  # Enables nvidia runtime, constrains to GPU nodes, auto-sets NVIDIA_VISIBLE_DEVICES=all
  env:
    CUDA_VISIBLE_DEVICES: "0,1"    # Optional: CUDA-specific GPU selection
  vault_policies:
    - ml-secrets-policy
  vault_secrets:
    - path: "secret/data/ml/api-keys"
      fields:
        api_key: "ML_API_KEY"
  resource_limits:
    cpu: "8000"
    memory: "16384"
    disk: "20480"

# Test with custom node constraints
test:
  commands:
    - /app/run-tests.sh
  constraints:
    - attribute: "${node.datacenter}"
      value: "us-west-2"
      operand: "="
    - attribute: "${meta.storage-type}"
      value: "ssd"
      operand: "="
  env:
    TEST_REGION: "us-west-2"

# GPU test requiring Turing or newer architecture (RTX 20xx+)
test:
  entry_point: true
  gpu_required: true
  gpu_compute_capability: "7.5"  # Requires Turing (RTX 2080) or newer
  env:
    CUDA_VISIBLE_DEVICES: "0"
```

#### External Python Tests Configuration

For web services where you need to test the API from outside the container, you can run external Python tests using `python-executor`:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `test.python_cwd` | string | - | Working directory for python tests (relative to repo root) |
| `test.python_file` | string | - | Python test file to run (e.g., `"test_api.py"`) |
| `test.python_requirements` | string | - | Requirements file for dependencies (e.g., `"requirements.txt"`) |
| `test.health_endpoint` | string | `"/health"` | Health check endpoint to poll before running tests |
| `test.health_timeout` | integer | `60` | Seconds to wait for health check |
| `test.container_port` | integer | `8080` | Port the container exposes for the web service |
| `test.python_env` | map[string]string | `{}` | Environment variables passed to python-executor process (separate from container `env`) |

**How It Works**:

1. The container is started as a long-running service (Nomad service job)
2. The CLI waits for the health endpoint to respond with 2xx status
3. The CLI runs `python-executor run --file <python_file> [--requirements <python_requirements>]` with `SERVICE_HOST` and `SERVICE_PORT` environment variables
4. python-executor runs the tests against the running container
5. Test results are reported back to the server
6. If tests pass, the publish phase continues; otherwise, the job fails

**Requirements**:
- The `--watch` flag is **required** when using python tests (auto-enabled when `python_file` is set)
- `python-executor` must be installed on the machine running the CLI
- The test code must be in the git repository (referenced by `python_cwd`)
- The container must expose an HTTP server and respond to health checks
- Python tests are **exclusive** - cannot be combined with `commands` or `entry_point`

**Environment Variables Injected**:
- `SERVICE_HOST` - IP address of the running test container
- `SERVICE_PORT` - Dynamic port assigned by Nomad
- All variables from `python_env` map (if specified)

**Difference between `env` and `python_env`:**
- `env` - Environment variables for the Docker container (the service being tested)
- `python_env` - Environment variables for the python-executor process (the test runner)

Use `python_env` when your Python test code needs configuration values such as API keys for external services, test timeouts, or pytest options.

**Example**:

```yaml
# External Python tests for a web service
test:
  python_cwd: "tests"
  python_file: "test_api.py"
  python_requirements: "requirements.txt"
  health_endpoint: "/health"
  health_timeout: 120
  container_port: 8080
  # Environment variables for the container (service under test)
  env:
    LOG_LEVEL: "debug"
  # Environment variables for python-executor (test runner)
  python_env:
    TEST_API_KEY: "test-key-12345"
    TEST_TIMEOUT: "30"
    PYTEST_VERBOSITY: "2"
  vault_policies:
    - api-secrets-policy
  vault_secrets:
    - path: "secret/data/api/credentials"
      fields:
        api_key: "API_KEY"
```

**Usage**:

```bash
# Python tests require --watch flag
jobforge submit-job build.yaml --watch

# Output will show:
# [12:34:56] 🔨 Status: BUILDING | Phase: build
# [12:35:42] 🐍 Status: TESTING_EXTERNAL | Phase: test
#
# [12:35:45] 🐍 Starting external Python tests...
# Waiting for test container endpoint...
# Test container running at 10.0.1.15:21654
# Waiting for health check at http://10.0.1.15:21654/health (timeout: 120s)...
# Health check passed!
# Running Python tests...
# [python-executor output...]
# Python tests completed successfully in 15.3s
#
# [12:36:10] 📦 Status: PUBLISHING | Phase: publish
# [12:36:45] ✅ Status: SUCCEEDED | Phase: publish
#
# ✅ Job completed successfully
```

#### Vault Secrets Configuration

**VaultSecret Type**:

Each vault secret has two required fields:

| Field | Type | Description |
|-------|------|-------------|
| `path` | string | Vault secret path (KV v2 format: `secret/data/...`) |
| `fields` | map[string]string | Mapping of Vault field names to container environment variable names |

**Field Mapping Syntax**:

The `fields` map uses this format:
```yaml
fields:
  <vault_field_name>: "<CONTAINER_ENV_VAR_NAME>"
```

- **LEFT side** (key): The field name **stored in Vault**
- **RIGHT side** (value): The environment variable name **set in the Docker container**

**Example**:
```yaml
vault_secrets:
  - path: "secret/data/ml/api-keys"
    fields:
      openai_key: "OPENAI_API_KEY"        # Vault field "openai_key" → Container env var OPENAI_API_KEY
      anthropic_key: "ANTHROPIC_API_KEY"  # Vault field "anthropic_key" → Container env var ANTHROPIC_API_KEY
```

If you stored secrets in Vault like this:
```bash
vault kv put secret/ml/api-keys \
  openai_key="sk-proj-abc123..." \
  anthropic_key="sk-ant-xyz789..."
```

Then your test container will receive these environment variables:
- `OPENAI_API_KEY=sk-proj-abc123...`
- `ANTHROPIC_API_KEY=sk-ant-xyz789...`

**How It Works**:

1. The build service creates Vault templates for each secret source
2. During test execution, Vault automatically injects secrets as environment variables
3. Test containers receive the environment variables with the names you specified
4. Secrets are never logged or exposed in job configurations

**Requirements**:

- `vault_policies` is **required** when `vault_secrets` are specified
- Vault policies must grant read access to the specified secret paths
- Secret paths must use Vault KV v2 format (`secret/data/...`)
- The Nomad cluster must have Vault integration configured

**Common Use Cases**:

```yaml
# AWS credentials
# Vault storage: vault kv put secret/aws/s3-credentials access_key="AKIA..." secret_key="..."
test:
  vault_policies: ["aws-policy"]
  vault_secrets:
    - path: "secret/data/aws/s3-credentials"
      fields:
        access_key: "AWS_ACCESS_KEY_ID"        # LEFT=Vault field, RIGHT=Container env var
        secret_key: "AWS_SECRET_ACCESS_KEY"

# Machine Learning API tokens
# Vault storage: vault kv put secret/ml/api-keys openai_key="sk-..." anthropic_key="sk-ant-..."
test:
  vault_policies: ["ml-api-policy"]
  vault_secrets:
    - path: "secret/data/ml/api-keys"
      fields:
        openai_key: "OPENAI_API_KEY"           # LEFT=Vault field, RIGHT=Container env var
        anthropic_key: "ANTHROPIC_API_KEY"

# Database credentials
# Vault storage: vault kv put secret/postgres/test-db username="user" password="pass" host="db.example.com"
test:
  vault_policies: ["database-test-policy"]
  vault_secrets:
    - path: "secret/data/postgres/test-db"
      fields:
        username: "DB_USER"                    # LEFT=Vault field, RIGHT=Container env var
        password: "DB_PASSWORD"
        host: "DB_HOST"
```

### Resource Limits

Resource limits can be specified globally or per-phase. Per-phase limits override global limits.

#### Global Resource Limits (Legacy)

```yaml
resource_limits:
  cpu: "2000"      # MHz
  memory: "4096"   # MB
  disk: "20480"    # MB
```

Applies to all phases (build, test, publish) unless overridden.

#### Per-Phase Resource Limits (Recommended)

```yaml
resource_limits:
  build:
    cpu: "2000"
    memory: "4096"
    disk: "20480"
  test:
    cpu: "1000"
    memory: "2048"
    disk: "10240"
  publish:
    cpu: "1000"
    memory: "2048"
    disk: "10240"
```

**Default values** (if not specified):
- CPU: `1000` MHz
- Memory: `2048` MB
- Disk: `10240` MB

### Timeouts

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `build_timeout` | duration | `30m` | Maximum build phase duration |
| `test_timeout` | duration | `15m` | Maximum test phase duration |

**Duration format**: Use Go duration strings like `"30m"`, `"1h30m"`, `"45s"`.

### Build Cache

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `clear_cache` | boolean | `false` | Clear Buildah layer cache before build |

### Webhooks

Configure HTTP webhooks for build notifications:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `webhook_url` | string | - | URL to POST notifications |
| `webhook_secret` | string | - | HMAC secret for signature verification |
| `webhook_on_success` | boolean | `true` | Send webhook on success |
| `webhook_on_failure` | boolean | `true` | Send webhook on failure |
| `webhook_headers` | map[string]string | - | Custom HTTP headers |

Status and history responses show `[REDACTED]` instead of `webhook_secret` and the values of `webhook_headers`. The job record in Consul keeps the real values, because the service signs and sends webhooks from it. Fill them in again before you resubmit a config copied from a response.

#### Webhook Payload Format

When a webhook is triggered, the service sends an HTTP POST request with the following characteristics:

**HTTP Headers:**
```
Content-Type: application/json
User-Agent: nomad-build-service/1.0
X-Webhook-Signature: sha256=<hmac-signature>  # If webhook_secret is configured
<custom-headers>  # Any headers specified in webhook_headers
```

**JSON Payload:**
```json
{
  "job_id": "abc123def456",
  "status": "SUCCEEDED",
  "timestamp": "2024-01-15T10:30:45Z",
  "duration": 125000000000,
  "owner": "myteam",
  "repo_url": "https://github.com/myorg/myservice.git",
  "git_ref": "main",
  "image_name": "myservice",
  "image_tags": ["v1.0.0", "latest"],
  "phase": "publish",
  "error": "",
  "logs": {
    "build": "...",
    "test": "...",
    "publish": "..."
  },
  "metrics": {
    "job_start": "2024-01-15T10:28:40Z",
    "job_end": "2024-01-15T10:30:45Z",
    "build_start": "2024-01-15T10:28:40Z",
    "build_end": "2024-01-15T10:29:30Z",
    "test_start": "2024-01-15T10:29:31Z",
    "test_end": "2024-01-15T10:30:15Z",
    "publish_start": "2024-01-15T10:30:16Z",
    "publish_end": "2024-01-15T10:30:45Z",
    "published_images": [
      {
        "name": "registry.example.com:5000/myapp/myservice:v1.0.0",
        "size_bytes": 125000000,
        "size_human": "119.2 MB"
      }
    ]
  }
}
```

**Payload Fields:**

| Field | Type | Description |
|-------|------|-------------|
| `job_id` | string | Unique job identifier |
| `status` | string | Job status: `SUCCEEDED`, `FAILED`, `BUILDING`, `TESTING`, `PUBLISHING` |
| `timestamp` | string (RFC3339) | When the webhook was triggered |
| `duration` | number (nanoseconds) | Total job duration (if completed) |
| `owner` | string | Job owner from config |
| `repo_url` | string | Git repository URL |
| `git_ref` | string | Git branch/tag/commit, or `pull/<number>/head` for a review job with `review.pr` |
| `image_name` | string | Docker image name |
| `image_tags` | array[string] | Applied image tags |
| `phase` | string | Current or failed phase: `build`, `test`, `publish` |
| `error` | string | Error message (only present on failure) |
| `logs` | object | Phase-specific logs (optional) |
| `metrics` | object | Timing metrics for each phase (optional) |
| `result_branch` | string | Work branch of a combined agent job. A failed job may not have pushed it |
| `pr_url` | string | Pull request that a combined agent job opened |
| `verdict` | string | Verdict of the last review |
| `iterations` | number | Number of reviews in a combined agent job |
| `findings_count` | number | Number of findings in a review job. In a combined agent job, the findings that matched `review.fix_on`, added up over all reviews |
| `run_id` | string | sourced-review run of a [review job](#review-jobs) |
| `s3_uri` | string | S3 location of a review job's report |

The fields from `result_branch` on are only sent when an agent job has a result. They are left out when empty or 0, except `findings_count`, which is also sent when it is 0.

**HMAC Signature Verification:**

If `webhook_secret` is configured, verify the webhook authenticity:

```python
# Python example
import hmac
import hashlib

def verify_webhook(payload_bytes, signature_header, secret):
    expected = hmac.new(
        secret.encode('utf-8'),
        payload_bytes,
        hashlib.sha256
    ).hexdigest()
    expected_sig = f"sha256={expected}"
    return hmac.compare_digest(expected_sig, signature_header)

# Usage
signature = request.headers.get('X-Webhook-Signature')
is_valid = verify_webhook(request.body, signature, 'my-secret-key')
```

```bash
# Bash example
PAYLOAD='{"job_id":"abc123",...}'
SECRET="my-secret-key"
EXPECTED="sha256=$(echo -n "$PAYLOAD" | openssl dgst -sha256 -hmac "$SECRET" | cut -d' ' -f2)"
# Compare with X-Webhook-Signature header
```

**Webhook Events:**

Webhooks are sent for these events (configurable via `webhook_on_success`/`webhook_on_failure`):
- Job completed successfully (status: `SUCCEEDED`)
- Job failed (status: `FAILED`)
- Build phase failed
- Test phase failed

**Retry Behavior:**
- Failed webhooks are retried up to 3 times
- Exponential backoff between retries (1s, 2s, 3s)
- 30-second timeout per request

## Agent jobs

An agent job is one Nomad batch allocation. The container is unprivileged (`privileged: false`) and does not mount a Docker socket. Tests the agent runs must not need Docker.

This section describes the combined pipeline, which runs when `agent.type` is not set. For `agent.type: sourced-review` see [Review jobs](#review-jobs).

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `agent.type` | string | - | Omit for the combined pipeline. `sourced-review` runs only a review. |
| `agent.task` | string | - | Task text. Set this or `agent.task_path`, not both. |
| `agent.task_path` | string | - | Path inside the repo whose contents are the task. |
| `agent.image` | string | - | Agent image. Build and push it with `make agent-push`; see `deploy/agent/Dockerfile`. |
| `agent.cli` | string | `opencode` | Built-in command is opencode. Another CLI requires `agent.command_template`. |
| `agent.model` | string | - | Passed as `opencode run --model`. The agent image has two local models, `large/large` (used when this is empty) and `fast/fast`. |
| `agent.command_template` | string | - | Shell command (`bash -c`) that replaces the implement step. `$TASK_FILE`, `$REPO`, and `$AGENT_MODEL` are set. |
| `agent.vault_policies` | array[string] | - | Nomad Vault policies for the agent task. Required when `agent.vault_secrets` is set. The secrets must be readable by the Vault role `nomad-workloads`, which the task uses. `nomad-build-service` covers `secret/data/git/*` and `secret/data/build/*`. |
| `agent.vault_secrets` | array[VaultSecret] | - | Git tokens and any LLM key, injected as environment variables. |
| `agent.timeout` | duration | `60m` | Overall deadline. Zero uses this default. A negative value is rejected. The monitor kills the job when the deadline passes. |
| `agent.step_timeout` | duration | `20m` | Per-step GNU `timeout` around clone, opencode, review, push, and the pull-request call. Zero uses this default. The runner receives the value as whole seconds. |
| `agent.resource_limits` | object | 2000 CPU / 4096 MB / 20480 MB | CPU MHz, memory MB, disk MB. |
| `agent.follow_up_build.enabled` | bool | `false` | After a successful agent run, submit a build job on the pushed branch. Skipped when the last review verdict is `Changes required`. |
| `agent.follow_up_build.dockerfile_path` | string | `Dockerfile` | Skipped when this file is absent from the checkout. |
| `agent.follow_up_build.dockerfile_context` | string | - | Build context relative to the repository root. |
| `agent.follow_up_build.image_name` | string | - | Required when follow-up is enabled. |
| `agent.follow_up_build.registry_url` | string | - | Required when follow-up is enabled. |
| `agent.follow_up_build.registry_credentials_path` | string | job `registry_credentials_path` | Vault path for registry credentials. Falls back to the job-level path. |
| `agent.follow_up_build.image_tags` | array[string] | job id | Extra tags for the follow-up build. The job id is always a tag. Avoid `latest`: the branch has not been merged. |
| `agent.follow_up_build.build_timeout` | duration | service default | `build_timeout` of the follow-up job. Like every build timeout, it is recorded but not enforced yet. |
| `agent.follow_up_build.test` | TestConfig | - | Test phase of the follow-up build. |
| `review.connection` | object | - | Optional. When omitted, the review uses the image's [sourced-review.json](../deploy/agent/sourced-review.json): the local `large` and `fast` models, no API key. When set, `provider`, `model` and `credential_env` are required. |
| `review.connection.provider` | string | - | `anthropic`, `openai`, or `bedrock`. |
| `review.connection.model` | string | - | Model passed to `sourced-review configure`. |
| `review.connection.credential_env` | string | - | Environment variable that holds the review credential. |
| `review.connection.base_url` | string | - | Optional provider base URL. |
| `review.base` | string | - | When set, this branch wins over `output.base_branch` for the fetch base, `sourced-review --base`, and the pull-request base. |
| `review.check` | string | `local` | `local` or `prefer-ci`. Passed to `sourced-review run --check`. |
| `review.max_iterations` | int | `2` | Review/fix rounds. |
| `review.on_insufficient_evidence` | string | `fail` | `fail` stops the job without pushing, so the work is lost. `warn` pushes and opens the pull request with that verdict; a follow-up build still runs if enabled. Both log the evidence gaps. |
| `review.fix_on.dispositions` | array[string] | `["confirmed"]` | Dispositions sent back to the agent. |
| `review.fix_on.severities` | array[string] | `["critical","high"]` | Severities that qualify a finding. |
| `review.fix_on.blocks_merge` | bool | `true` | Also qualify findings with `blocks_merge: true`. |
| `review.catalog_root` | string | `/opt/sourced-review` | `sourced-review configure --catalog-root`. The directory that contains `catalog/catalog.yaml`. |
| `output.provider` | string | - | `github` or `gitea`. |
| `output.api_url` | string | `https://api.github.com` | Required for Gitea (server root, for example `https://gitea.example.com`). |
| `output.branch_prefix` | string | `agent/` | Prefix for `agent/jobforge-<id>`. |
| `output.base_branch` | string | `git_ref` | Fetch, review, and pull-request base when `review.base` is empty. |
| `output.open_pr` | bool | `true` | Open a pull request after pushing. |
| `output.token_env` | string | `GH_TOKEN` or `GITEA_TOKEN` | Environment variable that holds the git token. |

The agent container is a trust boundary. It receives the git token, and any model credential the job adds, in its environment so it can clone, push, and call the model. Use a short-lived token that can push and open pull requests only on the repositories this job is allowed to change.

The runner decides the review outcome from the JSON `verdict`, not the process exit code. `Ready` and `Ready with warnings` stop the loop. `Changes required` extracts confirmed findings that block merge or are critical/high (see `fix_on`) and asks opencode to fix them or explain the exception in `.jobforge-fix-notes.md`. That file is never committed; its text goes into the pull request description. When the last allowed review still says `Changes required`, the branch is pushed and the pull request is opened for a person to look at, but no follow-up build runs. `Insufficient evidence` fails or warns according to `on_insufficient_evidence`.

Before opencode edits the tree, the runner executes `sourced-review catalog trust --repo /work/repo` on the clean checkout. A repository without `.sourced-review/catalog.yaml` skips that step and is reviewed with the central catalog only. The runner also sets `XDG_DATA_HOME=/alloc/sr`, and adds `knowledge/reviews/` to `.git/info/exclude`.

The pull request title is `jobforge: ` followed by the first non-empty line of the task. `repo_url` must be an `http(s)` URL without credentials. `git_credentials_path` secrets may contain `username`, `password`, `token`, and `ssh_key`; absent fields are ignored, and a `token` wins over a `password`. Nomad passes them to the agent container as `GIT_USERNAME`, `GIT_PASSWORD`, `GIT_TOKEN`, and `GIT_SSH_KEY`; the rendered secret files are readable by root only.

Agent jobs count toward the per-owner limit (`MAX_CONCURRENT_BUILDS_PER_OWNER`) while they are `AGENT_RUNNING` or `REVIEWING`.

Pull requests are opened with the host REST API (`Authorization: Bearer` for GitHub, `Authorization: token` for Gitea). `gh` and `tea` are installed in the agent image for operators; the runner itself uses `curl` so the call matches the tested `internal/githost` helper.

Opencode is invoked as `opencode run --standalone --auto`, with `--model` when `agent.model` is set and `--file` pointing at the task. `--auto` approves permissions that are not explicitly denied, which a headless run needs in order to edit files. The image's [opencode.json](../deploy/agent/opencode.json) enables only the local `large` and `fast` models, which need no API key. To use another provider, change that file and rebuild the image.

A review on the local models can take longer than the default 20 minute `agent.step_timeout`, even for a small change. The sample below allows 40 minutes per step.

Statuses added for this pipeline are `AGENT_RUNNING` and `REVIEWING`. The stored result has `branch`, `pr_url`, `verdict`, `iterations`, `findings_count` (also when it is 0), and `status`. Webhook events are `agent.completed` and `agent.failed`.

```yaml
kind: agent
owner: factory
repo_url: https://github.com/example/service.git
git_ref: main
agent:
  task: "Add a health endpoint and unit tests."
  image: registry.cluster:5000/jobforge-agent:latest
  timeout: 120m
  step_timeout: 40m
  vault_policies: ["nomad-build-service"]
  vault_secrets:
    - path: secret/data/git/github
      fields:
        token: GH_TOKEN
review:
  check: local
  on_insufficient_evidence: warn
output:
  provider: github
  base_branch: main
```

For Gitea, set `output.provider: gitea` and `output.api_url` to the server root. Map the token into `GITEA_TOKEN` (the default `output.token_env`).

## Review jobs

An agent job with `agent.type: sourced-review` clones the repository, runs one [sourced-review](https://github.com/geraldthewes/sourced-review) of `git_ref` against a base, or of a [GitHub pull request](#review-a-github-pull-request), publishes the report to S3, and stops. It never commits, pushes, or opens a pull request. The container is unprivileged and has no Docker socket.

```yaml
kind: agent
owner: factory
repo_url: https://github.com/example/service.git
git_ref: my-branch
agent:
  type: sourced-review
  image: registry.cluster:5000/sourced-review:latest
  task: "Look closely at the retry logic"
  timeout: 120m
  vault_policies: ["nomad-build-service"]
  vault_secrets:
    - path: secret/data/git/github
      fields:
        token: GH_TOKEN
    - path: secret/data/build/review-s3
      fields:
        access_key: AWS_ACCESS_KEY_ID
        secret_key: AWS_SECRET_ACCESS_KEY
        region: AWS_REGION
review:
  base: main
  publish:
    bucket: my-reviews
    prefix: jobforge
```

The same job is in [examples/review-job.yaml](../examples/review-job.yaml).

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `owner`, `repo_url`, `git_ref` | string | - | Required, but `review.pr` replaces `git_ref`. `git_ref` is a branch, a tag, a commit that is on a branch or tag, or `HEAD` for the default branch. `repo_url` is an `http(s)` URL without credentials. |
| `git_credentials_path` | string | - | Optional Vault path of the git credentials, as for other agent jobs. |
| `agent.type` | string | - | `sourced-review`. |
| `agent.image` | string | - | Required. An image with bash, git, jq and sourced-review, and with `gh` for `review.pr`. |
| `agent.task` | string | - | Optional operator note: what the review should look for. |
| `agent.timeout` | duration | `60m` | The only deadline. There is no step timeout. |
| `agent.vault_policies`, `agent.vault_secrets` | array | - | Secrets for the review, see below. |
| `agent.resource_limits` | object | 2000 CPU / 4096 MB / 20480 MB | CPU MHz, memory MB, disk MB. |
| `review.base` | string | the repository's default branch | Branch, tag or commit to compare with. |
| `review.pr` | int | - | Number of a GitHub pull request to review instead of `git_ref`. |
| `review.publish.bucket` | string | - | Required. S3 bucket name. |
| `review.publish.prefix` | string | - | Required. The report goes to `s3://BUCKET/PREFIX/<run id>/`. |

The fields that only the combined pipeline uses are rejected: `output`, `agent.task_path`, `agent.cli`, `agent.model`, `agent.command_template`, `agent.step_timeout`, `agent.follow_up_build`, and every other `review` field.

### Review a GitHub pull request

Set `review.pr` instead of `git_ref` and `review.base`. The review then covers the pull request as published on GitHub, with its description, comments and CI results:

```yaml
repo_url: https://github.com/example/service.git
agent:
  type: sourced-review
  # image, timeout, vault_policies and vault_secrets as above
review:
  pr: 123
  publish:
    bucket: my-reviews
    prefix: jobforge
```

- `review.pr` together with `git_ref` or `review.base` is rejected. That includes a `git_ref` from a `-global` file.
- `repo_url` must be the pull request's base repository, on `https://github.com`. Review a Forgejo or Gitea change with `git_ref` and `review.base`.
- The image needs the GitHub CLI `gh`, and the job needs a GitHub token, also for a public repository. The token can come from any source in the table below; the runner gives it to `gh` as `GH_TOKEN`. It must be able to read the repository's contents, pull requests and Actions. The runner stops with an error when either is missing.
- Status shows `review.pr` in the config. The webhook `git_ref`, the locks, the active jobs, the history files and the job log name the pull request as `pull/123/head`, the ref that GitHub keeps for it.

### Config, secrets and result

**Review config in Consul.** The models come from the Consul key `<CONSUL_KEY_PREFIX>/config/sourced_review`, a JSON sourced-review config. The service reads it on every submit, so a change needs no restart, and gives it to the job as a file. A submit fails and names the key when the value is missing, empty, or not a JSON object; for a syntax error it gives the byte position. `catalog_root` in it is ignored: the runner uses the image's `SOURCED_REVIEW_CATALOG_ROOT`, or `/opt/sourced-review`. Name credentials by environment variable (`credential_env`) in this config; do not put secret values in it, because anyone who can read the Nomad job can read it.

**Vault secrets.** Map these environment variables with `agent.vault_secrets`:

| Variable | Needed for |
|----------|------------|
| `GH_TOKEN`, `GITHUB_TOKEN`, `GITEA_TOKEN`, or `git_credentials_path` | Cloning a private repository from GitHub, Gitea or Forgejo. The first one that is set is used. A token that can read the repository is enough. Public repositories need none, except with `review.pr`. |
| `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_REGION` | Uploading the report. Add `AWS_SESSION_TOKEN` for temporary keys and `AWS_ENDPOINT_URL_S3` for an S3-compatible server. |
| The `credential_env` names in the Consul config | Models that need an API key. |

The container is a trust boundary. sourced-review runs the checks that the reviewed branch's own catalog defines, in the container that holds these secrets. Those checks can read and send out the secrets, so:

- Review only branches and pull requests from people you trust with these secrets.
- Use short-lived credentials with the least access: a git token that can only read this repository, and S3 keys that can write only below `review.publish.prefix`.

When it reviews a `git_ref`, the runner removes the git token variables in the table, and the `GIT_TOKEN` and `GIT_PASSWORD` that `git_credentials_path` sets, from the environment of sourced-review and its checks after the clone. It keeps a variable that the review config names as a `credential_env`. This only limits accidental exposure: a hostile check can still get the token from the runner's process. With `review.pr` the token stays, because sourced-review needs it.

**Result.** Status moves through `AGENT_RUNNING` and `REVIEWING` to `SUCCEEDED` or `FAILED`. The status response has the result, and webhooks carry the same `run_id`, `verdict`, `findings_count` and `s3_uri`:

```json
"result": {
  "verdict": "Changes required",
  "findings_count": 3,
  "status": "succeeded",
  "run_id": "...",
  "s3_uri": "s3://my-reviews/jobforge/.../"
}
```

`SUCCEEDED` means that the review finished and its report is in S3, whatever the verdict. Every other outcome is `FAILED`, including a finished review whose upload failed. When a review finished but the service cannot read its result from the log, the job stays unfinished and keeps its lock while the service tries again, until `agent.timeout`. It then becomes `FAILED`, and `error` gives the S3 prefix where the report may be. `error` names the step (`setup`, `clone`, `checkout`, `configure`, `review` or `publish`), and the job log has the details.

Only one review of a repository and `git_ref`, or of one pull request, runs at a time. A combined agent job on the same ref can run next to it. Review jobs count toward the per-owner job limit.

## Complete Examples

### Minimal Configuration (JSON)

```json
{
  "owner": "myteam",
  "repo_url": "https://github.com/myorg/myservice.git",
  "image_name": "myservice",
  "image_tags": ["v1.0.0"],
  "registry_url": "registry.example.com:5000/myapp"
}
```

### Minimal Configuration (YAML)

```yaml
owner: myteam
repo_url: https://github.com/myorg/myservice.git
image_name: myservice
image_tags:
  - v1.0.0
registry_url: registry.example.com:5000/myapp
```

### Complete Configuration with All Options (YAML)

```yaml
# Required fields
owner: myteam
repo_url: https://github.com/myorg/myservice.git
image_name: myservice
image_tags:
  - v1.2.3
  - latest
  - stable
registry_url: registry.example.com:5000/myapp

# Git configuration
git_ref: feature/new-feature
git_credentials_path: secret/nomad/jobs/git-credentials

# Build configuration
dockerfile_path: docker/Dockerfile
registry_credentials_path: secret/nomad/jobs/registry-credentials

# Testing
test:
  commands:
    - /app/run-tests.sh
    - /app/validate-config.sh
  env:
    NODE_ENV: "production"
    API_URL: "https://api.example.com"
  vault_policies:
    - app-secrets-policy
  vault_secrets:
    - path: "secret/data/app/credentials"
      fields:
        api_key: "APP_API_KEY"
        db_password: "DB_PASSWORD"

# Resource limits (per-phase)
resource_limits:
  build:
    cpu: "2000"
    memory: "4096"
    disk: "20480"
  test:
    cpu: "1000"
    memory: "2048"
    disk: "10240"
  publish:
    cpu: "1000"
    memory: "2048"
    disk: "10240"

# Timeouts
build_timeout: 45m
test_timeout: 20m

# Cache management
clear_cache: false

# Webhooks
webhook_url: https://my-webhook.example.com/notify
webhook_secret: my-secret-key
webhook_on_success: true
webhook_on_failure: true
webhook_headers:
  X-Custom-Header: my-value
  X-Team: myteam
```

### Global + Per-Build Configuration (CLI)

**deploy/global.yaml** (shared settings):

```yaml
owner: myteam
repo_url: https://github.com/myorg/myservice.git
git_credentials_path: secret/nomad/jobs/git-credentials
dockerfile_path: Dockerfile
image_name: myservice
registry_url: registry.example.com:5000/myapp
registry_credentials_path: secret/nomad/jobs/registry-credentials

# Default resource limits
resource_limits:
  build:
    cpu: "2000"
    memory: "4096"
    disk: "20480"
  test:
    cpu: "1000"
    memory: "2048"
    disk: "10240"
  publish:
    cpu: "1000"
    memory: "2048"
    disk: "10240"
```

**build.yaml** (per-build overrides):

```yaml
git_ref: feature/auth-fix
image_tags:
  - test
  - dev
test:
  entry_point: true
  env:
    TEST_MODE: "integration"
webhook_url: https://hooks.slack.com/services/T00/B00/XXX
```

**Usage**:
```bash
jobforge submit-job -global deploy/global.yaml -config build.yaml
```

**Result**: The CLI merges these configs, with `build.yaml` values overriding `global.yaml`, and automatically adds a branch-aware version tag.

## Vault Credentials Format

### Git Credentials

Store at the path specified in `git_credentials_path`:

```bash
vault kv put secret/nomad/jobs/git-credentials \
  username="git-user" \
  password="ghp_token123..." \
  ssh_key="$(cat ~/.ssh/id_rsa)"  # Optional
```

### Registry Credentials

Store at the path specified in `registry_credentials_path`:

```bash
vault kv put secret/nomad/jobs/registry-credentials \
  username="registry-user" \
  password="registry-password"
```

**Note**: Registry credentials are only needed for **private registries**. Public registries (like Docker Hub for public images) don't require credentials.

### Test Phase Secrets

Store secrets for test containers at paths referenced in `test.vault_secrets`.

**IMPORTANT**: The field names you use in `vault kv put` (left side) must match the field names in your YAML configuration's `fields` mapping (left side of the mapping).

```bash
# AWS credentials for test phase
# Field names: access_key_id, secret_access_key, region
vault kv put secret/aws/transcription \
  access_key_id="AKIA..." \
  secret_access_key="..." \
  region="us-east-1"

# ML API tokens
# Field names: hf_token, openai_key
vault kv put secret/ml/tokens \
  hf_token="hf_..." \
  openai_key="sk-..."

# Database credentials
# Field names: username, password, host
vault kv put secret/postgres/test-db \
  username="testuser" \
  password="testpass" \
  host="postgres.example.com"
```

**Example YAML configuration using these secrets**:
```yaml
test:
  vault_policies:
    - transcription-policy
  vault_secrets:
    - path: "secret/data/aws/transcription"
      fields:
        access_key_id: "AWS_ACCESS_KEY_ID"        # Vault field → Container env var
        secret_access_key: "AWS_SECRET_ACCESS_KEY"
        region: "AWS_DEFAULT_REGION"
    - path: "secret/data/ml/tokens"
      fields:
        hf_token: "HUGGING_FACE_HUB_TOKEN"
        openai_key: "OPENAI_API_KEY"
```

**Important**: Create corresponding Vault policies that grant read access to these paths, and specify those policy names in `test.vault_policies`.

**Example Vault Policy**:

```hcl
# transcription-policy.hcl
path "secret/data/aws/transcription" {
  capabilities = ["read"]
}

path "secret/data/ml/tokens" {
  capabilities = ["read"]
}
```

Apply the policy:
```bash
vault policy write transcription-policy transcription-policy.hcl
```

## Field Validation Rules

### String Fields
- **owner**: Must be non-empty
- **repo_url**: Must be non-empty, should be valid Git URL
- **image_name**: Must be non-empty
- **registry_url**: Must be non-empty

### Array Fields
- **image_tags**: Must have at least one tag
- **test_commands**: Can be empty (skips test phase)

### Path Fields
- **dockerfile_path**: Defaults to `"Dockerfile"` if empty
- **git_ref**: Defaults to `"main"` if empty

### Resource Limits
- **cpu**: Positive integer as string (MHz)
- **memory**: Positive integer as string (MB)
- **disk**: Positive integer as string (MB)

### Timeouts
- **build_timeout**: Valid Go duration string (e.g., `"30m"`, `"1h"`)
- **test_timeout**: Valid Go duration string

### Vault Secrets
- **vault_policies**: Required when `vault_secrets` are specified
- **vault_secrets[].path**: Must be non-empty Vault secret path (KV v2 format)
- **vault_secrets[].fields**: Must have at least one field mapping
- **vault_secrets[].fields keys/values**: Both must be non-empty strings

## CLI Version Management

When using the CLI tool, additional behavior applies:

### Automatic Version Tags

The CLI automatically:
1. **Increments** patch version in `deploy/version.yaml`
2. **Detects** current Git branch
3. **Generates** branch-aware tag (e.g., `feature-auth-v0.1.5`)
4. **Appends** the tag to `image_tags`

**Example**:
```bash
# deploy/version.yaml shows: version: { major: 0, minor: 1, patch: 4 }
# Current branch: feature-auth
# Your build.yaml specifies: image_tags: ["test"]

jobforge submit-job -config build.yaml

# Actual tags sent to server:
# - "test" (from build.yaml)
# - "feature-auth-v0.1.5" (auto-generated)
# Version file updated to: version: { major: 0, minor: 1, patch: 5 }
```

### Additional Tags via CLI

You can add more tags using `--image-tags`:

```bash
jobforge submit-job -config build.yaml --image-tags "latest,stable"

# Final tags:
# - Tags from build.yaml
# - Auto-generated version tag
# - "latest", "stable" (from --image-tags)
```

## API Submission Formats

### MCP Protocol (JSON-RPC)

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "method": "tools/call",
  "params": {
    "name": "submitJob",
    "arguments": {
      "job_config": {
        "owner": "myteam",
        "repo_url": "https://github.com/myorg/myservice.git",
        "git_ref": "main",
        "dockerfile_path": "Dockerfile",
        "image_name": "myservice",
        "image_tags": ["v1.0.0"],
        "registry_url": "registry.example.com:5000/myapp",
        "test": {
          "entry_point": true,
          "env": {
            "NODE_ENV": "test",
            "API_URL": "https://api-test.example.com"
          }
        }
      }
    }
  }
}
```

### Direct JSON-RPC API

```bash
curl -X POST http://localhost:8080/json/submitJob \
  -H "Content-Type: application/json" \
  -d '{
    "job_config": {
      "owner": "myteam",
      "repo_url": "https://github.com/myorg/myservice.git",
      "git_ref": "main",
      "image_name": "myservice",
      "image_tags": ["v1.0.0"],
      "registry_url": "registry.example.com:5000/myapp",
      "test": {
        "commands": ["npm test"],
        "env": {
          "NODE_ENV": "test"
        }
      }
    }
  }'
```

### CLI Tool (YAML)

```bash
# Create build.yaml with the configuration
jobforge submit-job -config build.yaml
```

## Build Phases

Understanding the three-phase workflow:

### 1. Build Phase
- Clones Git repository
- Builds Docker image using Buildah
- Pushes to temporary registry location: `{registry_url}/temp/{job_id}:build`
- Uses resource limits from `resource_limits.build` or global `resource_limits`
- Timeout: `build_timeout` (default: 30m)

### 2. Test Phase
- **Skipped if**: No `test.commands` and `test.entry_point` is `false`
- Runs Docker container with built image
- Executes test commands OR tests entrypoint
- Environment variables from `test.env` are applied to test containers
- Vault secrets from `test.vault_secrets` are injected as environment variables
- Multiple test jobs run in parallel if multiple test commands specified
- Uses resource limits from `test.resource_limits` or `resource_limits.test` or global `resource_limits`
- Timeout: `test.timeout` or global `test_timeout` (default: 15m)

### 3. Publish Phase
- Pulls image from temporary location
- Re-tags with all specified `image_tags`
- Pushes final images to `{registry_url}/{image_name}:{tag}`
- **Captures image size metadata** for each published image
- Cleans up temporary image
- Uses resource limits from `resource_limits.publish` or global `resource_limits`

### Published Image Metadata

After the publish phase completes successfully, the job metrics include detailed information about each published image:

```json
{
  "metrics": {
    "published_images": [
      {
        "name": "registry.cluster:5000/myapp:v1.0.0",
        "size_bytes": 125000000,
        "size_human": "119.2 MB"
      },
      {
        "name": "registry.cluster:5000/myapp:latest",
        "size_bytes": 125000000,
        "size_human": "119.2 MB"
      }
    ]
  }
}
```

**PublishedImage Fields:**

| Field | Type | Description |
|-------|------|-------------|
| `name` | string | Full image name including registry and tag |
| `size_bytes` | number | Image size in bytes |
| `size_human` | string | Human-readable size (e.g., "125.3 MB", "1.2 GB") |

**CLI Watch Mode Output:**

When using `--watch`, the CLI displays image sizes upon successful completion:

```
✅ Job completed successfully

Published Images:
  registry.cluster:5000/myapp:v1.0.0 (119.2 MB)
  registry.cluster:5000/myapp:latest (119.2 MB)
```

## Common Patterns

### Public Repository, Public Registry
```yaml
owner: myteam
repo_url: https://github.com/myorg/public-repo.git
git_ref: main
dockerfile_path: Dockerfile
image_name: myapp
image_tags: [v1.0.0]
registry_url: docker.io/myorg
```

### Private Repository, Private Registry
```yaml
owner: myteam
repo_url: https://github.com/myorg/private-repo.git
git_credentials_path: secret/nomad/jobs/git-credentials
git_ref: main
dockerfile_path: Dockerfile
image_name: myapp
image_tags: [v1.0.0]
registry_url: registry.example.com:5000/myapp
registry_credentials_path: secret/nomad/jobs/registry-credentials
```

### With Tests and Custom Resources
```yaml
owner: myteam
repo_url: https://github.com/myorg/myservice.git
git_ref: main
dockerfile_path: Dockerfile
image_name: myservice
image_tags: [v1.0.0]
registry_url: registry.example.com:5000/myapp

test:
  commands:
    - npm test
    - npm run lint
  env:
    NODE_ENV: "test"
    CI: "true"

resource_limits:
  build:
    cpu: "4000"
    memory: "8192"
    disk: "40960"
  test:
    cpu: "2000"
    memory: "4096"
    disk: "20480"
```

### With Webhooks for CI/CD Integration
```yaml
owner: myteam
repo_url: https://github.com/myorg/myservice.git
git_ref: main
dockerfile_path: Dockerfile
image_name: myservice
image_tags: [v1.0.0]
registry_url: registry.example.com:5000/myapp

webhook_url: https://ci.example.com/webhook/build-complete
webhook_secret: super-secret-key
webhook_on_success: true
webhook_on_failure: true
webhook_headers:
  X-CI-Project: myservice
  X-CI-Pipeline: production
```

### With Vault Secrets for Test Phase
```yaml
owner: myteam
repo_url: https://github.com/myorg/ml-service.git
git_ref: main
dockerfile_path: Dockerfile
image_name: ml-service
image_tags: [v1.0.0]
registry_url: registry.example.com:5000/myapp

test:
  entry_point: true
  env:
    S3_TRANSCRIBER_BUCKET: "ai-storage"
    S3_TRANSCRIBER_PREFIX: "transcriber"
    OLLAMA_HOST: "http://10.0.1.12:11434"
  vault_policies:
    - transcription-policy
    - ml-tokens-policy
  vault_secrets:
    - path: "secret/data/aws/transcription"
      fields:
        access_key_id: "AWS_ACCESS_KEY_ID"
        secret_access_key: "AWS_SECRET_ACCESS_KEY"
        region: "AWS_DEFAULT_REGION"
    - path: "secret/data/ml/tokens"
      fields:
        hf_token: "HUGGING_FACE_HUB_TOKEN"
        openai_key: "OPENAI_API_KEY"
```

### GPU-Accelerated ML Workload
```yaml
owner: ai-team
repo_url: https://github.com/myorg/video-transcription.git
git_ref: main
dockerfile_path: Dockerfile
image_name: video-transcription-batch
image_tags: [latest]
registry_url: registry.cluster:5000

test:
  entry_point: true
  gpu_required: true  # Enables nvidia runtime + GPU node constraint (auto-sets NVIDIA_VISIBLE_DEVICES=all)
  env:
    # Application-specific environment variables
    S3_TRANSCRIBER_BUCKET: "ai-storage"
    S3_TRANSCRIBER_PREFIX: "transcriber"
    S3_JOB_ID: "test-job-id"
    OLLAMA_HOST: "http://10.0.1.12:11434"
    AWS_REGION: "us-east-1"
    S3_ENDPOINT: "http://cluster00.cluster"
  vault_policies:
    - transcription-policy
  vault_secrets:
    - path: "secret/data/aws/transcription"
      fields:
        access_key: "AWS_ACCESS_KEY_ID"
        secret_key: "AWS_SECRET_ACCESS_KEY"
    - path: "secret/data/hf/transcription"
      fields:
        token: "HF_TOKEN"
  resource_limits:
    test:
      cpu: "8000"
      memory: "16384"
      disk: "20480"
```
