#!/bin/bash
# jobforge agent runner: clone, implement, review, push, open a pull request.
# URL and Authorization rules match internal/githost.Provider.
# Rendered into the task directory by a Nomad template with non-default delimiters.
set -euo pipefail

emitted=0
RESULT_STATUS="failed"
RESULT_BRANCH=""
RESULT_PR_URL=""
RESULT_VERDICT=""
RESULT_ITERATIONS=0
RESULT_FINDINGS=0
RESULT_DOCKERFILE="false"
WATCHDOG_PID=""
BRANCH=""
TOKEN=""
review_id=""

emit_result() {
  if [ "$emitted" = "1" ]; then
    return 0
  fi
  emitted=1
  jq -nc \
    --arg branch "$RESULT_BRANCH" \
    --arg pr_url "$RESULT_PR_URL" \
    --arg verdict "$RESULT_VERDICT" \
    --arg status "$RESULT_STATUS" \
    --argjson iterations "${RESULT_ITERATIONS:-0}" \
    --argjson findings_count "${RESULT_FINDINGS:-0}" \
    --argjson dockerfile_present "${RESULT_DOCKERFILE}" \
    '{branch:$branch,pr_url:$pr_url,verdict:$verdict,iterations:$iterations,findings_count:$findings_count,status:$status,dockerfile_present:$dockerfile_present}' \
    | while IFS= read -r line; do
        printf 'JOBFORGE_RESULT %s\n' "$line"
      done
}

on_exit() {
  local rc=$?
  if [ -n "${WATCHDOG_PID}" ]; then
    kill "$WATCHDOG_PID" 2>/dev/null || true
  fi
  if [ "$rc" -ne 0 ]; then
    RESULT_STATUS="failed"
  fi
  emit_result
  exit "$rc"
}
# SIGTERM does not run an EXIT trap unless it is caught. The watchdog and
# Nomad's allocation stop both deliver TERM; exit so on_exit can emit.
on_term() {
  RESULT_STATUS="failed"
  if [ -n "${TIMED_PID:-}" ]; then
    # timeout leads its own process group, so signal the group.
    kill -TERM -- "-${TIMED_PID}" 2>/dev/null || kill -TERM "$TIMED_PID" 2>/dev/null || true
  fi
  exit 143
}
trap on_exit EXIT
trap on_term TERM

# GNU timeout and sleep accept one number and at most one suffix (20m, 1200).
# Go's Duration.String renders compound values (20m0s, 1h0m0s) that they reject.
normalize_gnu_interval() {
  local v="$1"
  if [[ "$v" =~ ^[0-9]+([.][0-9]+)?[smhd]?$ ]]; then
    printf '%s' "$v"
    return
  fi
  local h=0 m=0 s=0
  [[ "$v" =~ ([0-9]+)h ]] && h="${BASH_REMATCH[1]}"
  [[ "$v" =~ ([0-9]+)m ]] && m="${BASH_REMATCH[1]}"
  [[ "$v" =~ ([0-9]+)s ]] && s="${BASH_REMATCH[1]}"
  printf '%s' "$((h * 3600 + m * 60 + s))"
}

STEP_TIMEOUT="$(normalize_gnu_interval "${STEP_TIMEOUT:-20m}")"
if [ -n "${AGENT_TIMEOUT:-}" ]; then
  AGENT_TIMEOUT="$(normalize_gnu_interval "$AGENT_TIMEOUT")"
fi
TIMED_PID=""

