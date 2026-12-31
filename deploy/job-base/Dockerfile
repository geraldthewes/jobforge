# Job base image: the runtime that jobforge agent jobs need, and nothing else.
# Images for a specific job type start FROM it and add their own tools.
#
#   make job-base-build
#
# builds and checks it.
#
#   REGISTRY_URL=registry.cluster:5000 make job-base-push
#
# also scans it with Trivy and pushes it.
#
# Do not add coding agents, sourced-review, git-host CLIs, cluster config or
# credentials here; check.sh looks for them. Jobforge injects config and secrets
# when a job starts.
#
# Environment variables set here:
#   PYTHONDONTWRITEBYTECODE=1  Python writes no .pyc files into the checkout
#   PYTHONUNBUFFERED=1         Python output reaches the job log immediately
# The Python base image also sets PATH, LANG, PYTHON_VERSION and PYTHON_SHA256.

# Everything below is pinned, so a rebuild changes only what you raise here:
# the base image digest and the Debian snapshot. Raise them to pick up security
# fixes, for example when the Trivy scan fails.
FROM python:3.15-slim-trixie@sha256:0f67aa500f18586fe4e9bb124c4431661e28e5254fddab76027fc8b8fc751b8a
ARG DEBIAN_SNAPSHOT=20261231T000000Z

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1

# The Debian snapshot fixes every apt package version, here and in images built
# FROM this one. apt-get upgrade picks up the security fixes in it that are not
# yet in the base image. A snapshot's release files expire, so their date is not
# checked; signatures still are.
RUN sed -Ei "s|^URIs: http://deb.debian.org/(.+)$|URIs: http://snapshot.debian.org/archive/\1/${DEBIAN_SNAPSHOT}|" \
        /etc/apt/sources.list.d/debian.sources \
    && echo 'Acquire::Check-Valid-Until "false";' > /etc/apt/apt.conf.d/99snapshot \
    && export DEBIAN_FRONTEND=noninteractive \
    && apt-get update && apt-get upgrade -y \
    && apt-get install -y --no-install-recommends \
        bash \
        ca-certificates \
        coreutils \
        curl \
        git \
        jq \
    && rm -rf /var/lib/apt/lists/*

RUN useradd --create-home --uid 1000 --shell /bin/bash agent \
    && mkdir -p /work /alloc \
    && chown -R agent:agent /work /alloc

USER agent
WORKDIR /work

CMD ["bash"]
