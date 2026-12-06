# AGENTS.md — `hubctl`

## Project
**`hubctl`** (formerly `hub`) is a Go-based stack composition and lifecycle management tool that deploys software stacks composed of self-contained **components**, both described by YAML manifests (`hub.yaml` for stacks, `hub-component.yaml` for components, `params.yaml` for input overlays). Components receive input parameters, execute deployment technology drivers by convention (Makefile, shell scripts, Terraform, Helm, Kustomize, Skaffold, or bare manifests), and emit outputs and capability `provides:`. Downstream components consume upstream outputs and declare capability `requires:` (and optional disambiguating `depends:`). `hubctl` maintains a compressed (gzip) and optionally encrypted (AES-256-GCM via password or AWS/Azure/GCP KMS) YAML state file (`hub.yaml.state`, locally or in S3/GCS/Azure Blob) recording stack parameters, per-component state/outputs, stack outputs, `provides`, and deployment operation history. It is extensible via external scripts/programs (`hubctl-extensions`).

Reference docs:
- `FINDINGS.md` — architecture notes, state v1/v2 & parameter/output mechanics, `hubctl-extensions` compatibility, and modernization notes.
- `PLAN.md` — implementation and test checklist.

## Repositories & Workspace Layout
All three repositories sit side-by-side in the same parent directory:
- `.` (`hubctl`) — main Go repository (`origin`: `https://github.com/arkadijs/hubctl.git`, branch `main`).
  - `cmd/hubctl/`:
    - `cmd/` — Cobra CLI root and subcommands (`elaborate`, `deploy`, `undeploy`, `explain`, `render`, `invoke`, `backup`, `pull`, `kubeconfig`, `extensions`, `init`, `util`, `version`, `state`).
    - `manifest/` — YAML manifest types, JSON Schema validation, `depends` topological sort (`GenerateLifecycleOrder`), parameter flattening.
    - `compose/` — `elaborate` stack assembly (`fromStack` inheritance, parameter/output merging, `requires`/`provides` wiring) and `backup unbundle`.
    - `parameters/` — parameter locking, `${...}` curly & `#{...}` CEL evaluation, `FindValue` scoping, `ExpandParameters`, and output expansion.
    - `state/` — state YAML types (`StateManifest`, `StateStep`), v2 schema & v1->v2 migration, parsing, merging, background throttled writer, `explain`, and `state` editing/pruning.
    - `lifecycle/` — `deploy` / `undeploy` / `invoke` / `render` / `backup` execution loop, implementation probing, stdout `Outputs:` & OTP secret capture, `requires`/`provides` checks, ready probes, templating (curly, mustache, Go/Sprig).
    - `storage/` — multi-backend I/O (local FS, `s3://`, `gs://`, `az://`) with lockfile checks, gzip compression, and `crypto/` envelope encryption.
    - `ext/` — extension discovery (`./.hubctl`, `./.hub`, `$HUBCTL_EXTENSIONS`, `$HUB_EXTENSIONS`, `~/.hubctl`, `~/.hub`, `/usr/local/share/{hubctl,hub}`, `/usr/share/{hubctl,hub}`, `$PATH`) and `extensions install/update`.
    - `kube/`, `aws/`, `azure/`, `gcp/`, `git/`. (The `api/` SuperHub client, `metrics/` usage reporting and `filecache/` packages were removed; the SaaS no longer exists. `hubctl` sends no telemetry.)
  - `cmd/cel/` — standalone CEL evaluation helper CLI.
  - `test/` — manifest fixtures.
- `../hubctl.wiki` — cloned documentation wiki (`https://github.com/arkadijs/hubctl.wiki.git`, branch `master`). Keep documentation synchronized here as features change.
- `../hubctl-extensions` — extensions repository (`https://github.com/arkadijs/hubctl-extensions.git`, branch `main`). Contains extension shell/Node scripts and Bats tests in `tests/`.

## Architectural Invariants

1. **Component-Scoped Outputs, `requires:`-Aware Replay, and State v2**:
   - **Never store cumulative output pools in `StateStep`**. In state `version: 2`, `state.Components[comp]` stores **only** outputs emitted by `comp` itself.
   - **Deterministic upstream output replay**: When evaluating parameters, templates, or ready conditions for downstream component `C` (at index `i` in `lifecycle.order`), dynamically replay available outputs from upstream components `order[0..i-1]` in deterministic priority order:
     1. Base `lifecycle.order` (`0 .. i-1`, later overrides earlier for unqualified names; same-`ComponentKind` plain-name hiding preserved).
     2. Upstream providers matching `C`'s `requires:` (via `provides` map, filtered to components upstream of `C`).
     3. Explicit `depends:` on `C`'s `ComponentRef` (`depends[0]` highest priority among dependencies).
     4. Component-qualified references (`${producer:output.name}` for outputs, `param|C` for parameters) are always exact and unambiguous.

