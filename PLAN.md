# Plan: `hubctl` Modernization, State v2, State Editing & Bugfixes

Created: 2026-12-05.
Context & architecture notes: see `AGENTS.md` and `FINDINGS.md` (section references `§X.Y` below refer to `FINDINGS.md`).

---

## Overview of Priorities

1. **Foundation — Integration Test Harness**: Build a fast, hermetic integration test harness first so we can reproduce current v1 bugs (`-c` stale output propagation, stuck global parameters, random map output order) as failing/regression tests before changing core state logic.
2. **Priority 1 — Component-Scoped Outputs, `requires:`-Aware Upstream Replay, and State v2 + Converter (`hubctl state migrate`)**: Eliminate the global cumulative output pool, store component outputs strictly within each component's scope in v2 state, replay upstream outputs deterministically respecting `lifecycle.order` -> `requires:` -> `depends:`, and ship a v1 -> v2 state converter with exact + fuzzy/manifest-assisted output pruning.
3. **Priority 2 — Explicit State Parameter Editing & Pruning (`hubctl state`)**: Keep collaborative state parameter merging intact while giving operators explicit tools (`hubctl state edit`, `hubctl state param ls|get|set|rm|prune`, `hubctl state component rm`) to inspect, clear (`""`), drop, or prune obsolete parameters from local/remote compressed & encrypted state files.
4. **Priority 3 — Rename `hub` -> `hubctl` and `hub-extensions` -> `hubctl-extensions`**: Rename CLI binary, Cobra command tree, extensions repository/entrypoints, build/release pipelines, and docs while maintaining backward compatibility for existing stacks (`HUB_*` env vars, `.hub`/`~/.hub` fallback paths, `hubctl-*` -> `hub-*` script fallback).
5. **Bugfixes, Approved Upstream Integrations (`U1–U9`, `U11`, `E1–E3`, `D1`), Usability Polish & Go Modernization**: Integrate approved `epam/*` improvements by spirit (explicitly **skipping `U10` `go-git`**; using `componentDir` for hooks per `U2`; adding native `compA...compB` component range expressions per `E2`), fix audited bugs, and modernize Go toolchain & dependencies safely.

---

## Phase 0: Hermetic Integration Test Harness & Baseline Reproductions

Goal: Establish end-to-end integration tests (`test/integration/` or `cmd/hubctl/integration_test.go`) running full `elaborate -> deploy -> redeploy (-c/-o/-l) -> explain -> render -> invoke -> backup -> undeploy` flows against temporary stacks with shell/bare/template components, gzip, and AES-GCM password encryption.

- [x] Create an integration test builder helper (`StackFixture` in Go using `t.TempDir()`) that programmatically or from `testdata/` writes `hub.yaml`, `params.yaml`, component `hub-component.yaml` + executable `deploy`/`undeploy`/`backup` scripts + `.template` files, and invokes CLI/core entrypoints without network or cloud dependencies.
- [x] Refactor fatal exit points along core `elaborate` / `deploy` / `state` paths (or wrap CLI execution via `exec.Command` binary compiled once in `TestMain` + direct package-level APIs returning `error`) so both exit codes/stderr and internal state structures can be asserted cleanly.
- [x] Add baseline integration tests covering:
  - [x] Multi-component `elaborate` (`fromStack`, `params.yaml`, `-e` overrides, `lifecycle.order` topological sort, `requires`/`provides` wiring).
  - [x] Full `deploy` capturing stdout `Outputs:`, `file://` outputs, `HUB_RANDOM` OTP `secrets:`, `curly`/`mustache`/`go` templates, and compressed + password-encrypted `hub.yaml.state`.
  - [x] Reproduction test for **Priority 1**: 4-component chain (`vpc -> db -> cache -> app`) where `db` is redeployed individually (`-c db`) with a new endpoint, followed by `-c app`, proving `app` receives `db`'s updated output **without** synthetic `depends: [db]`.
  - [x] Reproduction test for **`requires:` disambiguation**: two upstream providers (`postgres` providing `postgresql`, `mysql` providing `mysql`, both emitting `db.host` and `db.port`) followed by `app` declaring `requires: [postgresql]`, verifying `app` deterministically receives `postgres`'s `db.host` even though `mysql` is later in `lifecycle.order`.
  - [x] Reproduction test for **Priority 2**: deploying stack with global parameter `legacy.flag`, removing `legacy.flag` from `hub.yaml`/`params.yaml`, re-elaborating, and using `hubctl state param prune` / `hubctl state param rm` to unstuck it; plus resetting an `empty: allow` parameter back to `""`.

