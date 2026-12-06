package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
)

func codes(rep *ValidationReport, level string) []string {
	var out []string
	for _, i := range rep.Issues {
		if i.Level == level {
			out = append(out, i.Code+":"+i.Component)
		}
	}
	return out
}

func healthyV2() *StateManifest {
	return &StateManifest{
		Version: 2, Kind: "state", Status: "deployed", Timestamp: time.Now(),
		Lifecycle: Lifecycle{Order: []string{"net", "app"}},
		Components: map[string]*StateStep{
			"net": {Status: "deployed", CapturedOutputs: []parameters.CapturedOutput{{Component: "net", Name: "net.cidr", Value: "10.0.0.0/16"}}},
			"app": {Status: "deployed", CapturedOutputs: []parameters.CapturedOutput{{Component: "app", Name: "app.url", Value: "http://x"}}},
		},
		StackOutputs: []parameters.ExpandedOutput{{Name: "stack.cidr", Value: "10.0.0.0/16"}},
		Provides:     map[string][]string{"network": {"net"}, "platform-thing": {"*platform*"}},
	}
}

func stackFor(order ...string) *manifest.Manifest {
	m := &manifest.Manifest{}
	m.Lifecycle.Order = order
	m.Outputs = []manifest.Output{{Name: "stack.cidr", Value: "${net.cidr}"}}
	return m
}

func TestValidateHealthyState(t *testing.T) {
	rep := ValidateState(healthyV2(), stackFor("net", "app"))
	assert.Empty(t, rep.Issues, "%+v", rep.Issues)
	assert.False(t, rep.HasErrors())
	assert.True(t, rep.ManifestChecked)

	// without manifest: still fine, and flagged as not checked
	rep = ValidateState(healthyV2(), nil)
	assert.Empty(t, rep.Issues)
	assert.False(t, rep.ManifestChecked)
}

func TestValidateV1IsOnlyWarned(t *testing.T) {
	st := healthyV2()
	st.Version = 1
	st.CapturedOutputs = []parameters.CapturedOutput{{Name: "a", Value: "b"}}
	rep := ValidateState(st, nil)
	assert.False(t, rep.HasErrors())
	assert.Contains(t, codes(rep, LevelWarning), "v1-format:")
	assert.Contains(t, codes(rep, LevelInfo), "v1-global-outputs:")
}

func TestValidateV2TopLevelOutputs(t *testing.T) {
	st := healthyV2()
	st.CapturedOutputs = []parameters.CapturedOutput{{Name: "a", Value: "b"}}
	rep := ValidateState(st, nil)
	assert.Contains(t, codes(rep, LevelWarning), "v2-global-outputs:")
}

func TestValidateOrderProblems(t *testing.T) {
	st := healthyV2()
	st.Lifecycle.Order = []string{"net", "net", "ghost", ""}
	rep := ValidateState(st, nil)
	errs := codes(rep, LevelError)
	assert.Contains(t, errs, "order-duplicate:net")
	assert.Contains(t, errs, "order-empty-entry:")
	warns := codes(rep, LevelWarning)
	assert.Contains(t, warns, "order-unknown-component:ghost")
	assert.Contains(t, warns, "component-not-in-order:app")
	assert.True(t, rep.HasErrors())

	st = healthyV2()
	st.Lifecycle.Order = nil
	assert.Contains(t, codes(ValidateState(st, nil), LevelError), "order-missing:")
}

func TestValidateManifestMismatch(t *testing.T) {
	st := healthyV2()
	rep := ValidateState(st, stackFor("net", "cache"))
	assert.Contains(t, codes(rep, LevelWarning), "component-not-in-manifest:app")
	assert.Contains(t, codes(rep, LevelInfo), "component-not-in-state:cache")
	assert.Contains(t, codes(rep, LevelInfo), "order-not-in-manifest:app")
	assert.False(t, rep.HasErrors(), "orphans are warnings, not errors")
}

func TestValidateOutputOwnership(t *testing.T) {
	st := healthyV2()
	st.Components["app"].CapturedOutputs = append(st.Components["app"].CapturedOutputs,
		parameters.CapturedOutput{Component: "net", Name: "net.cidr", Value: "stale-copy"})
	rep := ValidateState(st, nil)
	assert.Contains(t, codes(rep, LevelError), "output-wrong-owner:app")

	st = healthyV2()
	st.Components["net"].Status = "undeployed"
	st.Status = "incomplete"
	assert.Contains(t, codes(ValidateState(st, nil), LevelWarning), "undeployed-with-outputs:net")

	st = healthyV2()
	st.Components["net"].CapturedOutputs = append(st.Components["net"].CapturedOutputs,
		parameters.CapturedOutput{Component: "net", Name: "net.cidr", Value: "dup"})
	assert.Contains(t, codes(ValidateState(st, nil), LevelWarning), "output-duplicate:net")
}