# wait is interrupted by signals, unlike a foreground timeout. The TERM trap
# can then stop the step and emit JOBFORGE_RESULT.
run_timed() {
  timeout --signal=TERM "$STEP_TIMEOUT" "$@" &
  TIMED_PID=$!
  wait "$TIMED_PID"
  local rc=$?
  TIMED_PID=""
  return "$rc"
}
SR_MAX_ITERATIONS="${SR_MAX_ITERATIONS:-2}"
SR_CHECK="${SR_CHECK:-local}"
SR_ON_INSUFFICIENT="${SR_ON_INSUFFICIENT:-fail}"
OPEN_PR="${OPEN_PR:-true}"
FIX_DISPOSITIONS="${FIX_DISPOSITIONS:-[\"confirmed\"]}"
FIX_SEVERITIES="${FIX_SEVERITIES:-[\"critical\",\"high\"]}"
FIX_BLOCKS_MERGE="${FIX_BLOCKS_MERGE:-true}"
# Nomad's docker driver mounts the allocation at /alloc and the task dir at /work.
# JOBFORGE_ALLOC_DIR and JOBFORGE_WORK_DIR override those paths in tests.
ALLOC_DIR="${JOBFORGE_ALLOC_DIR:-/alloc}"
WORK_DIR="${JOBFORGE_WORK_DIR:-/work}"
export XDG_DATA_HOME=${ALLOC_DIR}/sr
export SOURCED_REVIEW_CONFIG=${ALLOC_DIR}/sr/config.json

mkdir -p ${ALLOC_DIR} ${WORK_DIR} ${ALLOC_DIR}/sr
cd ${WORK_DIR}

if [ -n "${AGENT_TIMEOUT:-}" ]; then
  (
    sleep "$AGENT_TIMEOUT"
    echo "AGENT_TIMEOUT ${AGENT_TIMEOUT} exceeded"
    kill -TERM 0
  ) &
  WATCHDOG_PID=$!
fi

echo "JOBFORGE_PHASE AGENT_RUNNING"
echo "agent job ${JOB_ID} provider=${OUTPUT_PROVIDER} base=${BASE_BRANCH}"

# Nomad sets the GIT_* variables from git_credentials_path.
TOKEN="${!TOKEN_ENV:-}"
if [ -z "$TOKEN" ]; then
  TOKEN="${GH_TOKEN:-${GITHUB_TOKEN:-${GITEA_TOKEN:-${GIT_TOKEN:-${GIT_PASSWORD:-}}}}}"
fi
if [ -z "$TOKEN" ]; then
  echo "no git token in \$${TOKEN_ENV} or GH_TOKEN, GITHUB_TOKEN, GITEA_TOKEN, GIT_TOKEN, GIT_PASSWORD"
  exit 1
fi

AUTH_URL="$(
  JF_PROVIDER="$OUTPUT_PROVIDER" JF_URL="$REPO_URL" JF_TOKEN="$TOKEN" python3 - << 'PY'
import os, urllib.parse
provider = os.environ["JF_PROVIDER"]
raw = os.environ["JF_URL"]
token = os.environ["JF_TOKEN"]
parts = urllib.parse.urlsplit(raw)
if parts.scheme not in ("https", "http"):
    raise SystemExit("authenticated clone requires an http(s) repo_url")
if provider == "github":
    user = "x-access-token"
elif provider == "gitea":
    user = "oauth2"
else:
    raise SystemExit("unknown provider: " + provider)
host = parts.hostname or ""
if parts.port:
    host = "%s:%s" % (host, parts.port)
netloc = "%s:%s@%s" % (
    urllib.parse.quote(user, safe=""),
    urllib.parse.quote(token, safe=""),
    host,
)
print(urllib.parse.urlunsplit((parts.scheme, netloc, parts.path, parts.query, parts.fragment)))
PY
)"

short_id="${JOB_ID//[^A-Za-z0-9._-]/-}"
short_id="${short_id:0:12}"
BRANCH="${BRANCH_PREFIX}jobforge-${short_id}"
RESULT_BRANCH="$BRANCH"

git config --global user.email "jobforge-agent@users.noreply.local"
git config --global user.name "jobforge-agent"
git config --global commit.gpgsign false
git config --global --add safe.directory ${WORK_DIR}/repo

echo "=== STEP clone ==="
run_timed git clone "$AUTH_URL" ${WORK_DIR}/repo
run_timed git -C ${WORK_DIR}/repo checkout "$GIT_REF"
run_timed git -C ${WORK_DIR}/repo fetch origin "$BASE_BRANCH"
run_timed git -C ${WORK_DIR}/repo checkout -b "$BRANCH"

