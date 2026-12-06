# Hub CTL images, built from the already-built static binary (see `make build-musl`, `make image`):
#   docker buildx build --platform linux/amd64,linux/arm64 -t hubctl .                      # runner (default)
#   docker buildx build --platform linux/amd64,linux/arm64 --target toolbox -t toolbox .   # toolbox
#
# Stages:
#   runner  - static musl hubctl + hubctl-extensions + the tools extensions shell out to.
#             Published as ghcr.io/arkadijs/hubctl. This is the default (last) stage.
#   toolbox - runner + helm, terraform, Azure CLI, Google Cloud CLI, vim: everything a component may
#             need when deployed from a container or a Kubernetes pod (`hubctl stack deploy` with the
#             docker / kubernetes profile, `hubctl toolbox`). No ENTRYPOINT, so a pod can run
#             `sleep infinity`. Published as ghcr.io/arkadijs/hubctl-toolbox.

FROM alpine:3.24 AS runner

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


# Azure CLI in a virtualenv (no apk package). Same base, so the venv runs unchanged in the toolbox.
FROM alpine:3.24 AS azure-cli
# Pinned; bump deliberately (Dependabot does not track Dockerfile ARGs).
ARG AZURE_CLI_VERSION=2.67.0
RUN apk --no-cache add python3 py3-pip build-base python3-dev libffi-dev openssl-dev cargo
RUN python3 -m venv /opt/azure-cli \
    && /opt/azure-cli/bin/pip install --no-cache-dir "azure-cli==${AZURE_CLI_VERSION}" \
    && find /opt/azure-cli -name '__pycache__' -type d -prune -exec rm -rf {} + \
    && /opt/azure-cli/bin/az version >/dev/null


# Google Cloud CLI (gcloud) from the official tarball; uses the system python3.
FROM alpine:3.24 AS gcloud
ARG TARGETARCH
ARG GOOGLE_CLOUD_CLI_VERSION=500.0.0
RUN apk --no-cache add curl python3 \
    && case "${TARGETARCH}" in amd64) arch=x86_64 ;; arm64) arch=arm ;; *) echo "unsupported ${TARGETARCH}" >&2; exit 1 ;; esac \
    && curl -fsSL "https://dl.google.com/dl/cloudsdk/channels/rapid/downloads/google-cloud-cli-${GOOGLE_CLOUD_CLI_VERSION}-linux-${arch}.tar.gz" \
        | tar xz -C /opt \
    && /opt/google-cloud-sdk/install.sh --quiet --usage-reporting=false --path-update=false \
        --command-completion=false --rc-path=/dev/null \
    && rm -rf /opt/google-cloud-sdk/platform/bundledpythonunix /opt/google-cloud-sdk/.install/.backup \
    && find /opt/google-cloud-sdk -name '__pycache__' -type d -prune -exec rm -rf {} +


FROM runner AS toolbox
ARG TARGETARCH
# 1.5.x is the last MPL-licensed Terraform; override for newer.
ARG TERRAFORM_VERSION=1.5.7

LABEL org.opencontainers.image.title="hubctl-toolbox" \
      org.opencontainers.image.description="hubctl with helm, terraform, aws, az and gcloud CLIs for deploying stacks from a container or a Kubernetes pod"

RUN apk --no-cache add helm python3 vim unzip \
    && curl -fsSL -o /tmp/terraform.zip \
        "https://releases.hashicorp.com/terraform/${TERRAFORM_VERSION}/terraform_${TERRAFORM_VERSION}_linux_${TARGETARCH}.zip" \
    && unzip -q /tmp/terraform.zip terraform -d /usr/local/bin \
    && rm -f /tmp/terraform.zip \
    && apk --no-cache del unzip

COPY --from=azure-cli /opt/azure-cli /opt/azure-cli
COPY --from=gcloud /opt/google-cloud-sdk /opt/google-cloud-sdk
RUN ln -s /opt/azure-cli/bin/az /usr/local/bin/az \
    && ln -s /opt/google-cloud-sdk/bin/gcloud /usr/local/bin/gcloud \
    # the extensions of the Kubernetes profile put /usr/local/share/hub/bin on PATH
    && ln -s /usr/local/share/hubctl /usr/local/share/hub

ENV CLOUDSDK_PYTHON=/usr/bin/python3 \
    CLOUDSDK_CORE_DISABLE_PROMPTS=1 \
    USER=root UID=0 GID=0

# a Kubernetes pod runs `sleep infinity`; `docker run` gets a shell
ENTRYPOINT []
CMD ["bash"]


# keep the runner image the default build target
FROM runner
