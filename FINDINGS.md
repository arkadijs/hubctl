# `hubctl` Technical Findings & Codebase Audit

Recorded: 2026-12-05. Baseline commit: `hubctl` (`arkadijs/hub`) `25bf1f2` (`master`), `hubctl-extensions` (`arkadijs/hub-extensions`, cloned at `../hubctl-extensions`) `9544dcf` (`master`), `hubctl.wiki` (`agilestacks/hub.wiki`) cloned at `../hubctl.wiki`.

---

## 1. Architecture & Execution Flow Overview

`hub` (renaming to `hubctl`) separates stack lifecycle into two distinct stages:

1. **Composition (`elaborate` — `cmd/hub/compose/elaborate.go`)**:
   - Reads a stack manifest (`hub.yaml`, supporting recursive `meta.fromStack` parent stacks), parameter overlays (`params.yaml`, `params-$ENV.yaml`, `-e` overrides), optional platform state (`-s`), and each referenced component's `hub-component.yaml`.
   - Flattens nested parameter trees into dot-notation (`manifest.FlattenParameters`, `cmd/hub/manifest/flatten.go`), (enrichment against well-known parameters was removed), computes `lifecycle.order` (explicit or topological sort over `components[].depends` via `manifest.GenerateLifecycleOrder`, `cmd/hub/manifest/parse.go`), wires `requires`/`provides` (`connectRequires`, `elaborate.go:857-933`), and writes a multi-document YAML `hub.yaml.elaborate` (document 0 = stack manifest; documents `1..N` = component manifests).
   - Note: for `kind: application`, `transformApplicationIntoComponent` (`elaborate.go:528-595`) synthesizes a single-component stack.

2. **Execution (`deploy` / `undeploy` / `invoke` / `render` / `backup` — `cmd/hub/lifecycle/`)**:
   - Parses `hub.yaml.elaborate`, verifies `requires:` tools/clouds (`requirement.go`), loads existing `hub.yaml.state` via `storage.Read` (transparently gunzipping and decrypting AES-256-GCM if `kind: encrypted`), locks stack parameters (`parameters.LockParameters`, prompting TTY or reading `fromEnv` for `kind: user`), and merges state parameters/provides (`state.MergeParsedStateParametersAndProvides`).
   - Iterates `order` (reversed on `undeploy`), skipping components filtered out by `-c/--components`, `-o/--offset`, or `-l/--limit`.
   - For each active component:
     1. Expands component parameters (`parameters.ExpandParameters`, `eval.go:255-327`) using locked stack parameters + available `CapturedOutputs`.
     2. Evaluates `lifecycle.requires.optional` parameter gates (`calculateOptionalFalseParameters`, `requirement.go:449-476`) and component `requires:` (`prepareComponentRequires`, `requirement.go:39-83` — e.g. `kube.SetupKubernetes`).
     3. Renders component templates (`template.go` — `curly` `${...}`, `mustache` `{{...}}`, or `go` templates with Sprig).
     4. Probes and executes the component driver (`probe.go:29-69` in precedence order: `Makefile` target -> `<verb>{,.sh}` / `bin/<verb>{,.sh}` / `_<verb>{,.sh}` -> `hub-component-helm-<verb>` -> `hub-component-kustomize-<verb>` -> `skaffold` -> `hub-component-terraform <verb>`).
     5. Captures `Outputs:` blocks and `HUB_RANDOM` one-time-pad `secrets=` blocks from stdout (`outputs.go:32-68`), `file://` output references, optional `hub.components.<comp>.git.*` outputs (`outputs.go:272-287`), and dynamic `provides` (`provides.go`).
     6. Updates `StateManifest` via background throttled writer (`state/write.go:30-106`, settling at 2s + explicit `"sync"`).

---

## 2. Priority 1 Deep Dive: Output Pooling Bug in v1 State & v2 Design

### 2.1 Exact Root Cause in Code (`state/` & `lifecycle/`)

1. **Cumulative Global Pool Stored in Every `StateStep`**:
   - In `lifecycle/deploy.go:184`, `allOutputs := make(parameters.CapturedOutputs)` is a single mutable map across the entire loop (`L261-520`).
   - Each deployed component merges its outputs into `allOutputs` (`deploy.go:441, 452, 462`).
   - `state.UpdateState` (`state/write.go:121`) writes:
     ```go
     componentState.CapturedOutputs = parameters.CapturedOutputsToList(outputs)
     ```
     where `outputs` is `allOutputs`! Thus `state.Components[C_i].CapturedOutputs` does **not** hold `C_i`'s outputs — it holds a **point-in-time snapshot of the cumulative pool `C_0 .. C_i`** as of when `C_i` last ran.
   - Top-level `manifest.CapturedOutputs` (`state/write.go:127-129`) is only written when `final == true` (`componentIndex == len(order)-1 || (len(request.Components) > 0 && request.LoadFinalState)`).

2. **Why Individual Component Redeploy (`-c`) Breaks Downstream Propagation**:
   - Suppose `lifecycle.order` is `[vpc, rds, eks, ingress, app]`. Initial full deploy succeeds; every component's `CapturedOutputs` contains snapshots up to its index.
   - Now the user redeploys `rds` individually: `hub deploy hub.yaml.elaborate -s hub.yaml.state -c rds`.
   - `chooseStateOutputsToMerge` (`state/merge.go:77-108`) walks backward from `rds` (`found - 1`) to `vpc`, loads `vpc.CapturedOutputs`, runs `rds`, merges `rds`'s new outputs (say new `database.endpoint`), and writes `state.Components["rds"].CapturedOutputs`.
   - **However**, `state.Components["eks"].CapturedOutputs` and `state.Components["ingress"].CapturedOutputs` **still hold their old cumulative snapshots** containing `rds`'s **old** `database.endpoint`!
   - When the user subsequently redeploys `app` (`hub deploy ... -c app`), `chooseStateOutputsToMerge` walks backward from `app` (`found - 1`) and finds `ingress` (`len(st.CapturedOutputs) > 0`), loading `ingress.CapturedOutputs` — which feeds **stale `rds` outputs** to `app`!
   - Worse still: why did users resort to declaring synthetic `depends: [rds]` on `app`? Because `mergeStateOutputsFromDependencies` (`state/merge.go:184-237`) loops over `component.Depends` and overlays `state.Components["rds"].CapturedOutputs` on top. **Even that hack is flawed**: `rds.CapturedOutputs` is itself a cumulative snapshot containing `vpc` outputs from when `rds` ran! If `vpc` had been redeployed more recently than `rds`, `depends: [rds]` overwrites `vpc`'s newer outputs with stale `vpc` outputs cached inside `rds.CapturedOutputs`!

