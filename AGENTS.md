# AGENTS.md — `hubctl` (formerly `hub` CLI)

## Project
**`hubctl`** (historically `hub` / Hub CLI) is a Go-based stack composition and lifecycle management tool that deploys software stacks composed of self-contained **components**, both described by YAML manifests (`hub.yaml` for stacks, `hub-component.yaml` for components, `params.yaml` for input overlays). Components receive input parameters, execute deployment technology drivers by convention (Makefile, shell scripts, Terraform, Helm, Kustomize, Skaffold, or bare manifests), and emit outputs and capability `provides:`. Downstream components consume upstream outputs and declare capability `requires:` (and optional disambiguating `depends:`). `hubctl` maintains a compressed (gzip) and optionally encrypted (AES-256-GCM via password or AWS/Azure/GCP KMS) YAML state file (`hub.yaml.state`, locally or in S3/GCS/Azure Blob) recording stack parameters, per-component state/outputs, stack outputs, `provides`, and deployment operation history. It is extensible via external scripts/programs (`hubctl-extensions`, formerly `hub-extensions`).

Read first before making changes:
- `/home/arkadi/hubctl/FINDINGS.md` — architecture reverse-engineering, exact `file:line` audit of v1 state & parameter/output mechanics, `hub-extensions` compatibility findings, bug inventory, and modernization traps (do not re-derive; append new findings as you go).
- `/home/arkadi/hubctl/PLAN.md` — phased implementation & test checklist covering Priority 1 (component-scoped outputs, `requires:`-aware replay, state v2 + converter), Priority 2 (state parameter editing / pruning), Priority 3 (`hub` -> `hubctl` rename), bugfixes, modernization, and integration tests.

## Repositories & Workspace Layout
All three repositories sit side-by-side under `/home/arkadi/`:
- `/home/arkadi/hubctl` — main Go repository (`origin`: `git@github.com:arkadijs/hubctl.git`, branch `main`).
  - `cmd/hub/` (to be renamed/aliased for `hubctl`):
    - `cmd/` — Cobra CLI root and subcommands (`elaborate`, `deploy`, `undeploy`, `explain`, `render`, `invoke`, `backup`, `pull`, `kubeconfig`, `extensions`, `init`, `util`, `version`, and new `state`).
    - `manifest/` — YAML manifest types, JSON Schema validation, `depends` topological sort (`GenerateLifecycleOrder`), parameter flattening, well-known parameters.
    - `compose/` — `elaborate` stack assembly (`fromStack` inheritance, parameter/output merging, `requires`/`provides` wiring) and `backup unbundle`.
    - `parameters/` — parameter locking, `${...}` curly & `#{...}` CEL evaluation, `FindValue` scoping, `ExpandParameters`, and output expansion.
    - `state/` — state YAML types (`StateManifest`, `StateStep`), parsing, merging, background throttled writer, `explain`, and (planned) v2 state & `state` subcommand operations.
    - `lifecycle/` — `deploy` / `undeploy` / `invoke` / `render` / `backup` execution loop, implementation probing (`probe.go`), stdout `Outputs:` & OTP secret capture (`outputs.go`), `requires`/`provides` checks (`requirement.go`, `provides.go`), ready probes (`ready.go`), templating (`template.go` — curly, mustache, Go/Sprig).
    - `storage/` — multi-backend I/O (local FS, `s3://`, `gs://`, `az://`) with lockfile checks, gzip compression, and `crypto/` envelope encryption.
    - `ext/` — extension discovery (`./.hub`, `$HUB_EXTENSIONS`, `~/.hub`, `/usr/local/share/hub`, `/usr/share/hub`, `$PATH`) and `extensions install/update`.
    - `kube/`, `aws/`, `azure/`, `gcp/`, `git/`, `filecache/`, `metrics/`, `api/` (`-tags api` SuperHub client).
  - `cmd/cel/` — standalone CEL evaluation helper CLI.
  - `test/` — manifest fixtures and (planned) end-to-end integration test suites.
- `/home/arkadi/hubctl.wiki` — cloned documentation wiki (`https://github.com/agilestacks/hub.wiki.git`, 27 Markdown pages covering manifests, lifecycle, templating, state, backups, encryption, and extensions). Keep documentation updates synchronized here as features land.
- `/home/arkadi/hubctl-extensions` — cloned extensions repository (`git@github.com:arkadijs/hubctl-extensions.git`, branch `main`). Contains extension shell/Node scripts (`hub-component-terraform`, `hub-component-helm-deploy`, `hub-component-kustomize`, `hub-stack-*`, `hub-configure`, `hub-show`, etc., plus Bats tests in `tests/`). Note: several scripts already probe `which hubctl` first with fallback to `hub`!

## Core Priorities & Architectural Invariants

