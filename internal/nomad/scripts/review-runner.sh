#!/bin/bash
# jobforge review runner: clone, run sourced-review, publish the report to S3.
# It never commits or pushes.
# Rendered into the task directory by a Nomad template with non-default delimiters.
#
# sourced-review contract: "Unattended review and S3 publish" and "Exit codes" in
# https://github.com/geraldthewes/sourced-review/blob/main/README.md
set -euo pipefail
umask 077

STATUS="failed"
ERROR=""
STEP="setup"
CHILD=""
WATCHDOG_PID=""

# Nomad's docker driver mounts the secrets directory at NOMAD_SECRETS_DIR.
# JOBFORGE_WORK_DIR overrides the image's work directory in tests.
WORK_DIR="${JOBFORGE_WORK_DIR:-/work}"
REPO="${WORK_DIR}/repo"
ARTIFACTS="${WORK_DIR}/artifacts"
RESULT="${WORK_DIR}/result.json"

# A trap can run while stdout is redirected to $RESULT, so keep the job log open.
exec 3>&1

on_exit() {
  local rc=$?
  # A subshell that is killed just after it started still has this trap. Only the
  # runner itself reports, because the last result line counts.
  [ "$BASHPID" = "$$" ] || exit "$rc"
  trap - TERM
  if [ -n "$WATCHDOG_PID" ]; then
    kill "$WATCHDOG_PID" 2>/dev/null || true
  fi
  if [ "$rc" -ne 0 ] && [ -z "$ERROR" ]; then
    ERROR="${STEP} failed (exit ${rc})"
  fi
  local review='{}'
  if jq -e 'type == "object"' "$RESULT" >/dev/null 2>&1; then
    review="$(cat "$RESULT")"
  fi
  printf 'JOBFORGE_RESULT %s\n' "$(jq -c --arg status "$STATUS" --arg error "$ERROR" \
    '{run_id: (.id // ""), verdict: (.verdict // ""), findings_count: (.findings_count // 0),
      s3_uri: (.s3_uri // ""), status: $status, error: $error}' <<< "$review")" >&3
  exit "$rc"
}

# The watchdog and Nomad's allocation stop both deliver TERM.
on_term() {
  ERROR="${STEP} stopped: the job was killed or passed agent.timeout"
  if [ -n "$CHILD" ]; then
    kill -TERM "$CHILD" 2>/dev/null || true
  fi
  exit 143
}
trap on_exit EXIT
trap on_term TERM

step() {
  STEP="$1"
  echo "=== STEP $1 ==="
}

fail() {
  ERROR="${STEP} failed: $1"
  echo "$ERROR"
  exit 1
}

# wait is interrupted by signals, unlike a foreground command. The TERM trap can
# then stop the command and report the result.
run() {
  "$@" 3>&- &
  CHILD=$!
  local rc=0
  wait "$CHILD" || rc=$?
  CHILD=""
  return "$rc"
}

# Prints the name of ref $1 in the clone: a remote branch, else a tag or commit.
resolve_ref() {
  local name="${1#refs/heads/}" candidate
  for candidate in "origin/${name}" "$name"; do
    if git -C "$REPO" rev-parse --verify --quiet --end-of-options "${candidate}^{commit}" >/dev/null; then
      printf '%s' "$candidate"
      return 0
    fi
  done
  return 1
}

(
  sleep "$AGENT_TIMEOUT" >/dev/null 2>&1
  echo "agent.timeout of ${AGENT_TIMEOUT}s exceeded"
  kill -TERM 0
) 3>&- &
WATCHDOG_PID=$!

echo "JOBFORGE_PHASE AGENT_RUNNING"
echo "review job ${JOB_ID}: ${GIT_REF} of ${REPO_URL}"

TOKEN="${GH_TOKEN:-${GITHUB_TOKEN:-${GITEA_TOKEN:-${GIT_TOKEN:-${GIT_PASSWORD:-}}}}}"
if [ -n "$REVIEW_PR_URL" ]; then
  # sourced-review reads the pull request with gh, which needs a token even for a
  # public repository and takes it from GH_TOKEN.
  command -v gh >/dev/null || fail "review.pr needs the GitHub CLI, and the image has no gh"
  [ -n "$TOKEN" ] || fail "review.pr needs a GitHub token, and the job has no GitHub token; set GH_TOKEN in agent.vault_secrets, or git_credentials_path"
  export GH_TOKEN="$TOKEN"
fi

step clone
export GIT_TERMINAL_PROMPT=0
if [ -n "$TOKEN" ]; then
  # Git asks this helper only when the server wants credentials, and only for the
  # host of REPO_URL. The token stays in the environment: it is in no argument,
  # URL or file. GitHub, Gitea and Forgejo accept a token as the password of any
  # user name.
  export JOBFORGE_GIT_USER="${GIT_USERNAME:-x-access-token}" JOBFORGE_GIT_PASSWORD="$TOKEN"
  export GIT_CONFIG_COUNT=1
  GIT_CONFIG_KEY_0="credential.$(grep -oE '^https?://[^/]+' <<< "$REPO_URL").helper"
  # Expanded by the shell that git starts.
  # shellcheck disable=SC2016,SC2089
  GIT_CONFIG_VALUE_0='!f() { if [ "$1" = get ]; then printf "username=%s\npassword=%s\n" "$JOBFORGE_GIT_USER" "$JOBFORGE_GIT_PASSWORD"; fi; }; f'
  # shellcheck disable=SC2090
  export GIT_CONFIG_KEY_0 GIT_CONFIG_VALUE_0
fi
run git clone --no-checkout "$REPO_URL" "$REPO"
if [ -n "$REVIEW_PR_URL" ]; then
  # sourced-review fetches the pull request's commits into this clone and checks
  # them out elsewhere, so it still needs the credential helper.
  target=(--pr "$REVIEW_PR_URL" --source published)
else
  unset GIT_CONFIG_COUNT GIT_CONFIG_KEY_0 GIT_CONFIG_VALUE_0 JOBFORGE_GIT_USER JOBFORGE_GIT_PASSWORD

  step checkout
  head="$(resolve_ref "$GIT_REF")" || fail "git_ref ${GIT_REF} is not a branch, tag or commit of the repository"
  if [ -n "$REVIEW_BASE" ]; then
    base="$(resolve_ref "$REVIEW_BASE")" || fail "review.base ${REVIEW_BASE} is not a branch, tag or commit of the repository"
  else
    base="$(git -C "$REPO" symbolic-ref --short refs/remotes/origin/HEAD)" || fail "the repository has no default branch; set review.base"
  fi
  # sourced-review takes a branch that is checked out, or HEAD.
  if [[ "$head" == origin/* && "$head" != origin/HEAD ]]; then
    branch="${head#origin/}"
    run git -C "$REPO" checkout --quiet --no-track -B "$branch" "$head"
  else
    branch="HEAD"
    run git -C "$REPO" checkout --quiet --detach "$head"
  fi
  target=(--branch "$branch" --base "$base")
fi

step configure
export SOURCED_REVIEW_CONFIG="${WORK_DIR}/sourced-review.json"
export XDG_DATA_HOME="${WORK_DIR}/data"
jq --arg root "${SOURCED_REVIEW_CATALOG_ROOT:-/opt/sourced-review}" '.catalog_root = $root' \
  "${NOMAD_SECRETS_DIR:-/secrets}/sourced-review.json" > "$SOURCED_REVIEW_CONFIG"
if [ -z "$REVIEW_PR_URL" ]; then
  # A branch review needs no git token after the clone, and sourced-review passes
  # its environment to the reviewed branch's checks. Keep a variable that the
  # config names as a model credential. This is no isolation: a check can still
  # read this shell's initial environment in /proc.
  for name in GH_TOKEN GITHUB_TOKEN GITEA_TOKEN GIT_TOKEN GIT_PASSWORD; do
    jq -e --arg name "$name" 'any(.. | objects; .credential_env == $name)' "$SOURCED_REVIEW_CONFIG" >/dev/null || unset "$name"
  done
fi
note=(--no-note)
if [ -n "$NOTE_B64" ]; then
  base64 -d <<< "$NOTE_B64" > "${WORK_DIR}/note.md"
  note=(--context-file "${WORK_DIR}/note.md")
fi

echo "JOBFORGE_PHASE REVIEWING"
step review
rc=0
run sourced-review run --repo "$REPO" "${target[@]}" --no-tui \
  --publish-s3 "$PUBLISH_S3" --artifact-dir "$ARTIFACTS" --on-failed-work proceed \
  "${note[@]}" > "$RESULT" || rc=$?

# 0 and 2 are a finished review. sourced-review exits 1 for a failed upload too,
# but writes round.json just before it uploads.
if [ "$rc" -ne 0 ] && [ "$rc" -ne 2 ]; then
  if compgen -G "${ARTIFACTS}/*/round.json" >/dev/null; then
    step publish
  fi
  fail "sourced-review exited ${rc}; the job log has the reason"
fi
jq -e 'type == "object"' "$RESULT" >/dev/null 2>&1 || fail "sourced-review printed no JSON result"
step publish
s3_uri="$(jq -r '.s3_uri // ""' "$RESULT")"
[ -n "$s3_uri" ] || fail "sourced-review reported no S3 URI"
echo "report published to ${s3_uri}"
STATUS="succeeded"