2. **Explicit State Parameter Editing & Pruning**:
   - Merging `state.StackParameters` into `deploy` when a parameter is absent from current manifests is an **intentional collaborative feature** (allowing partial deploys by multiple operators without erasing each other's inputs). Preserve that default behavior.
   - Use `hubctl state` commands (`migrate`, `edit`, `param ls|get|set|rm|prune`, `output ls|rm`, `component ls|rm`) to inspect or clean up obsolete/stuck state entries.

3. **Backward Compatibility & Conventions**:
   - Keep `HUB_*` environment variables (exporting both `HUBCTL` and `HUB` to executable path in nested CLI env), `.hub` / `~/.hub` fallback paths, `hubctl-<ext>` then `hub-<ext>` script lookup, and existing PBKDF2/AES-GCM decryption formats.
   - Hooks execute with `componentDir` as working directory (`U2`); retain native `git` CLI execution (do not introduce `go-git`).

## Build, Test, and Lint

```sh
# Build hubctl
go build -o bin/linux/hubctl ./cmd/hubctl

# Run unit & integration tests
go test -race ./cmd/...

# Vet
go vet -composites=false ./...

# Lint
golangci-lint run ./...

# Small static musl build via Docker (golang:alpine) -> bin/linux-musl/hubctl-linux-<arch>-musl
make build-musl            # GOARCH=arm64, UPX=1 optional
```

CI (`.github/workflows/go.yaml`) runs tests + lint on ubuntu/macos and a `musl` job (amd64 + arm64) that builds, checks the binary is static, and smoke-tests it on Alpine and Debian. `release.yaml` attaches `hubctl-linux-<arch>-musl[-upx]` to the GoReleaser release. The `Tests` workflow also runs on pushes that touch `Dockerfile` / `.dockerignore` (so an extensions pin bump rebuilds the images).

## Working Conventions
- **Branching**: Work on `main` / base branch by default across `hubctl`, `hubctl-extensions`, and `hubctl.wiki` unless explicitly asked to create a branch.
- **Commits & Pushes**: Do not commit or push to git remotes (`hubctl`, `hubctl.wiki`, `hubctl-extensions`) unless explicitly asked by the user. When committing, include AI / Antigravity attribution.
- **Integration-First Testing**: Prefer realistic, hermetic integration tests exercising real YAML manifests, scripted components (`deploy` / `undeploy` / `backup`), compressed & encrypted state files, partial redeployments (`-c`, `-o`, `-l`), state v1->v2 migration, and `hubctl state` mutations.
- **Keep Documents Current**: Update `FINDINGS.md` when uncovering subtleties or design trade-offs, and keep `PLAN.md` in sync as work progresses.

## Packaging notes
`make build-musl` builds the static musl binary in Docker; `make image` builds `ghcr.io/arkadijs/hubctl` locally (`docker build --target toolbox .` builds the toolbox). Extensions are named `hubctl-*` (`hub-*` symlinks kept) and use `.hubctl/` as working dir.

- **Two images, one `Dockerfile`:** stage `runner` (default; `ghcr.io/arkadijs/hubctl`) and stage `toolbox` (`ghcr.io/arkadijs/hubctl-toolbox`: runner + helm, terraform 1.5.x, Azure CLI, Google Cloud CLI, vim; no ENTRYPOINT so a Kubernetes pod can run `sleep infinity`). Tool versions are plain ARGs (`TERRAFORM_VERSION`, `AZURE_CLI_VERSION`, `GOOGLE_CLOUD_CLI_VERSION`), not tracked by Dependabot. `gsutil` is not shipped (it refuses Python 3.12); extensions and the `gcs` requirement use `gcloud storage`.
- **CI (`.github/workflows/image.yaml`):** the runner image builds multi-arch under QEMU (~2 min). The toolbox builds natively per architecture (`toolbox (amd64)` on `ubuntu-latest`, `toolbox (arm64)` on `ubuntu-24.04-arm`, overridable with the repository variable `ARM64_RUNNER`), smoke-tests each, pushes by digest with SBOM + provenance, then `toolbox-merge` creates the multi-arch tags with `docker buildx imagetools create` and cosign-signs the index. Images are pushed only from `main` and version tags. Never point `ARM64_RUNNER` at a self-hosted runner for pull requests (the push-by-digest jobs already skip pushing on PRs, but PR code would still run there).
- **Extensions pin:** the images bundle `hubctl-extensions` pinned to a commit (`ARG EXTENSIONS_REF` in the `Dockerfile`; `hubctl extensions install --channel` accepts a branch, tag or commit hash). Advance it with `make bump-extensions` as part of a release (or whenever extensions change and the images should follow); the push to `main` builds the images in CI as the test; cut the tag only after it is green.
- **Toolbox default in extensions:** `HUBCTL_TOOLBOX_IMAGE` (old `HUB_TOOLBOX_IMAGE` still read), default `ghcr.io/arkadijs/hubctl-toolbox:edge` until a release exists; switch it to `:latest` when v2.1.0 is tagged.

## Compatibility quirks to preserve
- State v2 (commit `3d842ce`) is unreadable by `hub` and older `hubctl`; never write v2 over a shared state without the migrate/`--force` paths and their `.v1.bak` + warning.
- S3 state keys are normalized (`s3://b/d/x` is key `d/x`). Older `hub`/hubctl stored the URL path verbatim (`/d/x`, wire path `//`): reads fall back to that legacy key with a warning; the next write creates the normalized object and then deletes the legacy one (migration; old tools no longer find the state). Keep the fallback. GCS and Azure strip the slash.
- `hubctl-extensions` needs Go `yq` v4.16+ (`yq e ...`), not the Python `yq` 3.x.
