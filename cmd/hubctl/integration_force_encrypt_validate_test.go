package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/crypto"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
)

// two-component stack: net -> app; app echoes net's output
func writeNetAppStack(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "hub.yaml"), `version: 1
kind: stack
meta: {name: forced}
lifecycle:
  verbs: [deploy, undeploy]
  order: [net, app]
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
  - {name: net.cidr, env: NET_CIDR}
outputs:
  - {name: app.info, fromTfVar: info}
`, 0644)
	writeFile(t, filepath.Join(dir, "app/deploy"), "#!/bin/sh -e\necho 'Outputs:'\necho \"info = ${NET_CIDR}\"\n", 0755)
	writeFile(t, filepath.Join(dir, "app/undeploy"), "#!/bin/sh -e\nexit 0\n", 0755)
}

func writePlainV1State(t *testing.T, path string) []byte {
	t.Helper()
	v1 := state.StateManifest{
		Version: 1, Kind: "state", Timestamp: time.Now(), Status: "deployed",
		Meta:      state.Metadata{Kind: "stack", Name: "forced"},
		Lifecycle: state.Lifecycle{Order: []string{"net", "app"}},
		StackParameters: []parameters.LockedParameter{
			{Name: "hub.stackName", Value: "forced"},
		},
		Components: map[string]*state.StateStep{
			"net": {Status: "deployed", Timestamp: time.Now(),
				CapturedOutputs: []parameters.CapturedOutput{{Component: "net", Name: "net.cidr", Value: "10.9.0.0/16"}}},
			"app": {Status: "deployed", Timestamp: time.Now(),
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "net", Name: "net.cidr", Value: "10.1.0.0/16"}, // stale cumulative copy
					{Component: "app", Name: "app.info", Value: "old"}}},
		},
	}
	b, err := yaml.Marshal(&v1)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, b, 0644)) // plain, readable v1
	return b
}

func TestIntegration_ForceMigratesV1StateWithMessageAndBackup(t *testing.T) {
	dir := t.TempDir()
	writeNetAppStack(t, dir)
	env := map[string]string{}
	mustRunHubctl(t, dir, env, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")

	statePath := filepath.Join(dir, "hub.yaml.state")
	v1Bytes := writePlainV1State(t, statePath)

	// without --force / --migrate-state: refused, state untouched
	_, stderr, err := runHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "app", "--git-outputs=false")
	require.Error(t, err)
	assert.Contains(t, stderr, "hubctl state migrate")
	after, _ := os.ReadFile(statePath)
	assert.Equal(t, v1Bytes, after)
	assert.NoFileExists(t, statePath+".v1.bak")

	// --force: migrates, explains, keeps a backup of the original
	_, stderr, err = runHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "app", "--git-outputs=false", "--force")
	require.NoError(t, err, stderr)
	assert.Contains(t, stderr, "is v1 and was migrated to v2")
	assert.Contains(t, stderr, "--force")
	assert.Contains(t, stderr, "legacy `hub` binary can no longer read it")
	assert.Contains(t, stderr, "hub.yaml.state.v1.bak")
	bak, err := os.ReadFile(statePath + ".v1.bak")
	require.NoError(t, err)
	assert.Equal(t, v1Bytes, bak, "backup holds the original v1 bytes")

	out, _ := mustRunHubctl(t, dir, env, "state", "validate", "--json", "hub.yaml.elaborate", "hub.yaml.state")
	var rep state.ValidationReport
	require.NoError(t, json.Unmarshal([]byte(out), &rep))
	assert.Equal(t, 2, rep.Version)
	assert.False(t, rep.HasErrors(), "%+v", rep.Issues)

	// the second --force run does not touch the v1 backup
	require.NoError(t, os.WriteFile(statePath+".v1.bak", []byte("sentinel"), 0600))
	mustRunHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "app", "--git-outputs=false", "--force")
	bak, _ = os.ReadFile(statePath + ".v1.bak")
	assert.Equal(t, "sentinel", string(bak))
}

func TestIntegration_MigrateStateFlagAlsoBacksUpV1(t *testing.T) {
	dir := t.TempDir()
	writeNetAppStack(t, dir)
	env := map[string]string{}
	mustRunHubctl(t, dir, env, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	statePath := filepath.Join(dir, "hub.yaml.state")
	v1Bytes := writePlainV1State(t, statePath)

	_, stderr, err := runHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "app", "--git-outputs=false", "--migrate-state")
	require.NoError(t, err, stderr)
	assert.Contains(t, stderr, "--migrate-state")
	bak, err := os.ReadFile(statePath + ".v1.bak")
	require.NoError(t, err)
	assert.Equal(t, v1Bytes, bak)
}

