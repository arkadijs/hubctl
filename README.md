# Hub CTL (`hubctl`)

`hubctl` (formerly `hub`) is a stack composition and lifecycle management tool for deploying interdependent software and infrastructure components described by YAML manifests.

## Quick Usage

```shell
hubctl elaborate hub.yaml params.yaml -o hub.yaml.elaborate
hubctl deploy hub.yaml.elaborate -e NAME=stage
hubctl explain hub.yaml.state
hubctl state param ls -m hub.yaml.elaborate --obsolete hub.yaml.state
hubctl state migrate hub.yaml.elaborate hub.yaml.state
hubctl version
hubctl help
```

## Upgrading from `hub`

See the wiki page [Upgrading from hub](../hubctl.wiki/Upgrading-from-hub.md): renamed binary and extensions, removed SaaS/API/metrics features, and the v1 to v2 state migration (`hubctl state migrate`). Old `hub` and `hubctl` builds from before the state v2 change cannot read a v2 file - they stop with `State file version = 2 but it must be 1` - so upgrade every operator of a shared state before migrating. Run `hubctl doctor` to check tools, extensions, credentials and your state file version.

## Installation

Release archives (`hubctl_<Os>_<arch>`) and small static Linux binaries (`hubctl-linux-<arch>-musl`, plus UPX-compressed `-musl-upx`) are published on the GitHub Releases page. `hubctl` collects no usage metrics and has no network dependency besides the cloud/storage/Git endpoints you configure.

### Container image

A multi-arch (`linux/amd64`, `linux/arm64`) runner image with `hubctl`, the `hub` compatibility symlink, `hubctl-extensions` (baked in `/usr/local/share/hubctl`), and `aws`, `kubectl`, `jq`, `yq`, `git`, `make`, `ssh` is published to GitHub Container Registry:

```shell
docker run --rm ghcr.io/arkadijs/hubctl version
docker run --rm -v "$PWD":/work -w /work ghcr.io/arkadijs/hubctl elaborate hub.yaml params.yaml -o hub.yaml.elaborate
```

Tags: `vX.Y.Z`, `X.Y` and `latest` for releases; `edge` (latest `main`) and `sha-<short>` for development builds.
Build locally with `make image` (needs Docker; `EXTENSIONS_REF=<branch|tag>` selects the extensions version baked in).

### Verifying downloads

Release checksums and container images are signed with [cosign](https://docs.sigstore.dev/cosign/overview/) keyless signing (GitHub Actions OIDC identity) and ship with SBOMs; the images also carry SBOM and provenance attestations.

```shell
# release archives: verify the checksums file, then the archive
cosign verify-blob \
  --certificate-identity-regexp '^https://github.com/arkadijs/hubctl/\.github/workflows/.+@refs/tags/v.+$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --signature hubctl_checksums.txt.sig --certificate hubctl_checksums.txt.pem \
  hubctl_checksums.txt
sha256sum --ignore-missing -c hubctl_checksums.txt

# static musl binaries: same, with checksums-musl-<arch>.txt(.sig|.pem)

# container image
cosign verify ghcr.io/arkadijs/hubctl:latest \
  --certificate-identity-regexp '^https://github.com/arkadijs/hubctl/\.github/workflows/.+@refs/(tags/v.+|heads/main)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Extensions

Optionally, install `hubctl-extensions`:

```shell
hubctl extensions install
```

`hubctl-extensions` requires `jq` and the Go `yq` **v4.16 or newer** ([mikefarah/yq](https://github.com/mikefarah/yq), `yq e ...` syntax) - not the Python `yq` 3.x jq wrapper, which has an incompatible command line. See the wiki page [Docker image](../hubctl.wiki/Docker-image.md) for a ready-made image.
Optionally install Node.js and NPM for `hubctl pull`, and cloud/Kubernetes CLIs (`aws`, `az`, `gcloud`, `kubectl`, `eksctl`, `helm`, `terraform`) as required by your components.

## Development

### Build

```shell
make
```

Or directly with `go`:

```shell
go build -o bin/$(go env GOOS)/hubctl github.com/arkadijs/hubctl/cmd/hubctl
```

Static musl binary (requires Docker; output in `bin/linux-musl/`):

```shell
make build-musl             # GOARCH=arm64 for arm64, UPX=1 to compress
```

### Test & Vet

```shell
make test
make vet
```

### Clean up

```shell
make clean
```

## Documentation

Full documentation is maintained in the companion wiki (`../hubctl.wiki`), alongside architecture notes in [AGENTS.md](AGENTS.md), [FINDINGS.md](FINDINGS.md), and [PLAN.md](PLAN.md).
