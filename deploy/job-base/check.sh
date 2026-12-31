#!/usr/bin/env bash
# Checks a built job base image: the tools run, the user is unprivileged, the
# work directories are writable, and nothing cluster-specific is present.
# Used by `make job-base-build`, locally and in CI.
#
# Usage: deploy/job-base/check.sh IMAGE
set -euo pipefail

image="${1:?usage: check.sh IMAGE}"

# As the image's own user.
docker run --rm -i --network none --entrypoint sh "$image" -s << 'EOS'
fail() { echo "check: $*" >&2; exit 1; }

for tool in bash git curl jq timeout python3; do
  "$tool" --version > /dev/null || fail "$tool does not run"
done
timeout --version | grep -q 'GNU coreutils' || fail "timeout is not GNU timeout"
test -s /etc/ssl/certs/ca-certificates.crt || fail "no CA certificates"

[ "$(id -u)" = 1000 ] || fail "user is uid $(id -u), want 1000"
for dir in "$HOME" /work /alloc; do
  { touch "$dir/.check" && rm "$dir/.check"; } || fail "$dir is not writable"
done

for tool in opencode sourced-review gh glab tea; do
  ! command -v "$tool" || fail "$tool must not be in the base image"
done
EOS

# As root, so that no file is skipped as unreadable.
docker run --rm -i --network none --user 0 --entrypoint sh "$image" -s << 'EOS'
fail() { echo "check: $*:" >&2; echo "$found" >&2; exit 1; }

found=$(find / -xdev \( -iname '*opencode*' -o -iname '*sourced-review*' \
  -o -name .netrc -o -name .git-credentials -o -name .ssh -o -name .docker \)) || fail "find failed"
[ -z "$found" ] || fail "review, model or credential files present"

# Model endpoints are cluster host names or 10.x addresses.
found=$(grep -rIlE 'https?://10\.|\.service\.consul|\.cluster[:/]' \
  /alloc /etc /home /opt /root /srv /usr/local /var /work)
[ $? -eq 1 ] || fail "cluster addresses present, or grep failed"
EOS

echo "Job base image OK: $image"