mkdir -p ${WORK_DIR}/repo/.git/info
# The agent explains rejected findings in this file. It goes into the pull
# request description, never into a commit.
FIX_NOTES=.jobforge-fix-notes.md
for ignored in 'knowledge/reviews/' "/${FIX_NOTES}"; do
  if ! grep -qxF "$ignored" ${WORK_DIR}/repo/.git/info/exclude 2>/dev/null; then
    echo "$ignored" >> ${WORK_DIR}/repo/.git/info/exclude
  fi
done

if [ -n "${TASK_B64:-}" ]; then
  printf '%s' "$TASK_B64" | base64 -d > ${ALLOC_DIR}/task-body.md
else
  cat "${WORK_DIR}/repo/${TASK_PATH}" > ${ALLOC_DIR}/task-body.md
fi

{
  echo "Implement the task below in this repository."
  echo "Run the project's tests yourself and fix failures before you finish."
  echo "Do not use Docker."
  echo
  cat ${ALLOC_DIR}/task-body.md
} > ${ALLOC_DIR}/task.md

echo "=== STEP review-setup ==="
if [ -n "${SR_PROVIDER:-}" ]; then
  configure_args=(
    configure
    --provider "$SR_PROVIDER"
    --model "$SR_MODEL"
    --credential-env "$SR_CREDENTIAL_ENV"
    --catalog-root "$SR_CATALOG"
  )
  if [ -n "${SR_BASE_URL:-}" ]; then
    configure_args+=(--base-url "$SR_BASE_URL")
  fi
  run_timed sourced-review "${configure_args[@]}"
else
  echo "no review.connection in the job; using the image's sourced-review config"
  jq --arg root "$SR_CATALOG" '.catalog_root = $root' \
    "${HOME}/.config/sourced-review/config.json" > "$SOURCED_REVIEW_CONFIG"
fi
# Trust only enables the checks a repository's own catalog defines. Without it
# the review still runs on the central catalog.
if [ ! -f ${WORK_DIR}/repo/.sourced-review/catalog.yaml ]; then
  echo "no .sourced-review/catalog.yaml in the repository; reviewing with the central catalog only"
elif ! run_timed sourced-review catalog trust --repo ${WORK_DIR}/repo; then
  echo "WARNING: repository catalog was not trusted; its checks will not run"
fi

run_opencode() {
  local prompt_file="$1"
  local message="$2"
  if [ -n "${AGENT_COMMAND:-}" ] && [ "$prompt_file" = "${ALLOC_DIR}/task.md" ]; then
    TASK_FILE="$prompt_file" REPO=${WORK_DIR}/repo run_timed bash -c "$AGENT_COMMAND"
    return 0
  fi
  if [ -n "${AGENT_MODEL:-}" ]; then
    run_timed opencode run --standalone --auto --model "$AGENT_MODEL" --file "$prompt_file" "$message"
  else
    run_timed opencode run --standalone --auto --file "$prompt_file" "$message"
  fi
}

commit_if_dirty() {
  local msg="$1"
  git -C ${WORK_DIR}/repo add -A
  if git -C ${WORK_DIR}/repo diff --cached --quiet; then
    return 1
  fi
  git -C ${WORK_DIR}/repo commit -m "$msg"
}

echo "=== STEP implement ==="
run_opencode ${ALLOC_DIR}/task.md "Implement the attached task. Run the project's tests yourself and fix failures. Do not use Docker."
if ! commit_if_dirty "jobforge agent: implement task"; then
  echo "agent produced no commits"
  exit 1
fi

normalize_verdict() {
  printf '%s' "$1" | tr '[:upper:]' '[:lower:]' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//'
}

echo "JOBFORGE_PHASE REVIEWING"

