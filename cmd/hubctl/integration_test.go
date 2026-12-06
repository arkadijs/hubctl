// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

var testHubctlBin string

func TestMain(m *testing.M) {
	tmpDir, err := os.MkdirTemp("", "hubctl-integration-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed creating temp bin dir: %v\n", err)
		os.Exit(1)
	}
	testHubctlBin = filepath.Join(tmpDir, "hubctl")
	buildCmd := exec.Command("go", "build", "-o", testHubctlBin, ".")
	buildCmd.Stdout = os.Stdout
	buildCmd.Stderr = os.Stderr
	if err := buildCmd.Run(); err != nil {
		os.RemoveAll(tmpDir)
		fmt.Fprintf(os.Stderr, "failed building hubctl binary: %v\n", err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(tmpDir)
	os.Exit(code)
}

func runHubctl(t *testing.T, workDir string, extraEnv map[string]string, args ...string) (string, string, error) {
	t.Helper()
	cmd := exec.Command(testHubctlBin, args...)
	cmd.Dir = workDir
	env := os.Environ()
	for k, v := range extraEnv {
		env = append(env, fmt.Sprintf("%s=%s", k, v))
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func mustRunHubctl(t *testing.T, workDir string, extraEnv map[string]string, args ...string) (string, string) {
	t.Helper()
	stdout, stderr, err := runHubctl(t, workDir, extraEnv, args...)
	if err != nil {
		t.Fatalf("hubctl %v failed: %v\nSTDOUT:\n%s\nSTDERR:\n%s", args, err, stdout, stderr)
	}
	return stdout, stderr
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.WriteFile(path, []byte(content), mode))
}

// Priority 1 End-to-End Test:
// Individual component redeployment (`-c db`) propagates updated outputs and OTP secrets
// to downstream components (`-c app`) and StackOutputs WITHOUT synthetic `depends:`.
func TestIntegration_ComponentScopedOutputs_IndividualRedeployWithoutDepends(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{
		"HUB_CRYPTO_PASSWORD": "integration-secret-key",
	}

	writeFile(t, filepath.Join(dir, "hub.yaml"), `version: 1
kind: stack
meta:
  name: saas:1
lifecycle:
  verbs: [deploy, undeploy]
  order: [vpc, db, cache, app]
parameters:
  - name: env.tier
    value: staging
outputs:
  - name: stack.dbEndpoint
    value: "${db:db.endpoint}"
  - name: stack.appSummary
    value: "${app:app.summary}"
components:
  - name: vpc
    source: {dir: components/vpc}
  - name: db
    source: {dir: components/db}
  - name: cache
    source: {dir: components/cache}
  - name: app
    source: {dir: components/app}
`, 0644)

	// vpc component
	writeFile(t, filepath.Join(dir, "components/vpc/hub-component.yaml"), `version: 1
kind: component
meta: {name: vpc}
outputs:
  - name: vpc.id
    fromTfVar: vpc_id
`, 0644)
	writeFile(t, filepath.Join(dir, "components/vpc/deploy"), `#!/bin/sh -e
echo "Outputs:"
echo "vpc_id = vpc-001"
`, 0755)
	writeFile(t, filepath.Join(dir, "components/vpc/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)

	// db component (also exercises `hubctl util otp` secret output capture!)
	writeFile(t, filepath.Join(dir, "components/db/hub-component.yaml"), `version: 1
kind: component
meta: {name: db}
parameters:
  - name: vpc.id
    env: VPC_ID
outputs:
  - name: db.endpoint
    fromTfVar: db_endpoint
  - name: db.password
    kind: secret/password
    fromTfVar: db_password
`, 0644)
	writeFile(t, filepath.Join(dir, "components/db/deploy"), `#!/bin/sh -e
printf "db_password = pass-v1\n" | "$HUBCTL" util otp > secrets.otp
echo "Outputs:"
echo "db_endpoint = db-v1.local (${VPC_ID})"
cat secrets.otp
`, 0755)
	writeFile(t, filepath.Join(dir, "components/db/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)

	// cache component (sits between db and app in lifecycle.order!)
	writeFile(t, filepath.Join(dir, "components/cache/hub-component.yaml"), `version: 1
kind: component
meta: {name: cache}
outputs:
  - name: cache.endpoint
    fromTfVar: cache_endpoint
`, 0644)
	writeFile(t, filepath.Join(dir, "components/cache/deploy"), `#!/bin/sh -e
echo "Outputs:"
echo "cache_endpoint = redis-v1.local"
`, 0755)
	writeFile(t, filepath.Join(dir, "components/cache/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)

	// app component (consumes vpc, db, cache WITHOUT declaring `depends: [db]`)
	writeFile(t, filepath.Join(dir, "components/app/hub-component.yaml"), `version: 1
kind: component
meta: {name: app}
parameters:
  - name: env.tier
  - name: vpc.id
  - name: db.endpoint
  - name: db.password
  - name: cache.endpoint
templates:
  files: [app.conf.template]
outputs:
  - name: app.summary
    fromTfVar: app_summary
`, 0644)
	writeFile(t, filepath.Join(dir, "components/app/app.conf.template"),
		`tier=${env.tier}|vpc=${vpc.id}|db=${db.endpoint}|pw=${db.password}|cache=${cache.endpoint}`, 0644)
	writeFile(t, filepath.Join(dir, "components/app/deploy"), `#!/bin/sh -e
echo "Outputs:"
echo "app_summary = $(cat app.conf)"
`, 0755)
	writeFile(t, filepath.Join(dir, "components/app/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)

	// 1. Elaborate & full deploy
	mustRunHubctl(t, dir, env, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	mustRunHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false")

	gotConf, err := os.ReadFile(filepath.Join(dir, "components/app/app.conf"))
	require.NoError(t, err)
	assert.Equal(t, "tier=staging|vpc=vpc-001|db=db-v1.local (vpc-001)|pw=pass-v1|cache=redis-v1.local", string(gotConf))

	// Verify on-disk encrypted state is Version 2 and strictly component-scoped
	config.CryptoPassword = env["HUB_CRYPTO_PASSWORD"]
	t.Cleanup(func() { config.CryptoPassword = "" })
	files, errs := storage.Check([]string{filepath.Join(dir, "hub.yaml.state")}, "state")
	require.Empty(t, errs)
	st, _, err := state.ParseStateRaw(files)
	require.NoError(t, err)
	assert.Equal(t, state.CurrentStateVersion, st.Version)
	assert.Nil(t, st.CapturedOutputs)
	require.Len(t, st.Components["cache"].CapturedOutputs, 1, "cache must NOT store cumulative vpc/db outputs")
	assert.Equal(t, "cache.endpoint", st.Components["cache"].CapturedOutputs[0].Name)

	// 2. Update `db` implementation and redeploy ONLY `-c db` (leaving `cache` untouched!)
	writeFile(t, filepath.Join(dir, "components/db/deploy"), `#!/bin/sh -e
printf "db_password = pass-v2-rotated\n" | "$HUBCTL" util otp > secrets.otp
echo "Outputs:"
echo "db_endpoint = db-v2.local (${VPC_ID})"
cat secrets.otp
`, 0755)
	mustRunHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "db", "--git-outputs=false")

	// Verify StackOutputs updated immediately after `-c db`
	explainJSON, _ := mustRunHubctl(t, dir, env, "explain", "hub.yaml.state", "--json")
	var explained state.ExplainedState
	require.NoError(t, json.Unmarshal([]byte(explainJSON), &explained))
	assert.Equal(t, "db-v2.local (vpc-001)", explained.StackOutputs["stack.dbEndpoint"])

	// 3. Redeploy ONLY `-c app` (NO `depends: [db]`!) — must see `db-v2.local` and `pass-v2-rotated`!
	mustRunHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "app", "--git-outputs=false")

	gotConfV2, err := os.ReadFile(filepath.Join(dir, "components/app/app.conf"))
	require.NoError(t, err)
	assert.Equal(t, "tier=staging|vpc=vpc-001|db=db-v2.local (vpc-001)|pw=pass-v2-rotated|cache=redis-v1.local", string(gotConfV2))
}

// Priority 1 `requires:` Disambiguation Test:
// Two upstream DB components emit `db.host` and `db.port`; downstream consumers receive
// the matching upstream provider's outputs according to their `requires:` capability!
func TestIntegration_RequiresPriorityDisambiguation_DeployRenderInvoke(t *testing.T) {
	dir := t.TempDir()

	writeFile(t, filepath.Join(dir, "hub.yaml"), `version: 1
kind: stack
meta: {name: polyglot}
lifecycle:
  verbs: [deploy, undeploy]
  order: [postgres, mysql, pg-consumer, my-consumer]
components:
  - name: postgres
    source: {dir: postgres}
  - name: mysql
    source: {dir: mysql}
  - name: pg-consumer
    source: {dir: pg-consumer}
  - name: my-consumer
    source: {dir: my-consumer}
`, 0644)

	// postgres (runs BEFORE mysql)
	writeFile(t, filepath.Join(dir, "postgres/hub-component.yaml"), `version: 1
kind: component
meta: {name: postgres}
provides: [db-postgres]
outputs:
  - {name: db.host, fromTfVar: host}
  - {name: db.port, fromTfVar: port}
`, 0644)
	writeFile(t, filepath.Join(dir, "postgres/deploy"), "#!/bin/sh -e\necho 'Outputs:'\necho 'host = pg-1.internal'\necho 'port = 5432'\n", 0755)
	writeFile(t, filepath.Join(dir, "postgres/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)

	// mysql (runs AFTER postgres, emitting identical output names!)
	writeFile(t, filepath.Join(dir, "mysql/hub-component.yaml"), `version: 1
kind: component
meta: {name: mysql}
provides: [db-mysql]
outputs:
  - {name: db.host, fromTfVar: host}
  - {name: db.port, fromTfVar: port}
`, 0644)
	writeFile(t, filepath.Join(dir, "mysql/deploy"), "#!/bin/sh -e\necho 'Outputs:'\necho 'host = mysql-1.internal'\necho 'port = 3306'\n", 0755)
	writeFile(t, filepath.Join(dir, "mysql/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)

	// pg-consumer declares `requires: [db-postgres]` (no `depends:`)
	writeFile(t, filepath.Join(dir, "pg-consumer/hub-component.yaml"), `version: 1
kind: component
meta: {name: pg-consumer}
lifecycle:
  verbs: [deploy, undeploy, status]
requires: [db-postgres]
parameters:
  - {name: db.host, env: DB_HOST}
  - {name: db.port, env: DB_PORT}
`, 0644)
	writeFile(t, filepath.Join(dir, "pg-consumer/deploy"), "#!/bin/sh -e\necho \"${DB_HOST}:${DB_PORT}\" > resolved.txt\n", 0755)
	writeFile(t, filepath.Join(dir, "pg-consumer/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)
	writeFile(t, filepath.Join(dir, "pg-consumer/status"), "#!/bin/sh -e\necho \"STATUS=${DB_HOST}:${DB_PORT}\"\n", 0755)

	// my-consumer declares `requires: [db-mysql]`
	writeFile(t, filepath.Join(dir, "my-consumer/hub-component.yaml"), `version: 1
kind: component
meta: {name: my-consumer}
requires: [db-mysql]
parameters:
  - {name: db.host, env: DB_HOST}
  - {name: db.port, env: DB_PORT}
`, 0644)
	writeFile(t, filepath.Join(dir, "my-consumer/deploy"), "#!/bin/sh -e\necho \"${DB_HOST}:${DB_PORT}\" > resolved.txt\n", 0755)
	writeFile(t, filepath.Join(dir, "my-consumer/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)

	mustRunHubctl(t, dir, nil, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	mustRunHubctl(t, dir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false")

	pgResolved, err := os.ReadFile(filepath.Join(dir, "pg-consumer/resolved.txt"))
	require.NoError(t, err)
	assert.Equal(t, "pg-1.internal:5432\n", string(pgResolved))

	myResolved, err := os.ReadFile(filepath.Join(dir, "my-consumer/resolved.txt"))
	require.NoError(t, err)
	assert.Equal(t, "mysql-1.internal:3306\n", string(myResolved))

	// Test `hubctl invoke pg-consumer status`
	invokeOut, _ := mustRunHubctl(t, dir, nil, "invoke", "pg-consumer", "status", "-m", "hub.yaml.elaborate", "-s", "hub.yaml.state")
	assert.Contains(t, invokeOut, "STATUS=pg-1.internal:5432")

	// Test `hubctl render` for `pg-consumer`
	renderTpl := filepath.Join(dir, "render-check.txt.template")
	writeFile(t, renderTpl, "rendered=${db.host}:${db.port}", 0644)
	mustRunHubctl(t, dir, nil, "render", "-m", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "pg-consumer", "render-check.txt.template")
	renderedBytes, err := os.ReadFile(filepath.Join(dir, "render-check.txt"))
	require.NoError(t, err)
	assert.Equal(t, "rendered=pg-1.internal:5432", string(renderedBytes))
}

// Priority 1 Migration & Priority 2 Parameter Editing / Pruning End-to-End Test
func TestIntegration_V1MigrationAndStateParameterEditing(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{
		"HUB_CRYPTO_PASSWORD": "migrate-and-edit-pass",
	}

	writeFile(t, filepath.Join(dir, "hub.yaml"), `version: 1
kind: stack
meta: {name: mystack}
lifecycle:
  verbs: [deploy, undeploy]
  order: [net, app]
parameters:
  - name: shared.owner
    value: alice
  - name: legacy.param
    value: stuck-from-v1
components:
  - name: net
    source: {dir: net}
  - name: app
    source: {dir: app}
`, 0644)

	writeFile(t, filepath.Join(dir, "net/hub-component.yaml"), `version: 1
kind: component
meta: {name: net}
outputs:
  - {name: net.cidr, fromTfVar: cidr}
`, 0644)
	writeFile(t, filepath.Join(dir, "net/deploy"), "#!/bin/sh -e\necho 'Outputs:'\necho 'cidr = 10.0.0.0/16'\n", 0755)
	writeFile(t, filepath.Join(dir, "net/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)

	writeFile(t, filepath.Join(dir, "app/hub-component.yaml"), `version: 1
kind: component
meta: {name: app}
parameters:
  - {name: shared.owner, env: OWNER}
  - {name: legacy.param, default: clean-default, env: LEGACY_PARAM}
  - {name: net.cidr, env: NET_CIDR}
outputs:
  - {name: app.info, fromTfVar: info}
`, 0644)
	writeFile(t, filepath.Join(dir, "app/deploy"), "#!/bin/sh -e\necho 'Outputs:'\necho \"info = ${OWNER}|${LEGACY_PARAM}|${NET_CIDR}\"\n", 0755)
	writeFile(t, filepath.Join(dir, "app/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)

	mustRunHubctl(t, dir, env, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")

	// Craft an encrypted v1 state file on disk with cumulative outputs + orphan outputs
	v1State := state.StateManifest{
		Version:   1,
		Kind:      "state",
		Timestamp: time.Now(),
		Status:    "deployed",
		Meta:      state.Metadata{Kind: "stack", Name: "mystack"},
		Lifecycle: state.Lifecycle{Order: []string{"net", "retired", "app"}},
		StackParameters: []parameters.LockedParameter{
			{Name: "shared.owner", Value: "alice"},
			{Name: "legacy.param", Value: "stuck-from-v1"},
			{Name: "completely.removed", Value: "spurious-global"},
		},
		Components: map[string]*state.StateStep{
			"net": {
				Status:    "deployed",
				Timestamp: time.Now(),
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "net", Name: "net.cidr", Value: "10.99.0.0/16"},
				},
			},
			"retired": {
				Status: "deployed",
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "retired", Name: "retired.out", Value: "dead"},
				},
			},
			"app": {
				Status: "deployed",
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "net", Name: "net.cidr", Value: "10.0.0.0/16"}, // stale copy!
					{Component: "retired", Name: "retired.out", Value: "dead"},
					{Component: "app", Name: "app.info", Value: "old"},
				},
			},
		},
	}
	v1Bytes, err := yaml.Marshal(&v1State)
	require.NoError(t, err)
	config.CryptoPassword = env["HUB_CRYPTO_PASSWORD"]
	t.Cleanup(func() { config.CryptoPassword = "" })
	statePath := filepath.Join(dir, "hub.yaml.state")
	sFiles, sErrs := storage.Check([]string{statePath}, "state")
	require.Empty(t, sErrs)
	written, wErrs := storage.Write(v1Bytes, sFiles)
	require.True(t, written)
	require.Empty(t, wErrs)

	// 1. Deploying against v1 state without `--migrate-state` must fail with helpful instructions
	_, stderr, err := runHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "app")
	require.Error(t, err)
	assert.Contains(t, stderr, "hubctl state migrate")

	// 2. Run `hubctl state migrate --backup hub.yaml.elaborate hub.yaml.state`
	migOut, _ := mustRunHubctl(t, dir, env, "state", "migrate", "--backup", "hub.yaml.elaborate", "hub.yaml.state")
	assert.Contains(t, migOut, "Migrated state v1 -> v2")
	assert.FileExists(t, statePath+".v1.bak")

	// 3. Remove `legacy.param` from `hub.yaml` (and make `shared.owner` a collaborative user parameter without hardcoded value) and re-elaborate
	writeFile(t, filepath.Join(dir, "hub.yaml"), `version: 1
kind: stack
meta: {name: mystack}
lifecycle:
  verbs: [deploy, undeploy]
  order: [net, app]
parameters:
  - name: shared.owner
    kind: user
    empty: allow
components:
  - name: net
    source: {dir: net}
  - name: app
    source: {dir: app}
`, 0644)
	mustRunHubctl(t, dir, env, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")

	// 4. Inspect obsolete parameters in state (`legacy.param` and `completely.removed`)
	obsOut, _ := mustRunHubctl(t, dir, env, "state", "param", "ls", "-m", "hub.yaml.elaborate", "--obsolete", "hub.yaml.state")
	assert.Contains(t, obsOut, "legacy.param = stuck-from-v1 [obsolete]")
	assert.Contains(t, obsOut, "completely.removed = spurious-global [obsolete]")
	assert.NotContains(t, obsOut, "shared.owner")

	// 5. Prune obsolete parameters with `hubctl state param prune`
	pruneOut, _ := mustRunHubctl(t, dir, env, "state", "param", "prune", "-m", "hub.yaml.elaborate", "hub.yaml.state")
	assert.Contains(t, pruneOut, "legacy.param")
	assert.Contains(t, pruneOut, "completely.removed")

	// 6. Test `hubctl state edit --editor` over encrypted state
	mustRunHubctl(t, dir, env, "state", "edit", "--editor", "sed -i.bak 's/alice/bob-via-editor/'", "hub.yaml.state")
	getVal, _ := mustRunHubctl(t, dir, env, "state", "param", "get", "shared.owner", "hub.yaml.state")
	assert.Equal(t, "bob-via-editor", strings.TrimSpace(getVal))

	// 7. Redeploy `-c app`: `legacy.param` must now fall back to component default `clean-default`,
	// `shared.owner` is `bob-via-editor`, and `net.cidr` is the fresh `10.99.0.0/16` from `net`!
	mustRunHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "app", "--git-outputs=false")

	explainKV, _ := mustRunHubctl(t, dir, env, "explain", "hub.yaml.state", "-c", "app", "--kv")
	assert.Contains(t, explainKV, "app.info=bob-via-editor|clean-default|10.99.0.0/16")

	explainSH, _ := mustRunHubctl(t, dir, env, "explain", "hub.yaml.state", "-c", "app", "--sh")
	assert.Contains(t, explainSH, "export APP_INFO='bob-via-editor|clean-default|10.99.0.0/16'")
}

// Range expressions (`a...b`), hooks `componentDir` + env vars, `$HUB_STACK_NAME`, backup, and undeploy
func TestIntegration_RangesHooksStackNameBackupAndUndeploy(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir()) // macOS: /var -> /private/var, hooks see the resolved path
	require.NoError(t, err)
	env := map[string]string{
		"HUB_STACK_NAME": "custom-stack-instance",
	}

	writeFile(t, filepath.Join(dir, "hub.yaml"), `version: 1
kind: stack
meta: {name: demo}
lifecycle:
  verbs: [deploy, undeploy, backup]
  order: [c1, c2, c3]
components:
  - name: c1
    source: {dir: c1}
    hooks:
      - file: hook-check.sh
        triggers: [pre-deploy]
  - name: c2
    source: {dir: c2}
  - name: c3
    source: {dir: c3}
`, 0644)

	writeFile(t, filepath.Join(dir, "bin/hook-check.sh"), `#!/bin/sh -e
echo "PWD=$(pwd)|COMP=${HUB_COMPONENT_DIR}|BASE=${HUB_BASE_DIR}" > hook-ran.txt
`, 0755)

	for _, name := range []string{"c1", "c2", "c3"} {
		writeFile(t, filepath.Join(dir, name, "hub-component.yaml"), fmt.Sprintf(`version: 1
kind: component
meta: {name: %s}
lifecycle:
  verbs: [deploy, undeploy, backup]
parameters:
  - {name: hub.stackName, env: STACK_NAME}
outputs:
  - {name: %s.val, fromTfVar: val}
`, name, name), 0644)
		writeFile(t, filepath.Join(dir, name, "deploy"), fmt.Sprintf(`#!/bin/sh -e
echo "${STACK_NAME}" > deployed.marker
echo "Outputs:"
echo "val = %s-ok"
`, name), 0755)
		writeFile(t, filepath.Join(dir, name, "undeploy"), "#!/bin/sh -e\nrm -f deployed.marker\n", 0755)
		writeFile(t, filepath.Join(dir, name, "backup"), fmt.Sprintf("#!/bin/sh -e\necho 'Outputs:'\necho 'backup_id = snap-%s'\n", name), 0755)
	}

	mustRunHubctl(t, dir, env, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	mustRunHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false")

	// Verify hook executed in c1's componentDir with HUB_COMPONENT_DIR and HUB_BASE_DIR
	hookData, err := os.ReadFile(filepath.Join(dir, "c1/hook-ran.txt"))
	require.NoError(t, err)
	expectedC1Dir := filepath.Join(dir, "c1")
	assert.Contains(t, string(hookData), "PWD="+expectedC1Dir)
	assert.Contains(t, string(hookData), "COMP="+expectedC1Dir)
	assert.Contains(t, string(hookData), "BASE="+dir)

	// Verify HUB_STACK_NAME was propagated
	markerBytes, err := os.ReadFile(filepath.Join(dir, "c2/deployed.marker"))
	require.NoError(t, err)
	assert.Equal(t, "custom-stack-instance\n", string(markerBytes))

	// Test backup create + backup unbundle
	mustRunHubctl(t, dir, env, "backup", "create", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-o", "bundle.yaml")
	mustRunHubctl(t, dir, env, "backup", "unbundle", "bundle.yaml", "-o", "restore-params.yaml")
	assert.FileExists(t, filepath.Join(dir, "restore-params.yaml"))

	// Test range expression undeploy `-c c2...c3` (leaves c1 deployed, clears c2 & c3 outputs!)
	mustRunHubctl(t, dir, env, "undeploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "c2...c3")
	assert.FileExists(t, filepath.Join(dir, "c1/deployed.marker"))
	assert.NoFileExists(t, filepath.Join(dir, "c2/deployed.marker"))
	assert.NoFileExists(t, filepath.Join(dir, "c3/deployed.marker"))

	outLs, _ := mustRunHubctl(t, dir, env, "state", "output", "ls", "hub.yaml.state")
	assert.Contains(t, outLs, "c1:c1.val = c1-ok")
	assert.NotContains(t, outLs, "c2:c2.val")
	assert.NotContains(t, outLs, "c3:c3.val")
}

// Test `fromStack` composition, `state param set/rm`, `state component rm`, and `--prune-state-parameters`
func TestIntegration_FromStackCompositionAndStateManagement(t *testing.T) {
	dir := t.TempDir()

	// Parent stack
	writeFile(t, filepath.Join(dir, "parent/hub.yaml"), `version: 1
kind: stack
meta: {name: base-stack}
lifecycle:
  verbs: [deploy, undeploy]
  order: [base]
parameters:
  - name: base.greeting
    value: hello
components:
  - name: base
    source: {dir: base}
`, 0644)
	writeFile(t, filepath.Join(dir, "parent/base/hub-component.yaml"), `version: 1
kind: component
meta: {name: base}
parameters:
  - {name: base.greeting, env: GREETING}
outputs:
  - {name: base.msg, fromTfVar: msg}
`, 0644)
	writeFile(t, filepath.Join(dir, "parent/base/deploy"), "#!/bin/sh -e\necho 'Outputs:'\necho \"msg = ${GREETING}-world\"\n", 0755)
	writeFile(t, filepath.Join(dir, "parent/base/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)

	// Child stack inheriting from `../parent`
	writeFile(t, filepath.Join(dir, "child/hub.yaml"), `version: 1
kind: stack
meta:
  name: child-stack
  fromStack: ../parent
lifecycle:
  verbs: [deploy, undeploy]
  order: [leaf]
parameters:
  - name: temp.obsolete
    value: drop-later
components:
  - name: leaf
    source: {dir: leaf}
`, 0644)
	writeFile(t, filepath.Join(dir, "child/leaf/hub-component.yaml"), `version: 1
kind: component
meta: {name: leaf}
parameters:
  - {name: base.msg, env: BASE_MSG}
outputs:
  - {name: leaf.echo, fromTfVar: echo_out}
`, 0644)
	writeFile(t, filepath.Join(dir, "child/leaf/deploy"), "#!/bin/sh -e\necho 'Outputs:'\necho \"echo_out = leaf:${BASE_MSG}\"\n", 0755)
	writeFile(t, filepath.Join(dir, "child/leaf/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)

	childDir := filepath.Join(dir, "child")
	mustRunHubctl(t, childDir, nil, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	mustRunHubctl(t, childDir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false")

	kvOut, _ := mustRunHubctl(t, childDir, nil, "explain", "hub.yaml.state", "--kv")
	assert.Contains(t, kvOut, "leaf:leaf.echo=leaf:hello-world")

	// Test `state param set` and `state param rm` with glob
	mustRunHubctl(t, childDir, nil, "state", "param", "set", "custom.extra=123", "hub.yaml.state")
	gotExtra, _ := mustRunHubctl(t, childDir, nil, "state", "param", "get", "custom.extra", "hub.yaml.state")
	assert.Equal(t, "123", strings.TrimSpace(gotExtra))

	mustRunHubctl(t, childDir, nil, "state", "param", "rm", "custom.*", "hub.yaml.state")
	_, _, err := runHubctl(t, childDir, nil, "state", "param", "get", "custom.extra", "hub.yaml.state")
	assert.Error(t, err)

	// Remove `temp.obsolete` from `child/hub.yaml`, re-elaborate, and deploy with `--prune-state-parameters`
	writeFile(t, filepath.Join(dir, "child/hub.yaml"), `version: 1
kind: stack
meta:
  name: child-stack
  fromStack: ../parent
lifecycle:
  verbs: [deploy, undeploy]
  order: [leaf]
components:
  - name: leaf
    source: {dir: leaf}
`, 0644)
	mustRunHubctl(t, childDir, nil, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	mustRunHubctl(t, childDir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--prune-state-parameters", "--git-outputs=false")

	_, _, err = runHubctl(t, childDir, nil, "state", "param", "get", "temp.obsolete", "hub.yaml.state")
	assert.Error(t, err, "temp.obsolete should have been pruned during deploy --prune-state-parameters")

	// Test `state component ls` and `state component rm`
	compLs, _ := mustRunHubctl(t, childDir, nil, "state", "component", "ls", "hub.yaml.state")
	assert.Contains(t, compLs, "base")
	assert.Contains(t, compLs, "leaf")
	mustRunHubctl(t, childDir, nil, "state", "component", "rm", "leaf", "hub.yaml.state")
	compLsAfter, _ := mustRunHubctl(t, childDir, nil, "state", "component", "ls", "hub.yaml.state")
	assert.NotContains(t, compLsAfter, "leaf")
}

func writeSimpleStack(t *testing.T, dir string, lifecycleExtra string, names []string, deployBody map[string]string) {
	t.Helper()
	var comps strings.Builder
	for _, n := range names {
		fmt.Fprintf(&comps, "  - name: %s\n    source: {dir: %s}\n", n, n)
	}
	writeFile(t, filepath.Join(dir, "hub.yaml"), fmt.Sprintf(`version: 1
kind: stack
meta: {name: demo}
lifecycle:
  verbs: [deploy, undeploy]
  order: [%s]
%scomponents:
%s`, strings.Join(names, ", "), lifecycleExtra, comps.String()), 0644)
	for _, n := range names {
		extra := ""
		if n == "bad" {
			extra = "lifecycle:\n  verbs: [deploy, undeploy]\n  readyConditions:\n    - url: http://127.0.0.1:1/\n      waitSeconds: 1\n"
		}
		writeFile(t, filepath.Join(dir, n, "hub-component.yaml"), fmt.Sprintf("version: 1\nkind: component\nmeta: {name: %s}\n%soutputs:\n  - {name: %s.val, fromTfVar: val}\n", n, extra, n), 0644)
		body := deployBody[n]
		if body == "" {
			body = "echo Outputs:\necho 'val = " + n + "-ok'\n"
		}
		writeFile(t, filepath.Join(dir, n, "deploy"), "#!/bin/sh\ntouch deployed.marker\n"+body, 0755)
		writeFile(t, filepath.Join(dir, n, "undeploy"), "#!/bin/sh\nrm -f deployed.marker\n", 0755)
	}
}

// A failed *optional* component must not have its ready conditions waited for
// (regression: post-hook result used to overwrite the deploy error), and later components still run.
func TestIntegration_OptionalComponentFailureSkipsReadyConditions(t *testing.T) {
	dir := t.TempDir()
	writeSimpleStack(t, dir, "  optional: [bad]\n", []string{"a", "bad", "z"},
		map[string]string{"bad": "echo boom >&2\nexit 1\n"})
	mustRunHubctl(t, dir, nil, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	start := time.Now()
	_, stderr := mustRunHubctl(t, dir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false")
	assert.NotContains(t, stderr, "ready condition failed")
	assert.Less(t, time.Since(start), 9*time.Second, "ready condition polling should not happen for a failed component")
	assert.FileExists(t, filepath.Join(dir, "z/deployed.marker"))
	out, _ := mustRunHubctl(t, dir, nil, "state", "output", "ls", "hub.yaml.state")
	assert.Contains(t, out, "a:a.val = a-ok")
	assert.Contains(t, out, "z:z.val = z-ok")
	assert.NotContains(t, out, "bad:bad.val")
}

// A failed *mandatory* component aborts with non-zero exit, later components are untouched, and state records the error.
func TestIntegration_MandatoryFailureAbortsAndRecordsState(t *testing.T) {
	dir := t.TempDir()
	writeSimpleStack(t, dir, "", []string{"a", "bad", "z"}, map[string]string{"bad": "exit 3\n"})
	mustRunHubctl(t, dir, nil, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	_, stderr, err := runHubctl(t, dir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false")
	require.Error(t, err)
	assert.Contains(t, stderr, "failed to deploy")
	assert.FileExists(t, filepath.Join(dir, "a/deployed.marker"))
	assert.NoFileExists(t, filepath.Join(dir, "z/deployed.marker"))

	files, errs := storage.Check([]string{filepath.Join(dir, "hub.yaml.state")}, "state")
	require.Empty(t, errs)
	st, err := state.ParseState(files)
	require.NoError(t, err)
	require.NotNil(t, st)
	assert.Equal(t, "error", st.Components["bad"].Status)
	assert.Equal(t, "incomplete", st.Status)
}

// -o / -l select an inclusive window of the lifecycle order; bad selections are rejected.
func TestIntegration_OffsetLimitWindowAndBadSelections(t *testing.T) {
	dir := t.TempDir()
	names := []string{"c1", "c2", "c3", "c4"}
	writeSimpleStack(t, dir, "", names, nil)
	mustRunHubctl(t, dir, nil, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	mustRunHubctl(t, dir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false")
	for _, n := range names {
		require.NoError(t, os.Remove(filepath.Join(dir, n, "deployed.marker")))
	}
	mustRunHubctl(t, dir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false", "-o", "c2", "-l", "c3")
	assert.NoFileExists(t, filepath.Join(dir, "c1/deployed.marker"))
	assert.FileExists(t, filepath.Join(dir, "c2/deployed.marker"))
	assert.FileExists(t, filepath.Join(dir, "c3/deployed.marker"))
	assert.NoFileExists(t, filepath.Join(dir, "c4/deployed.marker"))

	_, _, err := runHubctl(t, dir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-o", "c3", "-l", "c1")
	require.Error(t, err)
	_, _, err = runHubctl(t, dir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "nope")
	require.Error(t, err)
	_, stderr, err := runHubctl(t, dir, nil, "deploy", "hub.yaml.elaborate", "-n", "-c", "c1")
	require.Error(t, err)
	assert.Contains(t, stderr, "State file (-s) must be specified")
}

// `hubctl <extension>` exports $HUBCTL and $HUB so scripts can call back into hubctl.
func TestIntegration_PlainExtensionGetsHubctlEnv(t *testing.T) {
	dir := t.TempDir()
	extDir := filepath.Join(dir, "ext")
	writeFile(t, filepath.Join(extDir, "hubctl-probe"), "#!/bin/sh\necho \"H=$HUBCTL L=$HUB A=$*\"\n", 0755)
	env := map[string]string{"HUBCTL": "", "HUB": "", "HUBCTL_EXTENSIONS": extDir}
	out, _ := mustRunHubctl(t, dir, env, "ext", "probe", "--flag")
	assert.Contains(t, out, "H="+testHubctlBin)
	assert.Contains(t, out, "L="+testHubctlBin)
	assert.Contains(t, out, "A=--flag")
}
