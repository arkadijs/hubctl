# Hub CTL runner image: static musl hubctl + hubctl-extensions + the tools extensions shell out to.
#
# Build from the already-built static binary (see `make build-musl`, `make image`):
#   docker buildx build --platform linux/amd64,linux/arm64 -t hubctl .
#
# Published as ghcr.io/arkadijs/hubctl.
FROM alpine:3.20

ARG TARGETARCH
# hubctl-extensions repository (URL or path) and branch or tag baked into the image
ARG EXTENSIONS_REPO=https://github.com/arkadijs/hubctl-extensions.git
# Pinned extensions commit (reproducible images). Advance with `make bump-extensions`.
ARG EXTENSIONS_REF=ef6b26b1383f14577ba10c6616cc63b8811cbb9b
ARG VERSION=dev
ARG REVISION=unknown
ARG SOURCE=https://github.com/arkadijs/hubctl

LABEL org.opencontainers.image.title="hubctl" \
      org.opencontainers.image.description="Stack composition and lifecycle tool with extensions" \
      org.opencontainers.image.source="${SOURCE}" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}" \
      org.opencontainers.image.licenses="MPL-2.0"

# kubectl, jq and yq are required by hubctl-extensions' check-tools. The extensions use mikefarah's
# Go yq v4.16+ (`yq e ...`), which is what Alpine's `yq` package is (not the Python jq wrapper).
# util-linux-misc provides `column` (hubctl ls, ...); nodejs + npm are needed by `hubctl pull`
# (post-install runs `npm ci` when npm is present); aws-cli, git, make, openssh-client are used
# by common component deployments.
RUN apk --no-cache add \
    aws-cli \
    bash \
    ca-certificates \
    curl \
    git \
    jq \
    kubectl \
    make \
    nodejs \
    npm \
    openssh-client \
    util-linux-misc \
    yq

COPY bin/linux-musl/hubctl-linux-${TARGETARCH}-musl /usr/local/bin/hubctl
# `hub` is the pre-rename binary name, kept for old scripts and Makefiles
RUN ln -s /usr/local/bin/hubctl /usr/local/bin/hub

# /usr/local/share/hubctl is part of the extensions lookup path (after ./.hubctl, $HUBCTL_EXTENSIONS and ~/.hubctl)
RUN hubctl extensions install --repo "${EXTENSIONS_REPO}" --channel "${EXTENSIONS_REF}" /usr/local/share/hubctl \
    && test -x /usr/local/share/hubctl/hubctl-ls \
    && hubctl version

WORKDIR /work
ENTRYPOINT ["hubctl"]