i=1
while [ "$i" -le "$SR_MAX_ITERATIONS" ]; do
  echo "JOBFORGE_PHASE REVIEWING"
  echo "=== STEP review-${i} ==="
  review_file="${ALLOC_DIR}/review-${i}.json"
  set +e
  run_timed sourced-review run \
    --repo ${WORK_DIR}/repo \
    --branch "$BRANCH" \
    --base "origin/${BASE_BRANCH}" \
    --check "$SR_CHECK" \
    --no-tui \
    --allow-local-changes \
    --context-file ${ALLOC_DIR}/task.md \
    > "$review_file"
  review_rc=$?
  set -e
  if [ "$review_rc" -eq 124 ]; then
    echo "review timed out"
    exit 1
  fi
  if ! jq -e . "$review_file" >/dev/null 2>&1; then
    echo "sourced-review did not write JSON (exit ${review_rc})"
    cat "$review_file" || true
    exit 1
  fi

  verdict="$(jq -r '.verdict // empty' "$review_file")"
  review_id="$(jq -r '.id // empty' "$review_file")"
  RESULT_VERDICT="$verdict"
  RESULT_ITERATIONS="$i"
  norm="$(normalize_verdict "$verdict")"
  echo "review ${i} verdict: ${verdict} (exit ${review_rc})"

  case "$norm" in
    ready)
      RESULT_STATUS="succeeded"
      break
      ;;
    "ready with warnings"|ready_with_warnings)
      RESULT_STATUS="ready_with_warnings"
      break
      ;;
    "insufficient evidence"|insufficient_evidence)
      echo "evidence gaps:"
      jq -r '.gaps[]? | "  - " + .' "${WORK_DIR}/repo/.git/sourced-review/${review_id}/report.json" \
        || echo "  could not read the review report"
      if [ "$SR_ON_INSUFFICIENT" = "warn" ]; then
        echo "insufficient evidence; continuing because on_insufficient_evidence=warn"
        RESULT_STATUS="insufficient_evidence"
        break
      fi
      echo "insufficient evidence"
      exit 1
      ;;
    "changes required"|changes_required)
      report="${WORK_DIR}/repo/.git/sourced-review/${review_id}/report.json"
      if [ ! -f "$report" ]; then
        state_path="$(jq -r '.state // empty' "$review_file")"
        if [ -n "$state_path" ] && [ -f "$state_path" ]; then
          report="$state_path"
        fi
      fi
      if [ -f "$report" ]; then
        jq --argjson disps "$FIX_DISPOSITIONS" \
           --argjson sevs "$FIX_SEVERITIES" \
           --argjson blocks "$([ "$FIX_BLOCKS_MERGE" = "true" ] && echo true || echo false)" \
           '[ .state.synthesis.candidates[]?
              | select(.disposition as $d | $disps | index($d) != null)
              | select(
                  ((.severity as $s | $sevs | index($s) != null))
                  or ($blocks == true and .blocks_merge == true)
                )
            ]' "$report" > "${ALLOC_DIR}/findings-${i}.json"
      else
        echo "review report.json not found for ${review_id}"
        echo '[]' > "${ALLOC_DIR}/findings-${i}.json"
      fi
      count="$(jq 'length' "${ALLOC_DIR}/findings-${i}.json")"
      RESULT_FINDINGS=$((RESULT_FINDINGS + count))
      if [ "$i" -ge "$SR_MAX_ITERATIONS" ] || [ "$count" -eq 0 ]; then
        echo "stopping review loop (iteration ${i}, matching findings ${count})"
        RESULT_STATUS="changes_required"
        break
      fi
      {
        echo "Review iteration ${i} returned Changes required."
        echo "Fix each finding, or explain why it should not change in ${FIX_NOTES} at the repository root."
        echo "Run the project's tests yourself. Do not use Docker."
        echo
        cat "${ALLOC_DIR}/findings-${i}.json"
      } > "${ALLOC_DIR}/fix-prompt-${i}.md"
      echo "=== STEP fix-${i} ==="
      run_opencode "${ALLOC_DIR}/fix-prompt-${i}.md" "Fix the findings in the attached file, or explain exceptions in ${FIX_NOTES}. Run tests. Do not use Docker."
      if [ -f "${WORK_DIR}/repo/${FIX_NOTES}" ]; then
        {
          echo "### Review ${i}"
          echo
          cat "${WORK_DIR}/repo/${FIX_NOTES}"
          echo
        } >> ${ALLOC_DIR}/fix-notes.md
        rm -f "${WORK_DIR}/repo/${FIX_NOTES}"
      fi
      commit_if_dirty "jobforge agent: address review ${i}" || echo "fix iteration ${i} produced no commit"
      ;;
    *)
      echo "unrecognized review verdict: ${verdict}"
      exit 1
      ;;
  esac
  i=$((i + 1))