3. **Broken `--load-global-state` (`-g`) Flag (`deploy.go:281, 488`)**:
   - `cmd/deploy.go:170-171` documents `-g, --load-global-state`: *"Load global (final) state instead of the specific component (applies to -c, -o)"*, and `state/merge.go:127` prints `(try --load-global-state / -g)`.
   - Yet `request.LoadFinalState` is **never passed** to `state.MergeParsedStateOutputs` (`deploy.go:281`)! Instead, `deploy.go:488` uses `request.LoadFinalState` to set `final = true` in `state.UpdateState`, which **overwrites** top-level `manifest.CapturedOutputs` with `C_k`'s partial cumulative snapshot — **erasing** downstream components `C_{k+1}..C_n` from `manifest.CapturedOutputs`!

4. **Non-Deterministic Go Map Iteration in Output Lookup (`parameters/eval.go:187-233`)**:
   - `type CapturedOutputs map[string]CapturedOutput` is keyed by `QName` (`component:name`).
   - `OutputsKV` (`L187-194`), `ParametersAndOutputsKV` (`L196-212`), and `ParametersAndOutputsKVWithDepends` (`L214-233`) iterate `for _, output := range outputs` (randomized Go map iteration order!) and write `kv[output.Name] = output.Value`.
   - Whenever two upstream components emit the same plain output name (e.g., two databases emitting `db.host` or two ingress controllers emitting `ingress.ip`) and `depends:` does not list one, the value bound to `${db.host}`, Mustache `{{db_host}}`, Go template `.db.host`, or CEL is **non-deterministic from run to run**.

5. **Fragile `DiffOutputs` Heuristic in `explain` & `api/sync`**:
   - Because v1 stored cumulative pools per component, `state/explain.go:258-312` (`printDiffOutputs`, `DiffOutputs`) and `api/sync.go:138-145` had to diff `C_i.CapturedOutputs` against `C_{i-1}.CapturedOutputs` in `lifecycle.order` just to display a component's own outputs. After out-of-order `-c` redeployments, `C_{i-1}` has newer outputs that `C_i`'s snapshot lacks (or `C_i` has stale `C_{i-1}` values), causing `explain` to misattribute upstream outputs to downstream components.

### 2.2 Consumers of `StateManifest` and `CapturedOutputs` Across the Codebase

Every call site that reads or writes `StateManifest` / `CapturedOutputs` has been audited:

| Package / File | Function & Lines | Current v1 Behavior | Required v2 Behavior |
|---|---|---|---|
| `state/types.go` | `StateStep` (`L40-50`), `StateManifest` (`L69-83`) | `Version: 1`; both `StateManifest.CapturedOutputs` and cumulative `StateStep.CapturedOutputs` exist | `Version: 2`; `StateManifest.CapturedOutputs` omitted (`yaml:"capturedOutputs,omitempty"` nil in v2); `StateStep.CapturedOutputs` holds **only** that component's own outputs |
| `state/parse.go` | `ParseState` (`L32-56`) | Rejects `state.Version != 1` | Accept `Version == 2` natively; for `Version == 1`, either auto-normalize in-memory for read-only commands (`explain`, `kubeconfig`) with a warning or direct user to `hubctl state migrate` on mutating commands |
| `state/write.go` | `UpdateState` (`L108-136`), `WriteState` (`L297-316`) | Writes `allOutputs` into `componentState.CapturedOutputs`; sets `Version = 1`; expands `StackOutputs` from `allOutputs` | Write **only** `componentOutputs` into `componentState.CapturedOutputs`; replay all deployed components in `lifecycle.order` to recompute `StackOutputs` on **every** component update (even single `-c` redeploy!); write `Version = 2` with `manifest.CapturedOutputs = nil` |
| `state/merge.go` | `MergeParsedStateOutputs` (`L52-133`), `mergeStateOutputsFromDependencies` (`L184-237`) | Walks backward for one cumulative snapshot + overlays `depends` cumulative snapshots | Replay upstream components `order[0..idx-1]` from `state.Components[u].CapturedOutputs` in deterministic priority order: `lifecycle.order` -> `requires:` providers -> `depends:` |
| `lifecycle/deploy.go` | `Execute` (`L184-193`, `L277-285`, `L424-465`, `L487-496`, `L523-552`) | Accumulates mutable `allOutputs`; resets `allOutputs` on `-c` | Maintain per-component output map `componentOutputsMap[comp]` seeded from `stateManifest.Components`; build deterministic ordered upstream slice/resolver per component; pass full stack replayed outputs to stack-level `ReadyConditions` & `StackOutputs` |
| `lifecycle/render.go` | `Render` (`L70-118`) | Calls `MergeState` (with manifest) or reads `st.CapturedOutputs` / `step.CapturedOutputs` (without manifest) | With manifest: use upstream replay for `componentName` (or all components in `st.Lifecycle.Order` for `*stack*`). Without manifest: replay `st.Lifecycle.Order` up to `componentName` (or all for `*stack*`) |
| `lifecycle/invoke.go` | `Invoke` (`L60-83`) | Calls `MergeState` + `ExpandParameters` | Use new v2 upstream replay (passing `componentManifest.Requires` & `state.Provides`) |
| `lifecycle/backup.go` | `BackupCreate` (`L159-183`) | Calls `MergeParsedState` + `ExpandParameters` | Use new v2 upstream replay (passing `componentManifest.Requires` & `provides`) |
| `compose/elaborate.go` | `findKubernetesProvider` (`L389-429`), `setValuesFromState` (`L431-492`) | Reads `st.StackOutputs`, `st.Components[provider].CapturedOutputs`, `st.StackParameters` | Works seamlessly with v2 (in fact cleaner because `st.Components[provider].CapturedOutputs` now contains *only* `provider`'s own outputs!) |
| `kube/kubeconfig.go` | `Kubeconfig` (`L25-46`) | Reads `providerState.CapturedOutputs` and `state.StackParameters` | Works directly with v2; also enhance `findState` (`L28-33` TODO) to check `state.Provides["kubernetes"]`! |
| `state/explain.go` | `Explain` (`L89-205`, `L258-312`) | Uses `DiffOutputs(step.CapturedOutputs, prevOutputs)` | In v2, `step.CapturedOutputs` **are** the component's exact outputs — print/serialize directly without `DiffOutputs`! (Keep `DiffOutputs` fallback only if explaining unmigrated v1 state.) |
| `api/sync.go` | `transformComponentsToApi` (`L136-172`), `appendKubernetesOutputs` (`L208-231`) | Uses `state.DiffOutputs` | In v2, use `component.CapturedOutputs` directly without `DiffOutputs`. |

### 2.3 `requires:`-Aware Upstream Output Replay Semantics

In Hub stacks, capability wiring uses `provides: [cap]` on producer components and `requires: [cap]` on consumer components (recorded at runtime in `state.Provides[cap] = []string{comp1, comp2, ...}` and statically in `componentManifest.Provides`).

**Concrete ambiguity scenario solved by `requires:` priority**:
- Suppose `lifecycle.order` is `[vpc, postgres, mysql, backend]` where:
  - `postgres` (`provides: [postgresql]`) emits `db.host`, `db.port`.
  - `mysql` (`provides: [mysql]`) runs *after* `postgres` and also emits `db.host`, `db.port`.
  - `backend` declares `requires: [postgresql]` (and **no** `depends:`).
- Under naive `lifecycle.order` replay (`vpc -> postgres -> mysql`), `mysql` overwrites unqualified `db.host` because `mysql` comes later in `lifecycle.order`.
- With **`requires:`-aware upstream replay** for target component `C` (at `order` index `idx`):
  1. Collect upstream deployed/active components `U = [c for c in order[0:idx] if hasOutputs(c)]`.
  2. Partition/order `U` for unqualified output binding (while **always** populating qualified `comp:outName` for all `c in U`, and applying same-`ComponentKind` hiding for unqualified names unless explicitly referenced in `depends:`):
     - **Tier 1 (Base upstream)**: All `c in U` in `lifecycle.order` (`0 .. idx-1`).
     - **Tier 2 (`requires:` providers)**: For each `req` in `C.Requires`, resolve upstream providers `P(req) = [c for c in U if c in provides[req] or req in manifest(c).Provides]` (preserving `lifecycle.order` within `P(req)`). Replay outputs of `P(req)` **after** Tier 1 so `requires:`-matched providers override unrelated upstream components! (If `C.Requires` lists multiple capabilities `[req1, req2]`, replay in reverse `req` list order or declaration order — reverse `util.Reverse(C.Requires)` makes `C.Requires[0]` highest priority, matching `depends[0]` convention!)
     - **Tier 3 (`depends:` explicit overrides)**: Replay `util.Reverse(C.Depends)` (filtered to `U` or explicit dependencies) last so `C.Depends[0]` has highest unqualified output priority, preserving 100% backward compatibility with `FindValue` (`eval.go:241-247`) and `ParametersAndOutputsKVWithDepends` (`eval.go:225-231`).
  3. **Deterministic slice representation**: Replace unordered `for _, o := range outputs` map iteration in `ParametersAndOutputsKV*` / `OutputsKV` with an ordered `[]CapturedOutput` (or deterministic resolver struct) so unqualified `kv[o.Name]` is 100% reproducible across Go runs.

### 2.4 State v1 -> v2 Converter & Fuzzy Output Pruning (`hubctl state migrate`)

When converting existing production `v1` state files to `v2`, `state.Components[comp].CapturedOutputs` and `state.CapturedOutputs` contain years of accumulated state artifacts. Four distinct classes of clutter occur in real-world v1 states:

1. **Cross-component cumulative copies (`o.Component != "" && o.Component != comp`)**:
   - In v1, `comp` copied upstream `o.Component == X` entries into `state.Components[comp].CapturedOutputs`.
   - **Exact rule**: An output with `o.Component == X` can only belong to component `X`. Furthermore, if `X` is in `state.Components`, `state.Components[X]`'s own `Timestamp` vs other snapshots tells us whether `X` was redeployed more recently, OR if `state.Components[X].Status == "undeployed"` (meaning `X` was torn down, so lingering `o.Component == X` copies inside downstream snapshots are ghosts and **must be pruned**). If `X` is not in `state.Components` (nor `state.Lifecycle.Order`), `X` is a removed/orphan component -> **prune** (with summary log).
2. **Implicit Git outputs (`hub.components.<X>.git.*`)**:
   - Always belong to `<X>`; prune if `<X>` no longer exists or is undeployed (or optionally strip stale git metadata on request).
3. **Unattributed legacy outputs (`o.Component == ""`)**:
   - Can appear in older v1 states, synthetic platform/kubernetes outputs, or hand-crafted states.
   - **Fuzzy attribution & pruning pipeline**:
     - **Pass A (Elaborate manifest match, when `[hub.yaml.elaborate]` is supplied)**: Match `o.Name` against each component manifest's declared `outputs[].name`. If unique, assign to that component; if multiple components declare `o.Name`, disambiguate using `RawOutputs` (`fromTfVar`) and `lifecycle.order` first-introduction diff. Also **prune** outputs on component `X` that are no longer declared in `X`'s `hub-component.yaml`!
     - **Pass B (State-only heuristics, when no elaborate manifest is supplied)**:
       1. Match `ComponentOrigin` / `ComponentKind` against `state.Components[X].Meta.{Origin,Kind}`.
       2. Match `o.Name` against `state.Components[X].RawOutputs` keys (exact or normalized snake_case <-> dot.case, e.g. `db_host` <-> `db.host`).
       3. Match prefix `<compName>.` or `<metaKind>.` against `o.Name`.
       4. Chronological `lifecycle.order` diff: walk `state.Lifecycle.Order` (`C_0 .. C_n`) and attribute `(Name, Value)` to the earliest active component `C_k` where that `Name` (or updated `Value` with newer `C_k.Timestamp`) appeared.
       5. Any unattributable orphan output that matches no active component is pruned (reported clearly in converter output; `--keep-unmatched` / `--dry-run` flags available for safety).

---

## 3. Priority 2 Deep Dive: "Stuck" Global / Stack Parameters in State

### 3.1 Exact Mechanism of Spurious Inputs (`state/merge.go` & `compose/elaborate.go`)

1. **`state/merge.go:141-176` (`mergeStateParameter`)**:
   - During `deploy`, `stackParameters` is locked from `hub.yaml.elaborate`. Then `mergeStateParameters(stackParameters, state.StackParameters)` runs:
     - **Lines 172-175 (`!exists`)**:
       ```go
       } else {
           // TODO review: should we really merge stack-level parameters from state?
           parameters[qName] = add
       }
       ```
       If a global parameter (e.g. `dns.zoneId` or `app.legacyFeature`, `Component: ""`) or component-qualified stack parameter (`foo|comp`) was **removed** from `hub.yaml` / `params.yaml`, it is absent from `hub.yaml.elaborate`. `mergeStateParameter` injects it from `state.StackParameters` into `stackParameters`, and `state.UpdateState` (`write.go:130`) writes `stackParameters` back into `state.StackParameters`!
       **Consequence**: If any `hub-component.yaml` still declares a `tech` parameter with that name (e.g. `default: new_default` or `empty: allow`), `ExpandParameters` (`eval.go:271`) calls `FindValue`, finds the resurrected global parameter in `stackParameters`, and overrides the component's default/empty value indefinitely.
     - **Lines 148-152 (`exists && util.Empty(current.Value)`)**:
       Because `util.Empty("") == true` (`util/util.go:411-419`), even if an operator explicitly sets `value: ""` (with `empty: allow`) in `params.yaml` to clear a previously non-empty parameter, `mergeStateParameter` treats `""` as empty and **overwrites it back with the old value from state** (`WARN: Parameter '...' empty value is replaced by value '...' from state`)!
2. **`compose/elaborate.go:436-443` (`setValuesFromState`)**:
   - When `--state-stack-parameters` is passed to `elaborate`, all global `st.StackParameters` (`parameter.Component == ""`) are also copied into empty parameters at elaborate time.
3. **Why State Parameter Persistence Cannot Simply Be Deleted**:
   - Multi-person / partial-manifest workflows rely on `state.StackParameters` acting as shared memory across partial deployments (`-e VAR=val`, developer-specific overlays, `-c comp`).
   - Because `hub.yaml.state` is gzip-compressed and often KMS/password-encrypted (and mirrored on `s3://`/`gs://`/`az://`), operators currently have **no safe tool** to inspect obsolete parameters, unset/drop a stuck parameter, force-set `""`, or prune parameters against `hub.yaml.elaborate`.

---

## 4. Priority 3 Deep Dive: Renaming `hub` -> `hubctl` and `hub-extensions` -> `hubctl-extensions`

### 4.1 Findings from `../hubctl-extensions` (`9544dcf`)

Inspecting `hubctl-extensions` (formerly `hub-extensions`) revealed crucial prior work and two hidden landmines:
- **Extension scripts already expect `hubctl` as primary binary name**:
  - `hub-show:16-25`, `hub-stack-backup-create:15-24`, `hub-stack-deploy`, `hub-stack-elaborate`, `hub-stack-init`, `profiles/local/{deploy,undeploy}` execute:
    ```sh
    hubctl="$(which hubctl 2>/dev/null || true)"
    if test -z "$hubctl"; then
      color warn "CLI name 'hub' is deprecated. It will be renamed to 'hubctl' in future releases"
      hubctl="$(which hub 2>/dev/null || true)"
    fi
    ```
  - `hub-kubeconfig`, `hub-stack-explain`, `README.md`, and `post-install` already refer to `hubctl`!
- **Landmine 1 — Legacy `epam/hub-state` download in `post-install:21-30`**:
  - `hubctl-extensions/post-install` curls `https://api.github.com/repos/epam/hub-state/releases/latest` to download a standalone `./hub-state` binary into `~/.hub/`. With `hubctl state` becoming a built-in Cobra subcommand of `hubctl` (supporting state v2 + parameter editing), `post-install` must stop downloading the obsolete `epam/hub-state` binary.
- **Landmine 2 — Broken `hubctl extensions install` & `update` in `cmd/hub/ext/install.go`**:
  - `install.go:20` points to `https://github.com/arkadijs/hub-extensions.git` (must update to `https://github.com/arkadijs/hubctl-extensions.git`).
  - `install.go:38` runs `git clone -b stable ...`, but the forked extensions repo has **no `stable` branch** (`master` is HEAD), so `extensions install` fails out of the box!
  - `install.go:55` and `install.go:83` construct `exec.Cmd{Path: "post-install", Dir: dir}` and `exec.Cmd{Path: "update", Dir: dir}` with a bare filename instead of `filepath.Join(dir, "post-install")`, failing on modern Go (`exec.ErrDot` / missing `./`).
- **Extension script filenames, directories, and env vars**:
  - Currently ~35 extension entrypoints in `hubctl-extensions` are named `hub-*` (`hub-component-terraform`, `hub-component-helm-deploy`, `hub-stack-deploy`, `hub-show`, `hub-configure`, etc.). When renaming to `hubctl-extensions`, scripts can be renamed to `hubctl-*` (or symlinked `hub-* -> hubctl-*`) while `hubctl`'s `ext/run.go` searches `hubctl-<what>` first and falls back to `hub-<what>`.
  - Default install path `~/.hub` / `~/.hubctl`, per-stack workdir `./.hub/` (`.hub/*.state`, `.hub/*.elaborate`, `.hub/env/*.env`), and `HUB_*` environment variables (`HUB`, `HUBCTL`, `HUB_STATE`, `HUB_ELABORATE`, `HUB_EXTENSIONS`, `HUB_COMPONENTS_BASEDIR`, `HUB_DOMAIN_NAME`, `HUB_CRYPTO_*`, `HUB_RANDOM`, `HUB_COMPONENT`).
- **How `hubctl-extensions` reads state**:
  - Almost all extensions (`hub-show:113`, `inventory-configmap/apply:76`, `azure/configure:107`) read state through **`hubctl explain "$HUB_STATE" --json`** rather than parsing raw `hub.yaml.state` (which is gzipped/encrypted anyway)!
  - `hub-show:182-195` expects `hubctl explain --json` to return `.stackParameters`, `.stackOutputs`, and `.components.<name>.{status, timestamp, parameters, outputs}`. Our v2 `Explain` preserves this **exact** JSON schema while making `.components.<name>.outputs` accurate!

### 4.2 Compatibility Rules for the `hubctl` & `hubctl-extensions` Rename

To make the rename clean across both repos without breaking existing stacks:
1. **Binary & CLI**: Build `hubctl` (`cmd/hubctl`, `RootCmd.Use = "hubctl"`). Update `ext/install.go` remote to `https://github.com/arkadijs/hubctl-extensions.git` (default branch `master`, fixing `filepath.Join(dir, "post-install")`).
2. **Extension runner (`cmd/hubctl/ext/run.go`)**: Search for `hubctl-<what>` **first**, then fall back to `hub-<what>` across `./.hubctl`, `./.hub`, `$HUBCTL_EXTENSIONS`, `$HUB_EXTENSIONS`, `~/.hubctl`, `~/.hub`, `/usr/local/share/{hubctl,hub}`, `/usr/share/{hubctl,hub}`, and `$PATH`.
3. **`hubctl-extensions` repository**: Rename `hub-*` entrypoints to `hubctl-*` (keeping compatibility symlinks if external hooks call `hub-*` directly), update internal self-references/docs/Bats tests to `hubctl` and `hubctl-extensions`, and remove the dead `epam/hub-state` download from `post-install`.
4. **Nested CLI env vars (`cmd/deploy.go:57-71`)**: Export **both** `HUBCTL=<executable>` and `HUB=<executable>`, while keeping `HUB_ELABORATE`, `HUB_STATE`, `HUB_AWS_REGION`, `HUB_COMPONENTS_BASEDIR`, `HUB_COMPONENT`, `HUB_RANDOM`.
5. **Config & Cache files (`cmd/root.go:95-123`)**: Check `~/.hubctl-config.{yaml,json}` then fallback to `~/.hub-config.{yaml,json}`; check `~/.hubctl-cache.yaml` then fallback to `~/.hub-cache.yaml`. Support `HUBCTL_*` env overrides alongside `HUB_*`.

---

## 5. Additional Bugs & Usability Annoyances Found in Audit

1. **Lexicographical Semver Bug (`cmd/hub/lifecycle/requirement.go:284-286`)**:
   - `checkRequiresBinVersion` compares `if ver < minVer` as raw Go strings (`"3.10.0" < "3.5.1"` is `true`! `"1.6" > "1.10"` is `true` — even noted by a `// TODO` on line 284!). On any modern machine with Helm >= 3.10 or Kubernetes >= 1.100/etc., `hubctl` emits false version warnings. Fix using `Masterminds/semver` (already in `go.mod` or `golang.org/x/mod/semver`).
2. **Unimplemented `--kv` and `--sh` Formats in `explain` (`cmd/hub/cmd/explain.go:79-82`, `cmd/hub/state/explain.go:192-195`)**:
   - Flags `--kv` and `--sh` are advertised in `explain --help` but immediately `log.Fatalf("`%s` output format is not implemented", format)`. Implementing both (with safe POSIX shell escaping for `--sh`) fixes a sharp CLI paper-cut.
3. **Ctrl-C / Interrupt Marks Interrupted Operations as `"success"` (`cmd/hub/lifecycle/deploy.go:483-485, 537-545`)**:
   - When `ctx.Err() != nil` breaks out of `NEXT_COMPONENT` (`L483`), execution falls through to `L539-541`, which marks the operation `"success"` in `stateManifest.Operations` instead of `"interrupted"` / `"canceled"` and leaves in-flight component status misleading!
4. **Provider Selection Ignores Upstream Boundary (`cmd/hub/lifecycle/requirement.go:68`)**:
   - `provider := by[len(by)-1]` selects from `provides[req]`, which after `mergeStateProvides` (`merge.go:239`) can include providers positioned *after* the current component in `lifecycle.order`. Should prefer upstream providers of the current component first.
5. **File Descriptor Leak in `probeMakefile` (`cmd/hub/lifecycle/probe.go:109-116`) & Broken `Makefile:34` Target**:
   - `probeMakefile` opens `Makefile` without `defer makefile.Close()`.
   - `Makefile:34` has literal `$ go get -u ...` syntax error and outdated pre-modules `go get` commands (`Makefile:34, 37`).
6. **Abrupt `os.Exit(2)` Inside Async State Writer Goroutine (`cmd/hub/state/write.go:65`) & `log.Fatalf` Overuse**:
   - `writer()` calls `os.Exit(2)` directly from a background goroutine, skipping deferred cleanup; library packages (`state`, `manifest`, `compose`, `lifecycle`) call `log.Fatalf` / `os.Exit` directly instead of returning `error`, making in-process testing harder unless refactored or tested via CLI/sub-process + targeted error-returning APIs.
7. **(Resolved 2026-12-06: `api/`, `metrics/`, `filecache/`, API commands and `--hub-*` flags removed entirely.) Dead SuperHub / Datadog Telemetry Noise (`Makefile:14-22`, `cmd/hub/metrics/`, `cmd/hub/cmd/root.go:41`)**:
   - Every `make` prints warnings about `METRICS_API_SECRET` and `DD_CLIENT_API_KEY` (`superhub.io` is defunct). Metrics reporting should default to disabled / opt-in only, and `Makefile` noise should be removed.
8. **Template Substitution Whitespace Trimming (`cmd/hub/lifecycle/template.go:367`)**:
   - Curly template substitution runs `strings.TrimSpace` on every value, which can silently mangle multiline certificates/keys if not careful (worth auditing with regression tests).

---

## 6. Go Modernization & Dependency Audit

Current environment: **Go `1.25.14` (`linux/arm64`)** installed locally; `go.mod` specifies `go 1.21` with dependencies mostly pinned to mid-2022 versions.

| Area | Current State | Modernization Plan & Caveats |
|---|---|---|
| **Go Toolchain & CI** | `go 1.21` in `go.mod` & `.github/workflows/*.yaml`; `actions/checkout@v3`, `actions/setup-go@v3` | Bump `go.mod` to `go 1.24` (or `1.25`); update GitHub Actions to `@v4`/`@v5`, update `cmd/hubctl` build/test paths, and update `.goreleaser.yaml` (v2 syntax if upgrading goreleaser, fix `brews.test` line 91 `system "false"` bug!). |
| **Deprecated Stdlib** | `io/ioutil` in ~15 files; `strings.Title` in `deploy.go:558`, `backup.go:139`, `util.go:577` | Replace `ioutil.ReadFile`/`WriteFile`/`ReadAll` with `os.*` / `io.ReadAll`; replace `strings.Title` with `cases.Title` or small ASCII title helper. |
| **YAML Library** | `gopkg.in/yaml.v2 v2.4.0` (`yaml.v3 v3.0.1` already indirect) | **Trap warning**: `yaml.v2` unmarshals untyped maps into `map[interface{}]interface{}` whereas `yaml.v3` unmarshals into `map[string]interface{}` (and changes 2-space vs 4-space sequence indentation and `omitempty` behavior on non-pointer `time.Time` / `Timestamps` structs!). Migrate carefully with golden round-trip tests on `manifest`, `elaborate`, `state` v1 & v2, and `kubeconfig`. |
| **Crypto (`cmd/hub/crypto/`)** | `golang.org/x/crypto` (May 2022), PBKDF2-SHA1 (`4096` iters) + AES-256-GCM | Bump `golang.org/x/crypto` to latest (fixes CVEs). **Backward-compatibility invariant**: keep PBKDF2-SHA1 decrypt support for existing `kind: encrypted` v1 envelopes; if adding PBKDF2-SHA256 / Argon2id, gate it behind an explicit `kdf:` field or `version: 2` on the `encrypted` YAML header. |
| **Cloud SDKs & Helpers** | `aws-sdk-go` v1 (EOL), `Azure/azure-sdk-for-go v65` + `go-autorest` (deprecated), `cloud.google.com/go/{storage,kms}` (2022), `mitchellh/go-homedir` | Replace `go-homedir` with `os.UserHomeDir()`. Stage cloud SDK upgrades (`aws-sdk-go-v2`, `azblob`/`azkeys`, updated GCP clients) behind storage/crypto unit tests in a dedicated modernization phase so core state/CLI work lands cleanly first. |
| **Core CLI / Eval Deps** | `spf13/cobra v1.4.0`, `spf13/viper v1.12.0`, `google/cel-go v0.11.4`, `Masterminds/sprig v2.22.0` -> `v3`, `stretchr/testify` | Upgrade `cobra`, `viper`, `testify`, `aurora`, and `cel-go` (note `cel-go` API changes around `cel.NewEnv` / `interpreter.Activation` — covered by dedicated CEL tests). |

---

## 7. Build Environment & Test Coverage Baseline

### 7.1 Existing Test Coverage Gap
- Out of **19 Go packages** under `cmd/hub/`, **15 packages have zero test files** (`state`, `parameters`, `compose`, `cmd`, `cel`, `crypto`, `kube`, `ext`, `filecache`, `git`, `initialize`, `aws`, `azure`, `gcp`, `metrics`).
- Only 4 packages have unit tests:
  - `manifest` (`parse_test.go`: 2 tests for YAML parsing and `GenerateLifecycleOrder` cycle detection)
  - `lifecycle` (`deploy_test.go`: 1 test `TestMaybeHooks`)
  - `storage` (`read_test.go`, `write_test.go`: path checking, lockfile check, local read/write with gzip & password encryption)
  - `util` (`gzip_test.go`, `util_test.go`: string/slice helpers)
- There are **zero integration tests** exercising `elaborate`, `deploy`, partial redeploy (`-c`, `-o`, `-l`), `undeploy`, `explain`, `render`, `invoke`, `backup`, or `state`. Building a fast, hermetic integration test harness in Go (`t.TempDir()`, real `hubctl` execution + dummy shell/template components) is foundational for all phases in `PLAN.md`.

---

## 8. Upstream `epam/*` Repositories Audit & Integration Analysis (2026-12-05)

Fetched and audited all relevant upstream repositories under the `epam` GitHub org:
- **`epam/hubctl`** (`upstream` remote in `hubctl`): `upstream/develop` (`91e9802`, 2026-11-14) is **94 commits ahead** of merge-base (`162 files changed, +4575/-1224`); our `master` (`25bf1f2`) is **4 commits ahead** (`8f8eb98 Uncopyright`, `11bee2e Fork extensions`, `70cabf6 Helm check version args`, `25bf1f2 Go bump`). Note: **zero** changes to state format (`state/` only had import-path renames).
- **`epam/hub-extensions`** (`upstream` remote in `../hubctl-extensions`): `upstream/develop` (`1b24b10`, identical to `origin/develop`) is **36 commits ahead** of `master` (`77 files changed, +2566/-1738`), plus 6 small unmerged topic branches (`#87`, `#102`, `#109`, `#111`, `#113`, `#115`, `trim-leading-trailing-in-hub-files-env-var`).
- **`epam/hubctl.wiki`**: `0` commits ahead of `agilestacks/hub.wiki` — EPAM froze the GitHub wiki and migrated docs + interactive tutorials to **`epam/hubctl.io`** (MkDocs site, inspected in scratch).
- **`epam/hub-state`** (inspected in scratch): **Not** a local state editor — it was a GCP Cloud Functions remote index client (`ls`/`show`/`rm` over HTTP) that EPAM itself deprecated and dropped (`fe1ebf8` / `8a168aa`).

### 8.1 `epam/hubctl` (`upstream/develop`) — Categorized Assessment

| ID | Upstream Feature / Commits | What Colleagues Did | Verdict & "By the Spirit" Notes |
|---|---|---|---|
| **U1** | **Full-deploy state loading** (`65e7e47`, #42) | Set `stateManifest = parsed` on full `deploy` (`deploy.go:133`), not just `-c`/`-o`/`undeploy`. | **Adopt (with v2 + P2)**: Essential so subsequent full `hubctl deploy -s state` preserves `hub.deploymentId`, runs `checkStateMatch`, and retains collaborative `StackParameters` + v2 component history. (In v1 it aggravated stuck parameters; our Phase 1+2 solves that cleanly.) |
| **U2** | **Hook search paths, workdir & env vars** (`9676cde`, `eae616b`, `be61a40`, `2344bad`, `cf43481`, #23/#35/#48) | Hooks execute with `Dir = componentDir` (instead of `stackBaseDir`), resolve via prioritized search (`componentDir` -> `stackDir` -> `stackDir/bin` -> `.hub` -> `extensions` -> `$PATH`), export absolute `HUB_COMPONENT_DIR` & `HUB_BASE_DIR`, and fail fast instead of `continue` when a configured hook script is missing. Includes unit tests (`TestFindHook`). | **Adopt by spirit**: Failing when a declared hook is missing + exporting `HUB_COMPONENT_DIR` / `HUB_BASE_DIR` + rich hook search path are great usability wins; double-check backward compatibility if existing hooks expected `stackBaseDir` as CWD. |
| **U3** | **Template functions, curly encodings & Sprig v3** (`9fd7633`, `dbcf077`, `84f9b34`, #21/#33) | Upgraded `Masterminds/sprig/v3`; deleted ~350 lines of duplicate custom Go template funcs (`template.go`), keeping custom `formatSubdomain` and `unquote`; extracted & expanded curly `${var/...}` encodings (`base64`, `unbase64`, `json`, `yaml`, `url`, `host`, `port`, `first`, etc. in `template_encodings.go`) with unit tests (`template_test.go`, `go_template_functions_test.go`). | **Adopt**: Clean net code reduction (`+483/-512`) with real unit tests and much better template ergonomics. |
| **U4** | **Semver binary version checks & `kubectl --output=json`** (`88782b9`, `55c50b1`, `f5aff37`, #27/#69) | Fixed `kubectl version --client` breaking on Kubernetes >= 1.28 (which removed `--short` / changed text output; switched to `--output=json`), parsed versions properly via `hashicorp/go-version` (fixing `"3.10" < "3.5"`), added `aws`/`az`/`terraform` checks, and added `requirement_test.go`. | **Adopt**: Directly fixes `FINDINGS.md §5 #1` AND modern `kubectl` >= 1.28 compatibility, with unit tests. |
| **U5** | **Deprecation cleanups** (`e8d13e2`, #94) | Replaced `io/ioutil` -> `io`/`os`, `strings.Title` -> `golang.org/x/text/cases`, `os.SEEK_SET` -> `io.SeekStart`, deprecated `genproto` KMS import -> `cloud.google.com/go/kms/apiv1/kmspb`, and enabled deprecation checks in `staticcheck.conf`. | **Adopt**: Clean mechanical modernization aligned with Phase 5. |
| **U6** | **`extensions install --repo --channel` & `SilenceUsage`** (`326a85c`, `fe1ebf8`, `root.go`, #40/#104) | Added `--repo` and `--channel` flags to `extensions install`, dropped `"state"` from `knownExtensions` (freeing `hubctl state`!), set `RootCmd.SilenceUsage = true` (stops dumping full `--help` on runtime errors and fixes double error printing). Note: upstream still left `Path: "post-install"` bug in `ext/install.go:86`. | **Adopt + fix `post-install` path**: Point default `--repo` to `arkadijs/hubctl-extensions.git` and fix `filepath.Join(dir, "post-install")`. |
| **U7** | **Ingress-free Kubernetes kubeconfig fallback & `HUB_KUBECONFIG`** (`2740df3`, `cbaee6d`, #29) | In `kube/kubernetes.go`, when `dns.domain` is absent (ingress-free stacks), falls back to `$HUB_DOMAIN_NAME`/`$DOMAIN_NAME` -> `dns.name` -> `$HUB_STACK_NAME`/`$STACK_NAME`, and honors `$HUB_KUBECONFIG`. **Bug caught in upstream `kubernetes.go:188`**: upstream wrote `util.Errors("Unable to setup Kubeconfig...")` which returns a string without printing before `os.Exit(1)`! | **Adopt by spirit (fixing silent exit bug)**: Great usability fix for ingress-free K8s stacks once `L188` uses `log.Fatal` / `error` return. |
| **U8** | **Azure ARM driver & CLI-first auth** (`60f0919`, `0f967d6`, `be5a405`, `a72bce8`, #36/#37) | Added `probeArm` (`requires: [arm]` -> `hub-component-arm`), Azure well-known parameters, `probe_test.go`, and tried `NewAuthorizerFromCLIWithResource` before env auth in `azure/auth.go` (note: upstream duplicated the CLI fallback call twice in `auth.go:103-112` and risks breaking CI env-var-only Service Principal auth if `az` CLI is installed with stale login!). | **Selective / Adopt by spirit**: `probeArm` + `probe_test.go` are clean and tiny; for Azure auth, keep env-var auth first when `AZURE_CLIENT_ID` is explicitly set, falling back to Azure CLI otherwise! |
| **U9** | **`HUB_STACK_NAME` + random `golang-petname`** (`96dfb47`, #44) | Reads `hub.stackName` from state -> `$HUB_STACK_NAME` -> random `petname` (`happy-dog-421`), **deleting** the deterministic `util.PlainName(stackManifest.Meta.Name)` fallback! | **Adopt by spirit ONLY (no `petname`)**: Honor state -> `$HUB_STACK_NAME` -> fallback to `util.PlainName(stackManifest.Meta.Name)` so non-extension users keep deterministic stack names without adding `golang-petname`. |
| **U10** | **Replace `git` CLI with `go-git/v5`** (`df3c74b`, `8b5bd12`, #38/#150) | Rewrote `cmd/hub/git/*` using `go-git/v5`. **Major regressions found**: (a) **broke `hubctl pull --reset`** (replaced working `git stash --include-untracked` with `errors.New("not implemented")` in `pull.go:191`!), (b) dragged in ~15 heavy transitive crypto/SSH deps causing constant CVE churn, (c) loses native `~/.ssh/config` `ProxyJump`/`Include`/credential-helper parity. | **Recommend SKIP** (keep native `git` CLI, fix the `Dir: dir` clone bug in `git/pull.go:161`, and write clean local-repo tests against `git`). |
| **U11** | **EPAM rebranding (`module github.com/epam/hubctl`, `epam.devops.delivery`, Teams workflows, `.goreleaser.yaml` v2)** | Renamed module & API domains to EPAM internal URLs (`epam.devops.delivery`, `hubctl.io`), added MS Teams / GitHub Project workflows, upgraded `.goreleaser.yaml` to v2 syntax (`homebrew_casks`). | **Cherry-pick `.goreleaser.yaml` v2 + GitHub Actions `go.yaml`/`release.yaml` structure only**, using `arkadijs/hubctl` (no EPAM URLs, no Teams/project workflows). |

### 8.2 `epam/hub-extensions` -> `hubctl-extensions` (`origin/develop` / `upstream/develop` + Topic Branches)

`origin/develop` (`1b24b10`) is 36 commits ahead of our checked-out `master` (`9544dcf`):
- **E1 — Shell portability & bugfixes**: Migrated scripts from bashisms to POSIX `#!/bin/sh`, fixed `$HUB_WORKDIR` handling (`#113`), fixed `KUBECONFIG` colon-separated multi-file handling (`5320013`), fixed macOS `sed`/comma handling (`#127`), fixed `HUB_ELABORATE` typo (`#86`), improved `bin/ask` component-discriminator prompts (`#87`), and dropped `hub-state` download from `post-install` (`#104`) and `hub` fallback checks (`3a7f0fd`).
- **E2 — Stack lifecycle features (`hub-stack-restore`, range expressions, Bats suite)**:
  - Added **`hub-stack-restore`** (`#124`) + direct backup unbundling (`#125`).
  - Added **deployment range expressions** (`compA...compB`, `...compB`, `compA...`) in `hub-stack-deploy` (`#114`) — *Note: range expressions `compA...compB` are actually super ergonomic and worth considering directly in Go `hubctl deploy -c compA...compB` as first-class syntax alongside `-o`/`-l`!*
  - Added **Bats test suites** (`tests/ask.bats`, `tests/hub-show.bats`, `tests/hub-stack-deploy.bats`, `tests/hub-stack-elaborate.bats`).
- **E3 — Cloud & executor improvements (`aws/*`, `kubernetes/*`, unmerged `#102`, `#109`, `#111`, `#115`, `trim-HUB_FILES`)**:
  - Added `aws/init`, `aws/pre-deploy`, `aws/post-undeploy`, `aws/route53/undeploy`, idempotent `kubernetes/configure` (`#120`), improved Docker/K8s executors (`#111`), plus small unmerged fixes (`trim-leading-trailing-in-hub-files-env-var`, `#102` GCP configure without `HUB_DOMAIN_NAME`, `#109` kustomize tarball subpath, `#111` run Docker toolbox as current user). Note: `bubble-dns` remains coupled to `bubbles.devops.delivery` (already true on `master`).

### 8.3 `epam/hubctl.io` Documentation & Tutorials
- Contains cleaned-up reference Markdown (`docs/reference/`) and 7 runnable tutorial stacks (`docs/tutorials/010-hubctl-stack-init` through `040-aws-component`, including `020-shell-component` and `035-redis-component`) — useful both as reference material for updating `../hubctl.wiki` and as inspiration for realistic integration test fixtures.

## 9. Post-modernization notes (2026-12-06)

- **SaaS removal**: `cmd/hubctl/api`, `metrics`, `filecache`, all `hubctl api|login|stack|...` commands, `util metrics`, and the `--hub-*` deploy/undeploy/backup flags are gone. `lifecycle.Execute`, `compose.Elaborate`, `lifecycle.BackupCreate` and `state.InitWriter` no longer take a metrics pipe / sync callback. The `--cache` flag was removed outright (no shim). Telemetry: none.
- **Musl build**: Go code is pure (`CGO_ENABLED=0`), so every release binary is already static; `make build-musl` additionally builds inside `golang:alpine` (musl toolchain) with `-trimpath -tags netgo,osusergo`, optional UPX (~4x smaller; the binary is ~58 MB because of the cloud SDKs). Build metadata uses a space-free timestamp because `-X` values with spaces break nested shell quoting.
- **State writer**: a failed state write keeps the pending flag so the next tick / final flush retries instead of dropping the update.
- **`deploy --force` on a v1 state converts it to v2** (same as `--migrate-state`); since section 10 it saves `<file>.v1.bak` first and prints a warning. Documented in the upgrade guide.
- `hubctl extensions install` now defaults to `~/.hubctl` on a fresh machine (an existing `~/.hub` is still used).
- Migrate report reasons actually emitted: `orphan-component`, `undeployed-component`, `not-in-component-manifest`, `missing-component-state`, `unmatched-unattributed`.

## 10. Second audit round (2026-12-06)

- **Decisions:** `fromStack` resolves against the declaring manifest's directory (cwd-relative fallback + deprecation warning); `--force` migrates v1 state with a `.v1.bak` copy and a warning; local state is encrypted when a key is set (elaborate/backup/restore files stay plain).
- **Removed:** the embedded `hub-well-known-parameters.yaml` and its enrichment code (it never applied anything: nested YAML was looked up by top-level group name only). Defaults live in user manifests, component manifests, `fromStack` parents and params overlays.
- **New:** `hubctl doctor`, `hubctl state validate`, `hubctl-extensions.yaml` contract (`version`, `minHubctl`), `util.Intersect` (was `Union`), loop-bounded `${}` expansion, property tests for lifecycle ordering/ranges, fuzz targets for output parsing and expansion (seed corpora run in `go test`).
- **Open:** `-c` combined with `-o`/`-l` selects the union; `skipComponent` is an inline closure in `lifecycle/deploy.go` and should be extracted to be property-tested; remaining `log.Fatal` in `state.MustParse*`/lifecycle bypasses state flush.

## 11. Compatibility facts and quirks (verified 2026-12-06)

- **State v2 readers.** v2 was introduced by commit `3d842ce` (`feat(state): add state v2, component-scoped outputs, requires-aware replay, and state subcommands`). Everything older cannot read it: upstream `hub` (`upstream/develop` `cmd/hub/state/parse.go`) and the `hubctl` tree before `3d842ce` (`cmd/hub/state/parse.go`, line 51) both reject `state.Version != 1` in `ParseState` with ``State file version = `N` but it must be `1`; update Hub CTL`` (the pre-`3d842ce` tree says `Hub CLI`), surfaced by `MustParseStateFiles` as `Unable to load state: ...` and exit 1. They never misread a v2 file: the version check runs right after YAML parsing, before any use of `capturedOutputs`. Shared (S3/GCS/Azure) state therefore locks out any operator still on `hub` once migrated.
- **S3 object keys are normalized, with a legacy fallback.** Upstream `hub` (and hubctl until this change) passed `url.Parse(path).Path` as the S3 `Key`, so `s3://bucket/dir/hub.state` was object `/dir/hub.state` (wire path `PUT /bucket//dir/hub.state`; the AWS CLI saw `s3://bucket//dir/hub.state`). `aws/s3.go` now uses `dir/hub.state`: `StatS3`/`ReadS3` try the normalized key first and fall back to the legacy key (warning once per path); `WriteS3` writes the normalized key and, only after that succeeded, deletes the legacy object if one exists (a failed delete, e.g. no `s3:DeleteObject`, is a warning; the normalized object wins on read). This is a migration, not a mirror: old `hub`/hubctl no longer find the state (they would start a fresh one), which is announced in a warning; the alternative (mirroring) was dropped to avoid carrying two copies. Side effect: lock objects created with `aws s3 cp` (normalized key) were previously invisible and are now honored; legacy lock keys still are. Empty keys (`s3://bucket`) are rejected. Covered by `aws/s3_key_test.go` (fake path-style S3). GCS strips the slash (`gcp/gcs.go` `noRoot`), Azure splits it away (`azure/blobs.go`).
- **`--cache`** (default `~/.hub-cache.yaml`) selected the SuperHub API token cache file, which also held the metrics host id. Both are gone and the flag was removed completely (scripts passing it now fail with "unknown flag").
- **`yq` flavor.** `hubctl-extensions` scripts use the Go `yq` v4 syntax (`yq e ...`, `-o=json`, `select(di == N)`), and `check-tools` asks for v4.16+. The Python `yq` 3.x jq wrapper (`pip install yq`, kislyuk) is incompatible - a dev box with that flavor first on `PATH` makes the extensions' bats tests fail even though `yq` is "installed".
- **Third-party images.** `agilestacks/toolbox` (and the old `agilestacks/hub`) are not published by this project; docs now point to `ghcr.io/arkadijs/hubctl` where hubctl itself is meant.

## 12. Images, toolbox and CI facts (verified 2026-12-06/07)

- **The upstream toolbox is `epam/hub-toolbox`** (`epam/toolbox` and `agilestacks/toolbox` redirect to it; Apache-2.0, last push 2023-09-11). It is Alpine 3.18 plus kubectl, yq, jq, helm, terraform, an old hubctl release (1.0.14) and `epam/hub-extensions`, with `aws`/`azure`/`gcp` variants; hubctl 1.0.x cannot read state v2, so it must not be used with state written by this fork. Our replacement is the `toolbox` stage of the `Dockerfile`.
- **How a toolbox is used.** `hubctl-toolbox` runs `docker run` of the image with `$HOME` and the workdir mounted. `profiles/kubernetes` (also reachable as `pod` / `toolbox`) creates a namespace, a ServiceAccount with a cluster-admin binding and a pod running `sleep infinity` (so the image must have no ENTRYPOINT), tars the workdir and the extensions into it, then `kubectl exec ... hubctl`. The pod's `PATH` includes `/usr/local/share/hub/bin`, hence the `/usr/local/share/hub` symlink in the image.
- **`gsutil` and Python.** gsutil refuses Python 3.12+ and is deprecated; Alpine 3.20 ships 3.12, while `gcloud` itself runs. Everything uses `gcloud storage` now. The bundled Python in the gcloud tarball is glibc-only and is removed.
- **Native multi-arch builds.** QEMU made the toolbox build take ~15.5 min; native per-arch jobs plus `imagetools create` take ~3.5-7 min (cache dependent). `provenance: mode=max` and `sbom: true` on the per-arch push-by-digest survive the merge: the index holds the two images and two attestation manifests (SPDX SBOM + SLSA provenance v1). Inspect with `docker buildx imagetools inspect --format '{{json .SBOM}}'` / `.Provenance` (SLSA v1 fields live under `buildDefinition`).
- **Workflow triggers.** `Tests` runs on pushes to `main` that touch `**.go`, `go.mod`, `go.sum`, `Makefile`, `Dockerfile`, `.dockerignore` or workflows (a Dockerfile-only change used to be skipped, so a pin bump did not rebuild the images), and on every pull request. Image push and signing happen only on `main` and tags.
- **ghcr visibility.** `ghcr.io/arkadijs/hubctl` and `hubctl-toolbox` inherit public visibility from the repository; anonymous pulls were verified (HTTP 200 for `edge`; `hubctl-toolbox:latest` does not exist before the first release).
