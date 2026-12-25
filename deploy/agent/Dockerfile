# Unprivileged image for jobforge agent jobs.
#
# sourced-review's catalog/ directory is not part of the installed package, so
# the image installs it editable from a full checkout you pass in the build
# context. Do not copy credentials into the image; the Nomad job injects tokens
# through Vault templates at runtime.
#
#   REGISTRY_URL=registry.cluster:5000 make agent-push
#
# clones sourced-review, builds this image, scans it with Trivy and pushes it.
# `make agent-build` only builds it.
#
# SOURCED_REVIEW_DIR is a path inside the build context, not a host path.
# The default expects a directory named sourced-review in that context.
#
# opencode is installed with npm (@opencode/cli, published by the opencode
# maintainers with build provenance) in a build stage. The package ships a
# native binary, so only that binary is copied: Node and npm stay out of the
# final image. Headless flags used by the runner are
# `opencode run --standalone --auto` (see https://opencode.ai/docs/cli/commands).

# Everything below is pinned, so a rebuild changes only what you raise here:
# the versions, the Debian snapshot and the base image digests. Raise them to
# pick up security fixes, for example when the Trivy scan fails.
ARG OPENCODE_VERSION=2.6.7
ARG TEA_VERSION=0.16.0
ARG GH_VERSION=2.108.0
ARG DEBIAN_SNAPSHOT=20261224T000000Z

# Gitea tea CLI, built from source: the release binaries use an older Go and
# golang.org/x/net with known vulnerabilities. The runner does not use tea.
FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS tea
ARG TEA_VERSION
RUN git clone --depth 1 --branch "v${TEA_VERSION}" https://gitea.com/gitea/tea.git /src
WORKDIR /src
RUN go get golang.org/x/net@v0.65.0 golang.org/x/crypto@v0.62.0 \
    && go mod tidy \
    && CGO_ENABLED=0 go build -trimpath \
        -ldflags "-s -w -X gitea.dev/tea/modules/version.Version=${TEA_VERSION}" \
        -o /tea .

FROM node:26-trixie-slim@sha256:a74d637856659a6f5bb7e8e815a0c9c0be1901711ae0d0279c1e8a53e8d0c27e AS opencode
ARG OPENCODE_VERSION
RUN npm install --global "@opencode/cli@${OPENCODE_VERSION}" \
    && cp "$(readlink -f "$(command -v opencode)")" /opencode

FROM python:3.15-slim-trixie@sha256:0f67aa500f18586fe4e9bb124c4431661e28e5254fddab76027fc8b8fc751b8a
ARG GH_VERSION
ARG DEBIAN_SNAPSHOT

ENV DEBIAN_FRONTEND=noninteractive \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

# The Debian snapshot fixes every apt package version. apt-get upgrade picks up
# the security fixes in it that are not yet in the base image. A snapshot's
# release files expire, so their date is not checked; signatures still are.
RUN sed -Ei "s|^URIs: http://deb.debian.org/(.+)$|URIs: http://snapshot.debian.org/archive/\1/${DEBIAN_SNAPSHOT}|" \
        /etc/apt/sources.list.d/debian.sources \
    && echo 'Acquire::Check-Valid-Until "false";' > /etc/apt/apt.conf.d/99snapshot \
    && apt-get update && apt-get upgrade -y \
    && apt-get install -y --no-install-recommends \
        bash \
        ca-certificates \
        coreutils \
        curl \
        git \
        jq \
    && rm -rf /var/lib/apt/lists/*

# GitHub CLI. The runner opens pull requests with curl; gh is available for debugging.
# It comes from the release page because GitHub's apt repository only lists the
# latest version.
RUN deb="gh_${GH_VERSION}_linux_$(dpkg --print-architecture).deb" \
    && cd /tmp \
    && curl -fsSLO "https://github.com/cli/cli/releases/download/v${GH_VERSION}/${deb}" \
    && curl -fsSL "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_checksums.txt" \
        | grep " ${deb}\$" | sha256sum -c - \
    && dpkg -i "$deb" \
    && rm "$deb"

COPY --from=tea /tea /usr/local/bin/tea
COPY --from=opencode /opencode /usr/local/bin/opencode

# uv installs sourced-review into the image Python and is not kept in the
# image. The catalog stays on disk because it is not part of the packaged
# distribution.
ENV UV_BREAK_SYSTEM_PACKAGES=1
ARG SOURCED_REVIEW_DIR=sourced-review
COPY ${SOURCED_REVIEW_DIR} /opt/sourced-review
RUN --mount=from=ghcr.io/astral-sh/uv:0.14.0@sha256:63f073253f2826c7776cfd6072c08003422c4ada0ed87c7edc734ad2358f2c7f,source=/uv,target=/usr/local/bin/uv \
    uv pip install --system --no-cache -e /opt/sourced-review \
    && test -f /opt/sourced-review/catalog/catalog.yaml

RUN useradd --create-home --uid 1000 --shell /bin/bash agent \
    && mkdir -p /work /alloc \
    && chown -R agent:agent /work /alloc

USER agent
WORKDIR /work

# opencode uses only the cluster's local models, large (default) and fast.
# They need no API key. Without enabled_providers, opencode also offers models
# hosted outside the cluster.
COPY --chown=agent:agent opencode.json /home/agent/.config/opencode/opencode.json

# Review settings tuned for the same two models. Used when a job has no
# review.connection.
COPY --chown=agent:agent sourced-review.json /home/agent/.config/sourced-review/config.json

# Nomad's docker driver overrides the entrypoint with `bash /local/agent-runner.sh`.
CMD ["bash"]