done

if [ -n "${FOLLOWUP_DOCKERFILE:-}" ] && [ -f "${WORK_DIR}/repo/${FOLLOWUP_DOCKERFILE}" ]; then
  RESULT_DOCKERFILE="true"
fi

echo "=== STEP push ==="
run_timed git -C ${WORK_DIR}/repo push -u origin "$BRANCH"

if [ "$OPEN_PR" = "true" ]; then
  echo "=== STEP pull-request ==="
  {
    echo "## Jobforge agent"
    echo
    echo "- Verdict: ${RESULT_VERDICT:-unknown}"
    echo "- Iterations: ${RESULT_ITERATIONS}"
    echo "- Findings: ${RESULT_FINDINGS}"
    echo "- Branch: ${BRANCH}"
    echo
    if [ -s ${ALLOC_DIR}/fix-notes.md ]; then
      echo "## Agent notes on findings"
      echo
      head -c 15000 ${ALLOC_DIR}/fix-notes.md
      echo
    fi
    echo "## Review report"
    echo
    report_md="${WORK_DIR}/repo/knowledge/reviews/${review_id}.md"
    if [ -n "$review_id" ] && [ -f "$report_md" ]; then
      head -c 40000 "$report_md"
      echo
    else
      echo "_No markdown report was found at knowledge/reviews/${review_id}.md._"
    fi
  } > ${ALLOC_DIR}/pr-body.md

  # First non-empty line of the task, without Markdown heading marks.
  title_line="$(tr -d '\r' < ${ALLOC_DIR}/task-body.md | awk '{ sub(/^[[:space:]]*#*[[:space:]]*/, "") } NF && !found { print; found = 1 }')"
  payload="$(jq -nc --arg title "${title_line:-agent changes}" --arg head "$BRANCH" --arg base "$BASE_BRANCH" --rawfile body ${ALLOC_DIR}/pr-body.md \
    '{title:("jobforge: " + $title[0:72]),head:$head,base:$base,body:$body}')"

  case "$OUTPUT_PROVIDER" in
    github)
      api_base="${API_URL:-https://api.github.com}"
      api_base="${api_base%/}"
      pr_url="${api_base}/repos/${REPO_OWNER}/${REPO_NAME}/pulls"
      auth_header="Authorization: Bearer ${TOKEN}"
      accept_header="Accept: application/vnd.github+json"
      ;;
    gitea)
      if [ -z "${API_URL:-}" ]; then
        echo "gitea api_url is required"
        exit 1
      fi
      api_base="${API_URL%/}"
      api_base="${api_base%/api/v1}"
      pr_url="${api_base}/api/v1/repos/${REPO_OWNER}/${REPO_NAME}/pulls"
      auth_header="Authorization: token ${TOKEN}"
      accept_header="Accept: application/json"
      ;;
    *)
      echo "unknown output provider ${OUTPUT_PROVIDER}"
      exit 1
      ;;
  esac

  run_timed curl -sS -o ${ALLOC_DIR}/pr-response.json -w '%{http_code}' \
    -X POST "$pr_url" \
    -H "$auth_header" \
    -H "$accept_header" \
    -H "Content-Type: application/json" \
    --data "$payload" > ${ALLOC_DIR}/pr-http-code
  http_code="$(tr -d '[:space:]' < ${ALLOC_DIR}/pr-http-code)"
  if [ "$http_code" -lt 200 ] || [ "$http_code" -ge 300 ]; then
    echo "pull request create failed: HTTP ${http_code}"
    cat ${ALLOC_DIR}/pr-response.json || true
    exit 1
  fi
  RESULT_PR_URL="$(jq -r '.html_url // .url // empty' ${ALLOC_DIR}/pr-response.json)"
  echo "opened pull request ${RESULT_PR_URL}"
fi

if [ "$RESULT_ITERATIONS" -eq 0 ] || [ "$RESULT_STATUS" = "failed" ]; then
  echo "agent pipeline finished without a review result"
  exit 1
fi
exit 0