---

## Phase 1 (Priority 1): Component-Scoped Outputs, `requires:` Replay & State v2

### 1.1 State v2 Schema & Storage (`cmd/hub/state/`)
- [x] Update `StateManifest` and `StateStep` (`state/types.go`, `FINDINGS.md §2.2`):
  - Bump current schema constant `CurrentStateVersion = 2` (while keeping `StateVersionV1 = 1` constant).
  - In v2, `StateStep.CapturedOutputs` contains **only** outputs owned by that component (`o.Component == componentName`; normalize `o.Component = componentName` on load/save).
  - Omit top-level `StateManifest.CapturedOutputs` in v2 (`nil` when marshaling v2; retained on struct only for parsing v1).
  - Keep `StackParameters`, `StackOutputs`, `Provides`, `Components`, `Operations`, `Lifecycle.Order`, `Meta`, `Status`, `Timestamp`.
- [x] Update `UpdateState` and `WriteState` (`state/write.go`):
  - Accept `componentOutputs` (solely this component's captured outputs) instead of cumulative `allOutputs`.
  - Recompute `StackOutputs` (`parameters.ExpandRequestedOutputs`) across **all** currently deployed components in `manifest.Lifecycle.Order` on every component update (fixing partial `-c` redeploy so `StackOutputs` immediately reflects updated upstream outputs!).
  - When a component is undeployed (`deploy.go:465-470`), clear its `CapturedOutputs` (and `RawOutputs`) in `state.Components[componentName]` alongside `eraseProvides`, and recompute `StackOutputs`.
  - Write `manifest.Version = 2` (and clear `manifest.CapturedOutputs = nil`).

### 1.2 Deterministic Upstream Output Replay Respecting `requires:` & `depends:`
- [x] Introduce a dedicated, well-tested output resolver in `state` / `parameters` (e.g. `ResolveComponentOutputs(state, order, targetComponent, targetKind, targetRequires, targetDepends, provides)` — see `FINDINGS.md §2.3`):
  - Determine upstream components `order[0 : targetIndex]` (or all `order` when evaluating stack-level `StackOutputs` / `ReadyConditions` / `*stack*` render / `undeploy`).
  - Build a deterministic ordered output sequence for unqualified lookup while populating all upstream `comp:name` qualified keys:
    1. **Base upstream order**: `order[0 .. targetIndex-1]` (skipping plain-name binding for outputs whose `ComponentKind != ""` matches `targetKind`, preserving existing same-kind isolation).
    2. **`requires:` affinity boost**: For each `req` in `util.Reverse(targetRequires)`, identify upstream providers in `order[0 .. targetIndex-1]` that provide `req` (from runtime `provides[req]` merged with static `componentManifest.Provides`, including `kubernetes` -> `kubectl` equivalence) and replay their outputs on top so `requires:`-matched upstream providers win over unrelated later components.
    3. **Explicit `depends:` boost**: For each `dep` in `util.Reverse(targetDepends)`, replay `dep`'s outputs last (`targetDepends[0]` highest priority), preserving full compatibility with `depends:`.
- [x] Fix `ParametersAndOutputsKV`, `OutputsKV`, and `ParametersAndOutputsKVWithDepends` (`parameters/eval.go:187-233`, `FINDINGS.md §2.1 #4`) so they never iterate an unordered `map[string]CapturedOutput` when writing unqualified `kv[output.Name]`.
- [x] Wire the v2 output resolver into every lifecycle consumer (`FINDINGS.md §2.2`):
  - [x] `lifecycle/deploy.go` (`Execute`: maintain live per-component outputs map initialized from `stateManifest.Components`, resolve per component during `NEXT_COMPONENT`, and resolve full-stack outputs for stack `ReadyConditions` & `StackOutputs`).
  - [x] `lifecycle/render.go` (`Render`: both with and without `hub.yaml.elaborate`).
  - [x] `lifecycle/invoke.go` (`Invoke`: pass `componentManifest.Requires` and `state.Provides`).
  - [x] `lifecycle/backup.go` (`BackupCreate`: pass `componentManifest.Requires` and `provides`).
  - [x] `state/explain.go` & `api/sync.go`: read `step.CapturedOutputs` directly when `state.Version >= 2` (no `DiffOutputs` needed!).
  - [x] Deprecate `--load-global-state` (`-g`) on `deploy`/`undeploy` as a no-op with a clear deprecation notice in v2 (since v2 always replays live component-scoped state).

### 1.3 State v1 -> v2 Converter & Fuzzy Output Pruning (`hubctl state migrate`)
- [x] Handle v1 states gracefully in `state.ParseState`:
  - Read-only commands (`explain`, `kubeconfig`, `state param ls`) can read v1 via in-memory conversion + `WARN: State file '...' is version 1; convert to version 2 with 'hubctl state migrate'`.
  - Mutating lifecycle commands (`deploy`, `undeploy`) refuse to clobber v1 silently unless `--migrate-state` is passed or the user runs `hubctl state migrate` first (clear actionable error message).
- [x] Implement `ConvertV1ToV2(v1 *StateManifest, elaborate *manifest.Manifest, componentManifests []manifest.Manifest, opts MigrateOptions) (*StateManifest, *MigrateReport, error)` (`FINDINGS.md §2.4`):
  - **Exact attribution**: Group outputs with `o.Component != ""` by owner `X`; prefer `state.Components[X].CapturedOutputs` when `X` exists and is not `undeployed`; prune outputs of `undeployed` or deleted/orphan components not in `state.Components` / `Lifecycle.Order`.
  - **Git outputs**: Attribute `hub.components.<X>.git.*` to `<X>`.
  - **Fuzzy attribution & pruning for legacy/unattributed/stale outputs**:
    1. When `hub.yaml.elaborate` is provided: match `o.Name` against declared `componentManifest.Outputs`, disambiguate multi-producer names via `RawOutputs` (`fromTfVar`) + `lifecycle.order` introduction point, and **prune** stale outputs removed from component manifests (and stale `StackOutputs` removed from stack manifest).
    2. When `hub.yaml.elaborate` is omitted (state-only mode): attribute `o.Component == ""` outputs using `ComponentOrigin`/`ComponentKind` -> `RawOutputs` key/snake-dot fuzzy match -> `<compName>.` prefix match -> chronological `lifecycle.order` diff; prune unattributable zombies (unless `--keep-unmatched`).
  - Recompute `StackOutputs` when `elaborate` is supplied; clear top-level `CapturedOutputs`; set `Version: 2`.
  - Return a structured `MigrateReport` listing kept outputs per component and every pruned output with its reason (`orphan-component`, `undeployed-component`, `not-in-manifest`, `duplicate-snapshot`, `unmatched`).
- [x] Expose under CLI: `hubctl state migrate [hub.yaml.elaborate] <hub.yaml.state>` (aliases `convert`, `upgrade`) with `--output / -o`, `--dry-run`, `--backup` (writes `.v1.bak` for local files), and `--keep-unmatched`.

---

## Phase 2 (Priority 2): Explicit State Editing & Parameter Pruning (`hubctl state`)

Goal: Allow operators to inspect, edit, set/clear, or drop stuck global & component parameters (and stale component entries) without breaking multi-user collaborative state merging (`FINDINGS.md §3`).

- [x] Create `cmd/hub/cmd/state.go` and `cmd/hub/state/edit.go` implementing the `hubctl state` command tree (all commands use `storage.Check` + `storage.EnsureNoLockFiles` + `storage.Read` / `storage.Write` so local files, `s3://`, `gs://`, `az://`, gzip, and KMS/password encryption work transparently):
  - [x] `hubctl state migrate [hub.yaml.elaborate] <state>` (from Phase 1.3).
  - [x] `hubctl state edit <state>`:
    - Decrypt & gunzip state to a secure `0600` temp YAML file, open in `$VISUAL` / `$EDITOR` (fallback `vi`), re-parse & validate (`Kind == "state"`, valid `Version`, valid component/parameter structures; re-open or abort cleanly on syntax error unless `--force`), and atomically write back if modified.
  - [x] `hubctl state param ls [-c <comp>] [-m <hub.yaml.elaborate> --obsolete] [--json|--yaml] <state>`:
    - List `stackParameters` (global and component-qualified); when `-m` is given, mark/filter parameters absent from `hub.yaml.elaborate` (excluding internal `hub.*` parameters) so operators can immediately spot stuck parameters!
  - [x] `hubctl state param rm <name-or-glob>... [-c <comp>] [--all-components] [--dry-run] <state>` (aliases: `unset`, `drop`, `delete`):
    - Drop matching parameters from `state.StackParameters` (matching global `Component == ""` by default, `name|comp` QNames, `-c <comp>` qualifier, or `--all-components` across both `stackParameters` and `components[*].parameters`).
  - [x] `hubctl state param set <key>=<value>... [-c <comp>] [--env <ENV>] <state>`:
    - Set or overwrite parameter values in `state.StackParameters`, including explicit empty string `key=""`.
  - [x] `hubctl state param prune -m <hub.yaml.elaborate> [--include-component-params] [--dry-run] <state>`:
    - Remove all `stackParameters` (except `hub.deploymentId`, `hub.stackName`, and other `hub.*` system keys) that are no longer declared in `hub.yaml.elaborate`, printing every removed parameter.
  - [x] `hubctl state component rm <comp>... [--dry-run] <state>`:
    - Remove retired/renamed component entries from `state.Components`, `state.Lifecycle.Order`, and `state.Provides`, and recompute `StackOutputs`.
- [x] Fix the `empty: allow` reset trap in `state/merge.go:148-152` (`FINDINGS.md §3.1`):
  - Track whether a parameter in `hub.yaml.elaborate` has `empty: allow` and an explicit `""` (or add `--prune-state-parameters` / `--reset-parameters <list>` opt-in flags on `deploy`) so clearing an optional parameter does not silently resurrect the old state value when explicitly requested.

---

## Phase 3 (Priority 3): Rename `hub` -> `hubctl` & `hub-extensions` -> `hubctl-extensions`

Goal: Complete the transition from `hub` / `hub-extensions` to `hubctl` / `hubctl-extensions` cleanly across code, build, packaging, wiki, and extensions (`FINDINGS.md §4`).

- [x] Move/rename entrypoint `cmd/hub` -> `cmd/hubctl` (and update `go.mod` module path to `github.com/arkadijs/hubctl` once confirmed alongside GitHub repo rename).
- [x] Update Cobra CLI definitions & user-facing strings (`cmd/hubctl/cmd/*.go`):
  - `RootCmd.Use = "hubctl"`, help examples (`hubctl elaborate`, `hubctl deploy`, `hubctl state ...`), error hints (`update hubctl`, `hubctl extensions install`).
  - Keep `version` output compatible.
- [x] Update `ext/install.go` & `ext/run.go` for `hubctl-extensions` (`FINDINGS.md §4.1-4.2`):
  - Point `extensionsGitRemote` to `https://github.com/arkadijs/hubctl-extensions.git` and fix `-b stable` bug (clone default branch `master` or configurable `--branch`).
  - Fix relative `exec.Cmd{Path: "post-install"}` / `"update"` bug in `ext/install.go:55,83` using `filepath.Join(dir, ...)`.
  - Look up `hubctl-<ext>` first then `hub-<ext>`; search `./.hubctl`, `./.hub`, `$HUBCTL_EXTENSIONS`, `$HUB_EXTENSIONS`, `~/.hubctl`, `~/.hub`, `/usr/local/share/{hubctl,hub}`, `/usr/share/{hubctl,hub}`, `$PATH` (defaulting new installs to `~/.hubctl` while honoring existing `~/.hub` if present).
- [x] Preserve full backward compatibility for nested invocations & existing environments:
  - `cmd/deploy.go`: export both `HUBCTL=<bin>` and `HUB=<bin>`, keeping `HUB_ELABORATE`, `HUB_STATE`, `HUB_AWS_REGION`, `HUB_COMPONENTS_BASEDIR`, `HUB_COMPONENT`, `HUB_RANDOM`.
  - `cmd/root.go` & `filecache/cache.go`: check `~/.hubctl-config.*` / `~/.hubctl-cache.yaml` first, falling back to `~/.hub-config.*` / `~/.hub-cache.yaml` if present; accept `HUBCTL_*` env vars with fallback to `HUB_*`.
- [x] Update `Makefile`, `Dockerfile`, `.goreleaser.yaml`, `.gitignore`, `.github/workflows/{go,release}.yaml`, and `README.md` for `hubctl` (fixing `.goreleaser.yaml:91` `system "false"` and `Makefile:34` `$ go get` bug at the same time).
- [x] Rename & modernize `../hubctl-extensions` & `../hubctl.wiki`:
  - Merge `epam/hub-extensions` `develop` + cherry-pick `2bd411f` onto `hubctl-integration` in `../hubctl-extensions`, removing obsolete `epam/hub-state` download from `post-install` (`FINDINGS.md §4.1`).
  - Update documentation in `../hubctl.wiki` (`State-reference.md` for v2 state & `hubctl state`, `CTL-reference.md`, `Lifecycle.md`, `Stack-Deploy.md`, etc.).

---

## Phase 4: Approved Upstream Integrations (`U1–U9`, `E2`) & Audited Bugfixes

Approved user decisions (2026-12-05): Adopt `U1–U9` + `U11`, `E1–E3` (including native `compA...compB` ranges), and `D1`; **skip `U10` (`go-git/v5`)**; use `componentDir` for hook execution (`U2`).

- [x] **`U1` — Pass parsed state on full `deploy`** (`lifecycle/deploy.go`): Preserve `hub.deploymentId`, `checkStateMatch`, `StackParameters`, and v2 component state across full redeployments.
- [x] **`U2` — Hook search paths, `componentDir` workdir & env vars** (`lifecycle/deploy.go`): Search `componentDir -> stackDir -> stackDir/bin -> .hubctl -> .hub -> extensions -> $PATH`, execute hooks with `Dir = componentDir`, export absolute `HUB_COMPONENT_DIR` & `HUB_BASE_DIR`, fail fast when a declared hook script is missing, and add `TestFindScript`.
- [x] **`U3` — Sprig & curly template encodings** (`lifecycle/template.go`, `go_template_functions.go`, `template_encodings.go`): Keep `formatSubdomain`, `unquote`, and `bcrypt` in Go templates, and add curly encodings (`base64`, `unbase64`, `bcrypt`, `json`, `yaml`, `parseURL`, `isSecure`, `insecure`, `hostname`, `port`, `scheme`, `first`) + unit tests.
- [x] **`U4` — Semver binary checks & `kubectl >= 1.28` fix** (`lifecycle/requirement.go`, `FINDINGS.md §5 #1`): Use `kubectl version --client --output=json`, parse versions with proper semver comparison, add `aws`/`az`/`terraform` checks, and add `requirement_test.go`.
- [x] **`U6` — `extensions install --repo --channel` & `SilenceUsage`** (`cmd/extensions.go`, `cmd/root.go`, `ext/install.go`): Support `--repo` / `--channel`, drop `"state"` from `knownExtensions`, set `RootCmd.SilenceUsage = true`, and fix `filepath.Join(dir, "post-install")`.
- [x] **`U7` — Ingress-free Kubernetes kubeconfig fallback & `HUB_KUBECONFIG`** (`kube/kubernetes.go`): Fallback `dns.domain` -> `$HUB_DOMAIN_NAME`/`$DOMAIN_NAME` -> `dns.name` -> `$HUB_STACK_NAME`/`$STACK_NAME`, honor `$HUB_KUBECONFIG`, and fix upstream's silent error bug on missing domain.
- [x] **`U8` — Azure ARM component probe & env-first Azure auth** (`lifecycle/probe.go`, `azure/auth.go`, `manifest/hub-well-known-parameters.yaml`): Add `probeArm` (`requires: [arm]`) + `probe_test.go`, propagate Azure well-known parameters, and use env auth when `AZURE_CLIENT_ID` is set with fallback to Azure CLI.
- [x] **`U9` — `$HUB_STACK_NAME` support without `petname`** (`lifecycle/deploy.go`): Resolve `hub.stackName` from `state` -> `$HUB_STACK_NAME` -> `util.PlainName(stackManifest.Meta.Name)`.
- [x] **`E2` — Native `compA...compB` component range expressions** (`cmd/deploy.go`, `lifecycle/deploy.go`): Support `compA...compB`, `...compB`, and `compA...` directly in `-c / --components` (expanding against `lifecycle.order`).
- [x] **Keep native `git` CLI (`skip U10`) & fix `git/pull.go:161`**: Fix `Dir: dir` on `git clone` when target directory does not exist yet while preserving `hubctl pull --reset`.
- [x] **Implement `explain --kv` and `explain --sh`** (`state/explain.go:187-195`, `FINDINGS.md §5 #2`): Output deterministic sorted `KEY=value` (`--kv`) and `export KEY='escaped_value'` (`--sh`) for stack/component parameters and outputs.
- [x] **Fix Ctrl-C / `SIGINT` interrupt state accounting** (`lifecycle/deploy.go:483-485, 537-545`, `FINDINGS.md §5 #3`): When `ctx.Err() != nil`, mark in-flight operation and interrupted component/stack status as `"interrupted"` (not `"success"`!) and flush state cleanly before exiting non-zero.
- [x] **Fix upstream provider selection in `prepareComponentRequires`** (`lifecycle/requirement.go:68`, `FINDINGS.md §5 #4`): Filter `provides[req]` to upstream components before falling back to stack/platform providers.
- [x] **Fix `probeMakefile` FD leak & error reporting** (`lifecycle/probe.go:109-125`, `FINDINGS.md §5 #5`): Add `defer makefile.Close()` and improve missing executable-bit warning in `probeScript`.
- [x] **Silence dead SuperHub / Datadog telemetry noise** (`Makefile:14-22`, `cmd/hubctl/metrics/`, `FINDINGS.md §5 #7`): Remove `Makefile` secret nag messages and disable outbound telemetry by default when keys are unset.
- [x] **Fix async state writer error path** (`state/write.go:55-68`, `FINDINGS.md §5 #6`): Warn on write error instead of raw `os.Exit(2)` inside the goroutine.

---

## Phase 5: Go Modernization & Comprehensive Test Expansion

- [x] **Toolchain & stdlib cleanup** (`FINDINGS.md §6`):
  - Bump `go.mod` to `go 1.26.0` and CI workflows (`actions/checkout@v4`, `actions/setup-go@v5`).
  - Replace all `io/ioutil` imports with `os` / `io`; replace `strings.Title`; replace `mitchellh/go-homedir` with `os.UserHomeDir()`.
- [x] **Safe `yaml.v2` -> `yaml.v3` evaluation & migration**:
  - Updated all YAML imports to `gopkg.in/yaml.v3` (`v3.0.1`), added `IsZero()` on `Metadata`, `Lifecycle`, `Timestamps`, and `ComponentMetadata` for `omitempty` parity, and verified round-trip tests for `manifest`, `elaborate`, `state` (v1 & v2).
- [x] **Dependency & Cloud SDK upgrades + `golangci-lint`**:
  - Upgraded `golang.org/x/crypto`, `golang.org/x/net`, `spf13/cobra`, `spf13/viper`, `stretchr/testify`, `google/uuid`, `logrusorgru/aurora/v4`, `Masterminds/sprig/v3`, `Masterminds/semver/v3`, `santhosh-tekuri/jsonschema/v6`, and `cel.dev/cel-go`.
  - Migrated cloud SDKs to `aws-sdk-go-v2`, modern Azure SDK (`azcore`, `azidentity`, `azblob`, `azkeys`, `armstorage`), and modern GCP SDK (`cloud.google.com/go/kms/apiv1/kmspb`, `storage`, `google.golang.org/api`) while keeping `crypto` AES-256-GCM + PBKDF2-SHA1 decryption 100% backward-compatible.
  - Added `.golangci.yml` (v2) + CI workflow check and resolved all lint findings (`0 issues` on default and `-tags api` builds).
- [x] **Core unit & integration test coverage** (`FINDINGS.md §7.2`):
  - `aws`, `azure`, `gcp`: `IsNotFound`, `IsSlowDown`, `arnRegion`, `splitPath`, `keySplit` unit tests.
  - `parameters`: `CelEval`, `FindValue` scoping, `ExpandParameters`, and output expansion tests.
  - `state` & CLI (`integration_test.go`, `cli_state_test.go`): v1/v2 parse/write, upstream replay with `requires:` & `depends:`, v1->v2 migration & fuzzy pruning, `hubctl state convert` / `param unset` / `elaborate` CLI tests, and `crypto` & `storage` round-trip tests.
- [ ] **Additional future test expansion (optional)**:
  - Expand `compose` (`fromStack` multi-level inheritance, `backup unbundle`) and `lifecycle` (`undeploy --guess`, `render`, `invoke`, `backup create`) hermetic integration tests.

---

## Phase 6: SaaS removal, musl build, audit & docs (2026-12-06)

- [x] Removed the `api/` SuperHub client (`-tags api`), `metrics/` usage reporting (Datadog / metrics service), `filecache/`, the `api`/`login`/`stack`/`instance`/... CLI commands, `util metrics`, the `--hub-environment/--hub-stack-instance/--hub-application/--hub-sync/--hub-sync-skip-parameters-and-oplog/--hub-save-stack-instance-outputs` flags, the `CmdContext` metering pipe, `make build-with-api` and the `DDKey` ldflags; dropped `golang-socketio` / `gorilla/websocket` via `go mod tidy`.
- [x] `make build-musl` (Docker, `golang:alpine`, static, `GOARCH`/`UPX` options); CI `musl` job (amd64 + arm64: build, static check, smoke test on Alpine and Debian); release job attaches `hubctl-linux-<arch>-musl[-upx]` + checksums.
- [x] Package audits with regression tests (see the audit session report).
- [x] Wiki synced with actual behavior; new wiki page `Upgrading-from-hub.md` (v1 -> v2 state migration, removed features, extension lookup, musl artifacts); typos and stale links fixed.
- [ ] Regenerate `CTL-reference.md` content from `hubctl doc <dir>` once command/flag changes settle.

## Phase 7: Second audit round (2026-12-06)
- [x] Image publishing (`Dockerfile`, `image.yaml`), cosign signing + SBOMs, extensions CI (`extensions.yaml`).
- [x] `fromStack` manifest-dir resolution; no `log.Fatal` in compose/parameters/initialize/manifest.
- [x] `--force` v1->v2 migration with backup + message; encrypted local state; `state validate`; `doctor`; extension contract check.
- [x] Property/fuzz tests; extensions renamed to `hubctl-*`.
- [x] Removed embedded well-known parameters file and enrichment code.
- [x] Extracted `skipComponent` into `lifecycle/select.go` (`SelectComponents`; `-c` is a union with `-o`/`-l`, `-c` inside the window is an error), table + property + CLI tests.
- [x] Converted remaining `log.Fatal`/`os.Exit` in lifecycle/state/git/kube/ext/cmd to error bubble-up; `--cache` removed completely.

## Phase 8: Docs consolidation (2026-12-06)
- [x] Upgrade guide: "What changed at a glance", v2 reader compatibility (verified against upstream code), S3 key section, `--cache` history, `yq` v4 requirement, `Docker-image` wiki page, stale image/URL references.
- [ ] Wiki: add the exact `-c` + `-o/-l` error message to the upgrade guide once the lifecycle change lands.
- [x] S3 key normalization: normalized keys, legacy-key read fallback with warning, migrate on write (write normalized, delete legacy, warn) (`aws/s3_key_test.go`).

## Phase 9: Audit fixes, images, naming (2026-12-06/07)
- [x] `state migrate --backup` never overwrites an existing `.v1.bak` (`state/migrate_backup_test.go`).
- [x] Schema: parameter `description` allowed, unused output `lifecycle` dropped, `$id` renamed; `etcd` dropped from requirements; leftover "Hub CLI" wording fixed; `gcs` requirement checked with `gcloud` (gsutil dropped).
- [x] `hubctl extensions install --channel <commit>` (`ext/install_test.go`); image pins `hubctl-extensions` by commit; `make bump-extensions`.
- [x] Extensions: Bubble DNS removed (user-provided domain, local stack-name generator `dns/new-name`), terraform prefix sanitiser (`sed -E`), state buckets `<account>.hubctl` / `hubctl-<project>` with fallback to the legacy `superhub` buckets, `gcloud storage`, `HUBCTL_TOOLBOX_IMAGE`, default toolbox `ghcr.io/arkadijs/hubctl-toolbox`; `examples/` (SuperHub API demos) removed from hubctl.
- [x] `hubctl-toolbox` image: `toolbox` stage, native per-arch CI build with digest merge, SBOM + provenance, explicit OCI labels; Tests also triggers on Dockerfile changes.
- [ ] v2.1.0: bump the extensions pin, switch the toolbox default tag to `:latest` (extensions + wiki), release notes (point at the wiki Upgrading page), verify cosign signatures and pull-and-run both images.
- [ ] Unverified: `extensions.include` in `hub.yaml`; gzip restore-params in `elaborate`; `--reset-parameters` help; Windows (not in CI); `TOOLBOX_*` env vars still lack the `HUBCTL_` prefix (rename with a fallback in a breaking release).
- [ ] Optional: `type=semver,pattern={{major}}` image tag; Dependabot/renovate for the tool-version ARGs; scheduled workflow that opens a PR running `make bump-extensions`.