1. **Priority 1 — Component-Scoped Outputs, `requires:`-Aware Replay, and State v2**:
   - **Never store cumulative output pools in `StateStep`**. In state `version: 2`, `state.Components[comp]` stores **only** outputs emitted by `comp` itself (from `captureOutputs`, `gitOutputs`, and `captureProvides`). Top-level `CapturedOutputs` pool is eliminated in v2.
   - **Deterministic upstream output replay**: When evaluating parameters, templates, or ready conditions for downstream component `C` (at index `i` in `lifecycle.order`), dynamically replay available outputs from upstream components `order[0..i-1]` in deterministic priority order:
     1. Base `lifecycle.order` (`0 .. i-1`, later overrides earlier for unqualified names; same-`ComponentKind` plain-name hiding preserved).
     2. Upstream providers matching `C`'s `requires:` (via `provides` map, filtered to components upstream of `C`), taking precedence over unrelated upstream components that happen to share an unqualified output name.
     3. Explicit `depends:` on `C`'s `ComponentRef` (`depends[0]` highest priority among dependencies).
     4. Component-qualified references (`${producer:output.name}` for outputs, `param|C` for parameters) are always exact and unambiguous.
   - **State v1 -> v2 converter**: Provide `hubctl state migrate` (alias `convert`) with exact attribution where `output.Component` is known plus fuzzy/manifest-assisted output pruning for legacy unattributed, orphaned, or undeployed-component outputs.

2. **Priority 2 — Explicit State Parameter Editing & Pruning ("Unstuck" State)**:
   - Merging `state.StackParameters` into `deploy` when a parameter is absent from current manifests is an **intentional collaborative feature** (allowing partial deploys by multiple operators without erasing each other's inputs). Do **not** blindly break that default behavior.
   - Provide explicit `hubctl state` commands (`edit`, `param ls|get|set|rm|prune`, `output`, `component rm`) that transparently handle gzip + encryption + remote storage (`storage.Read`/`Write`) so operators can inspect, set (including clearing to `""` for `empty: allow`), drop specific global/component parameters, or prune parameters removed from `hub.yaml.elaborate`.

3. **Priority 3 — Rename `hub` -> `hubctl` and `hub-extensions` -> `hubctl-extensions`**:
   - Primary binary and Cobra root command become `hubctl`; extensions repo and default remote become `hubctl-extensions` (`https://github.com/arkadijs/hubctl-extensions.git`).
   - Rename/update `hubctl-extensions` scripts and references to `hubctl` (with backward-compatible symlinks/fallbacks where appropriate), and remove the obsolete `epam/hub-state` download from `hubctl-extensions/post-install` since `hubctl state` is now built into `hubctl`.
   - Preserve compatibility with existing stacks: keep `HUB_*` environment variables (setting both `HUBCTL` and `HUB` to executable path in nested CLI env), `.hub` / `~/.hub` (alongside `.hubctl` / `~/.hubctl`), `hubctl-<ext>` then `hub-<ext>` script lookup, and existing decryption formats (PBKDF2/AES-GCM).

## Build, Test, and Resource Rules

Always enforce the host build resource limits (`<= 4` parallel jobs, `nice -n 10`, `1 GiB` memory cap):
- **Important Go `arm64` note (see `FINDINGS.md` §7.1)**: Do **not** wrap `go build` / `go test` in `ulimit -v 1048576` on 64-bit Linux (`linux/arm64`) — Go's runtime reserves >1 GiB of virtual address space (`RLIMIT_AS`) at startup and `go tool asm` segfaults under a 1 GiB virtual limit even when RSS is ~25 MiB. Use `GOMEMLIMIT=1024MiB` (and `-p 4` with `nice -n 10`) for Go commands; use `ulimit -v 1048576` only for non-Go tools if needed.

```sh
# Build hubctl (currently cmd/hub until Phase 3 rename)
GOMEMLIMIT=1024MiB nice -n 10 go -C /home/arkadi/hubctl build -p 4 -o bin/linux/hubctl ./cmd/hub

# Run unit & integration tests (max 4 parallel packages)
GOMEMLIMIT=1024MiB nice -n 10 go -C /home/arkadi/hubctl test -p 4 -race -timeout 60s ./cmd/...

# Vet
GOMEMLIMIT=1024MiB nice -n 10 go -C /home/arkadi/hubctl vet -p 4 -composites=false ./...
# Lint
GOMEMLIMIT=1024MiB nice -n 10 golangci-lint run --concurrency=4 ./...
```

## Working Conventions
- **Branching**: Work on `main` / base branch by default across `hubctl`, `hubctl-extensions`, and `hubctl.wiki` unless explicitly asked to create a branch.
- **Commits & Pushes**: Do not commit or push to git remotes (`hubctl`, `hubctl.wiki`, `hubctl-extensions`) unless explicitly asked by the user. When committing, include AI / Antigravity attribution.
- **Approved Upstream Decisions (user, 2026-12-05)**:
  - Adopt `epam/hubctl` items `U1–U9` + `U11` (by spirit with our bugfixes; hooks use `componentDir` as working directory per `U2`; `$HUB_STACK_NAME` falls back to `util.PlainName(meta.Name)` without `golang-petname` per `U9`).
  - **Skip `U10` (`go-git/v5`)** — retain native `git` CLI execution.
  - Adopt `hubctl-extensions` items `E1–E3` (including native Go `compA...compB` range expressions in `-c`) and `D1` wiki/tutorial updates from `epam/hubctl.io`.
- **Integration-First Testing**: Prefer realistic, hermetic integration tests exercising real YAML manifests, dummy/scripted components (`deploy` / `undeploy` / `backup` scripts emitting `Outputs:` and OTP secrets), compressed & encrypted state files, partial redeployments (`-c`, `-o`, `-l`), state v1->v2 migration, and `hubctl state` mutations over brittle mock-heavy unit tests.
- **Keep Documents Current**: Update `FINDINGS.md` when uncovering subtleties or design trade-offs, and tick off `[x]` items in `PLAN.md` as phases complete.