func TestValidateStackOutputsRecomputation(t *testing.T) {
	st := healthyV2()
	st.StackOutputs = []parameters.ExpandedOutput{{Name: "stack.cidr", Value: "192.168.0.0/16"}}
	rep := ValidateState(st, stackFor("net", "app"))
	assert.Contains(t, codes(rep, LevelWarning), "stack-output-stale:")

	st = healthyV2()
	st.StackOutputs = nil
	assert.Contains(t, codes(ValidateState(st, stackFor("net", "app")), LevelWarning), "stack-output-missing:")

	st = healthyV2()
	st.StackOutputs = append(st.StackOutputs, parameters.ExpandedOutput{Name: "stack.old", Value: "x"})
	assert.Contains(t, codes(ValidateState(st, stackFor("net", "app")), LevelWarning), "stack-output-undeclared:")

	// without the manifest nothing can be said about stack outputs
	st = healthyV2()
	st.StackOutputs = []parameters.ExpandedOutput{{Name: "stack.cidr", Value: "garbage"}}
	assert.Empty(t, ValidateState(st, nil).Issues)
}

func TestValidateProvides(t *testing.T) {
	st := healthyV2()
	st.Provides["db"] = []string{"ghost"}
	st.Components["app"].Status = "undeployed"
	st.Components["app"].CapturedOutputs = nil
	st.Provides["web"] = []string{"app"}
	st.Status = "incomplete"
	rep := ValidateState(st, nil)
	assert.Contains(t, codes(rep, LevelError), "provides-missing-component:ghost")
	assert.Contains(t, codes(rep, LevelWarning), "provides-undeployed-component:app")
	// pseudo providers are never flagged
	for _, i := range rep.Issues {
		assert.NotContains(t, i.Message, "*platform*")
	}
}

func TestValidateStatuses(t *testing.T) {
	st := healthyV2()
	st.Components["app"].Status = "error"
	assert.Contains(t, codes(ValidateState(st, nil), LevelError), "status-inconsistent:")

	st = healthyV2()
	st.Status = "undeployed"
	assert.Contains(t, codes(ValidateState(st, nil), LevelError), "status-inconsistent:")

	st = healthyV2()
	st.Status = "incomplete"
	st.Components["app"].Status = "error"
	assert.False(t, ValidateState(st, nil).HasErrors(), "an incomplete stack with an errored component is consistent")

	st = healthyV2()
	st.Status = "weird"
	st.Components["net"].Status = "weirder"
	w := codes(ValidateState(st, nil), LevelWarning)
	assert.Contains(t, w, "unknown-stack-status:")
	assert.Contains(t, w, "unknown-component-status:net")

	st = healthyV2()
	st.Operations = []LifecycleOperation{{Id: "1", Operation: "deploy", Status: "in-progress"}}
	assert.Contains(t, codes(ValidateState(st, nil), LevelWarning), "operation-in-progress:")
}

func TestValidateIssuesSortedBySeverity(t *testing.T) {
	st := healthyV2()
	st.Lifecycle.Order = []string{"net", "net", "app"}
	st.Status = "weird"
	rep := ValidateState(st, stackFor("net"))
	require.GreaterOrEqual(t, len(rep.Issues), 3)
	last := -1
	for _, i := range rep.Issues {
		r := levelRank(i.Level)
		assert.GreaterOrEqual(t, r, last)
		last = r
	}
}

func TestValidateStateFilesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hub.yaml.state")
	require.NoError(t, os.WriteFile(path, []byte("version: 2\nkind: state\nstatus: deployed\n"+
		"lifecycle:\n  order: [a]\ncomponents:\n  a:\n    status: deployed\n"), 0644))
	rep, err := ValidateStateFiles(nil, []string{path})
	require.NoError(t, err)
	assert.False(t, rep.HasErrors())

	_, err = ValidateStateFiles(nil, []string{filepath.Join(dir, "missing")})
	assert.Error(t, err)
}

// Regression: every status update used to reset the operation's start timestamp.
func TestUpdateOperationKeepsStartTimestampAndInitiator(t *testing.T) {
	t.Setenv("USER", "alice")
	st := &StateManifest{}
	st = UpdateOperation(st, "op-1", "deploy", "in-progress", map[string]interface{}{"args": []string{"x"}})
	require.Len(t, st.Operations, 1)
	started := st.Operations[0].Timestamp
	require.False(t, started.IsZero())

	time.Sleep(15 * time.Millisecond)
	t.Setenv("USER", "bob")
	st = AppendOperationLog(st, "op-1", "log line")
	st = UpdateOperation(st, "op-1", "deploy", "success", nil)

	require.Len(t, st.Operations, 1)
	op := st.Operations[0]
	assert.Equal(t, "success", op.Status)
	assert.True(t, op.Timestamp.Equal(started), "start timestamp must survive status updates")
	assert.Equal(t, "alice", op.Initiator, "original initiator is kept")
	assert.Equal(t, "log line", op.Logs)
	assert.Equal(t, []string{"x"}, op.Options["args"], "options are kept when not replaced")
}