func TestIntegration_LocalStateEncryptedWhenKeySet(t *testing.T) {
	dir := t.TempDir()
	writeNetAppStack(t, dir)
	env := map[string]string{"HUB_CRYPTO_PASSWORD": "local-state-pw"}
	mustRunHubctl(t, dir, env, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	mustRunHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false")

	raw, err := os.ReadFile(filepath.Join(dir, "hub.yaml.state"))
	require.NoError(t, err)
	assert.True(t, crypto.IsEncryptedData(raw), "local state must be encrypted when a key is set")

	// the elaborate manifest stays readable by external tools
	elab, err := os.ReadFile(filepath.Join(dir, "hub.yaml.elaborate"))
	require.NoError(t, err)
	assert.False(t, crypto.IsEncryptedData(elab))

	// right password reads it, missing/wrong password fails
	out, _ := mustRunHubctl(t, dir, env, "explain", "hub.yaml.state", "--kv")
	assert.Contains(t, out, "app.info=10.0.0.0/16")
	_, _, err = runHubctl(t, dir, nil, "explain", "hub.yaml.state", "--kv")
	assert.Error(t, err)
	_, _, err = runHubctl(t, dir, map[string]string{"HUB_CRYPTO_PASSWORD": "nope"}, "explain", "hub.yaml.state", "--kv")
	assert.Error(t, err)

	// partial redeploy keeps working on the encrypted local file
	mustRunHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "-c", "app", "--git-outputs=false")
	raw, _ = os.ReadFile(filepath.Join(dir, "hub.yaml.state"))
	assert.True(t, crypto.IsEncryptedData(raw))
}

func TestIntegration_EncryptedFalseKeepsLocalStatePlain(t *testing.T) {
	dir := t.TempDir()
	writeNetAppStack(t, dir)
	env := map[string]string{"HUB_CRYPTO_PASSWORD": "pw"}
	mustRunHubctl(t, dir, env, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	mustRunHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false", "--encrypted=false")
	raw, err := os.ReadFile(filepath.Join(dir, "hub.yaml.state"))
	require.NoError(t, err)
	assert.False(t, crypto.IsEncryptedData(raw))
	out, _ := mustRunHubctl(t, dir, nil, "explain", "hub.yaml.state", "--kv")
	assert.Contains(t, out, "app.info=10.0.0.0/16")
}

func TestIntegration_StateValidateExitCodes(t *testing.T) {
	dir := t.TempDir()
	writeNetAppStack(t, dir)
	env := map[string]string{}
	mustRunHubctl(t, dir, env, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")
	mustRunHubctl(t, dir, env, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false")

	// healthy: exit 0 (also with the `check` alias)
	out, _ := mustRunHubctl(t, dir, env, "state", "validate", "hub.yaml.elaborate", "hub.yaml.state")
	assert.Contains(t, out, "0 error(s)")
	mustRunHubctl(t, dir, env, "state", "check", "hub.yaml.state")

	statePath := filepath.Join(dir, "hub.yaml.state")
	files, errs := storage.Check([]string{statePath}, "state")
	require.Empty(t, errs)
	st, _, err := state.ParseStateRaw(files)
	require.NoError(t, err)

	// warnings only (orphan component not in manifest): still exit 0
	st.Components["ghost"] = &state.StateStep{Status: "deployed"}
	st.Lifecycle.Order = append(st.Lifecycle.Order, "ghost")
	require.NoError(t, state.WriteState(st, files))
	out, _ = mustRunHubctl(t, dir, env, "state", "validate", "hub.yaml.elaborate", "hub.yaml.state")
	assert.Contains(t, out, "component-not-in-manifest [ghost]")
	assert.Contains(t, out, "0 error(s)")

	// errors: provides pointing to a component without state -> exit 1, JSON still printed
	st.Provides = map[string][]string{"database": {"nobody"}}
	require.NoError(t, state.WriteState(st, files))
	stdout, stderr, err := runHubctl(t, dir, env, "state", "validate", "--json", "hub.yaml.elaborate", "hub.yaml.state")
	require.Error(t, err)
	assert.Contains(t, stderr, "state validation failed")
	var rep state.ValidationReport
	require.NoError(t, json.Unmarshal([]byte(stdout), &rep))
	assert.True(t, rep.HasErrors())
	found := false
	for _, i := range rep.Issues {
		if i.Code == "provides-missing-component" && i.Component == "nobody" {
			found = true
		}
	}
	assert.True(t, found, "%+v", rep.Issues)
}
