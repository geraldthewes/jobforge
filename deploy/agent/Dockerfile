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

ARG OPENCODE_VERSION=2.6.7
ARG TEA_VERSION=0.16.0

# Gitea tea CLI, built from source: the release binaries use an older Go and
# golang.org/x/net with known vulnerabilities. The runner does not use tea.
FROM golang:1.27.5-trixie AS tea
ARG TEA_VERSION
RUN git clone --depth 1 --branch "v${TEA_VERSION}" https://gitea.com/gitea/tea.git /src
WORKDIR /src
RUN go get golang.org/x/net@latest golang.org/x/crypto@latest \
    && go mod tidy \
    && CGO_ENABLED=0 go build -trimpath \
        -ldflags "-s -w -X gitea.dev/tea/modules/version.Version=${TEA_VERSION}" \
        -o /tea .

FROM node:26-trixie-slim AS opencode
ARG OPENCODE_VERSION
RUN npm install --global "@opencode/cli@${OPENCODE_VERSION}" \
    && cp "$(readlink -f "$(command -v opencode)")" /opencode

FROM python:3.15-slim-trixie

ENV DEBIAN_FRONTEND=noninteractive \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

# apt-get upgrade picks up security fixes not yet in the base image.
RUN apt-get update && apt-get upgrade -y \
    && apt-get install -y --no-install-recommends \
        bash \
        ca-certificates \
        coreutils \
        curl \
        git \
        jq \
    && rm -rf /var/lib/apt/lists/*

# GitHub CLI. The runner opens pull requests with curl; gh is available for debugging.
RUN curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg \
        -o /usr/share/keyrings/githubcli-archive-keyring.gpg \
    && chmod go+r /usr/share/keyrings/githubcli-archive-keyring.gpg \
    && echo "deb [arch=$(dpkg --print-architecture) signed-by=/usr/share/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" \
        > /etc/apt/sources.list.d/github-cli.list \
    && apt-get update \
    && apt-get install -y --no-install-recommends gh \
    && rm -rf /var/lib/apt/lists/*

COPY --from=tea /tea /usr/local/bin/tea
COPY --from=opencode /opencode /usr/local/bin/opencode

# uv installs sourced-review into the image Python and is not kept in the
# image. The catalog stays on disk because it is not part of the packaged
# distribution.
ENV UV_BREAK_SYSTEM_PACKAGES=1
ARG SOURCED_REVIEW_DIR=sourced-review
COPY ${SOURCED_REVIEW_DIR} /opt/sourced-review
RUN --mount=from=ghcr.io/astral-sh/uv:0.14.0,source=/uv,target=/usr/local/bin/uv \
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
