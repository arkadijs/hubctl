package state

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func plainStorage(t *testing.T) {
	t.Helper()
	oc, oe := config.Compressed, config.Encrypted
	t.Cleanup(func() { config.Compressed, config.Encrypted = oc, oe })
	config.Compressed, config.Encrypted = false, false
}

func writeStateFile(t *testing.T, st *StateManifest) string {
	t.Helper()
	plainStorage(t)
	path := filepath.Join(t.TempDir(), "hub.yaml.state")
	files, errs := storage.Check([]string{path}, "state")
	require.Empty(t, errs)
	require.NoError(t, WriteState(st, files))
	return path
}

func readStateFile(t *testing.T, path string) *StateManifest {
	t.Helper()
	files, errs := storage.Check([]string{path}, "state")
	require.Empty(t, errs)
	st, _, err := ParseStateRaw(files)
	require.NoError(t, err)
	return st
}

func v1State() *StateManifest {
	return &StateManifest{
		Version:   StateVersionV1,
		Kind:      "state",
		Timestamp: time.Now(),
		Meta:      Metadata{Kind: "stack", Name: "demo"},
		Lifecycle: Lifecycle{Order: []string{"vpc", "db", "app"}},
		StackParameters: []parameters.LockedParameter{
			{Name: "dns.domain", Value: "example.com"},
			{Name: "password", Component: "db", Value: "s3cret"},
		},
		Components: map[string]*StateStep{
			"vpc": {Status: "deployed", Timestamp: time.Unix(100, 0), CapturedOutputs: []parameters.CapturedOutput{
				{Component: "vpc", Name: "vpc.id", Value: "vpc-1"},
			}},
			"db": {Status: "deployed", Timestamp: time.Unix(200, 0), CapturedOutputs: []parameters.CapturedOutput{
				{Component: "vpc", Name: "vpc.id", Value: "vpc-1"}, // cumulative copy
				{Component: "db", Name: "db.host", Value: "db.local"},
			}},
			"app": {Status: "deployed", Timestamp: time.Unix(300, 0), CapturedOutputs: []parameters.CapturedOutput{
				{Component: "vpc", Name: "vpc.id", Value: "vpc-STALE"}, // stale copy, owner has the truth
				{Component: "db", Name: "db.host", Value: "db.local"},
				{Component: "app", Name: "app.url", Value: "https://app"},
				{Name: "hub.components.app.git.commit", Value: "abc123"},
			}},
		},
		Provides: map[string][]string{"postgresql": {"db"}},
	}
}

func outputsOf(st *StateManifest, comp string) map[string]interface{} {
	m := map[string]interface{}{}
	if step := st.Components[comp]; step != nil {
		for _, o := range step.CapturedOutputs {
			m[o.Name] = o.Value
		}
	}
	return m
}

func TestConvertV1ToV2_OwnerSnapshotWinsAndCumulativeCopiesDropped(t *testing.T) {
	v2, report, err := ConvertV1ToV2(v1State(), nil, nil, MigrateOptions{})
	require.NoError(t, err)
	assert.Equal(t, CurrentStateVersion, v2.Version)
	assert.Nil(t, v2.CapturedOutputs)

	assert.Equal(t, map[string]interface{}{"vpc.id": "vpc-1"}, outputsOf(v2, "vpc"))
	assert.Equal(t, map[string]interface{}{"db.host": "db.local"}, outputsOf(v2, "db"))
	assert.Equal(t, map[string]interface{}{
		"app.url":                       "https://app",
		"hub.components.app.git.commit": "abc123",
	}, outputsOf(v2, "app"))
	assert.Equal(t, 2, report.KeptOutputs["app"])
	for _, comp := range []string{"vpc", "db", "app"} {
		for _, o := range v2.Components[comp].CapturedOutputs {
			assert.Equal(t, comp, o.Component, "outputs must be attributed to their owner")
		}
	}
	// input must not be mutated
	assert.Len(t, v1State().Components["app"].CapturedOutputs, 4)
}

func TestConvertV1ToV2_UndeployedAndOrphansArePruned(t *testing.T) {
	st := v1State()
	st.Components["db"].Status = "undeployed"
	st.Components["app"].CapturedOutputs = append(st.Components["app"].CapturedOutputs,
		parameters.CapturedOutput{Component: "ghost", Name: "ghost.out", Value: "x"})

	v2, report, err := ConvertV1ToV2(st, nil, nil, MigrateOptions{})
	require.NoError(t, err)
	assert.Empty(t, outputsOf(v2, "db"))
	assert.Empty(t, outputsOf(v2, "app")["db.host"])

	reasons := map[string]string{}
	for _, p := range report.PrunedOutputs {
		reasons[p.Component+"/"+p.Name] = p.Reason
	}
	assert.Equal(t, "undeployed-component", reasons["db/db.host"])
	assert.Equal(t, "orphan-component", reasons["ghost/ghost.out"])
}

func TestConvertV1ToV2_UnattributedOutputsHeuristicsAndKeepUnmatched(t *testing.T) {
	build := func() *StateManifest {
		st := v1State()
		st.Components["app"].CapturedOutputs = []parameters.CapturedOutput{
			{Name: "app.url", Value: "https://app"},      // name prefix == component name
			{Name: "mystery", Value: "42"},               // seen first in app => chronological attribution
			{Name: "db.host", Component: "db", Value: 1}, // attributed
		}
		// legacy top-level snapshot entry no component ever produced
		st.CapturedOutputs = []parameters.CapturedOutput{{Name: "mystery", Value: "42"}}
		st.Components["app"].CapturedOutputs = st.Components["app"].CapturedOutputs[:1]
		st.Components["app"].CapturedOutputs[0].Name = "app.url"
		return st
	}
	v2, report, err := ConvertV1ToV2(build(), nil, nil, MigrateOptions{})
	require.NoError(t, err)
	assert.Equal(t, "https://app", outputsOf(v2, "app")["app.url"])
	assert.NotContains(t, outputsOf(v2, "app"), "mystery")
	found := false
	for _, p := range report.PrunedOutputs {
		if p.Name == "mystery" {
			assert.Equal(t, "unmatched-unattributed", p.Reason)
			found = true
		}
	}
	assert.True(t, found)

	// --keep-unmatched only rescues outputs observed in a component snapshot, not the global one
	v2, _, err = ConvertV1ToV2(build(), nil, nil, MigrateOptions{KeepUnmatched: true})
	require.NoError(t, err)
	assert.NotContains(t, outputsOf(v2, "app"), "mystery")

	st := build()
	st.CapturedOutputs = nil
	st.Components["app"].CapturedOutputs = []parameters.CapturedOutput{{Name: "app.url", Value: "https://app"}, {Name: "mystery", Value: "42"}}
	v2, _, err = ConvertV1ToV2(st, nil, nil, MigrateOptions{})
	require.NoError(t, err)
	assert.Equal(t, "42", outputsOf(v2, "app")["mystery"], "first appearance along lifecycle order attributes it")
}

func TestConvertV1ToV2_StackManifestPrunesStaleAndUndeclaredOutputs(t *testing.T) {
	st := v1State()
	st.Components["db"].CapturedOutputs = append(st.Components["db"].CapturedOutputs,
		parameters.CapturedOutput{Component: "db", Name: "db.removed", Value: "old"})

	stack := &manifest.Manifest{
		Meta: manifest.Metadata{Kind: "stack", Name: "demo"},
		Components: []manifest.ComponentRef{
			{Name: "vpc"}, {Name: "db"}, // `app` removed from the stack
		},
	}
	cms := []manifest.Manifest{
		{Meta: manifest.Metadata{Kind: "component", Name: "vpc"}, Outputs: []manifest.Output{{Name: "vpc.id"}}},
		{Meta: manifest.Metadata{Kind: "component", Name: "db"}, Outputs: []manifest.Output{{Name: "db.host"}}},
	}
	v2, report, err := ConvertV1ToV2(st, stack, cms, MigrateOptions{})
	require.NoError(t, err)
	assert.NotContains(t, v2.Components, "app")
	assert.Equal(t, []string{"app"}, report.PrunedComponents)
	assert.Equal(t, map[string]interface{}{"db.host": "db.local"}, outputsOf(v2, "db"))

	v2, _, err = ConvertV1ToV2(st, stack, cms, MigrateOptions{KeepUndeclared: true})
	require.NoError(t, err)
	assert.Contains(t, outputsOf(v2, "db"), "db.removed")
}

// Regression: candidate producers were gathered by ranging over a map, so ambiguous names were
// attributed to a random component from run to run.
func TestConvertV1ToV2_AmbiguousOutputAttributionIsDeterministic(t *testing.T) {
	mk := func() (*StateManifest, *manifest.Manifest, []manifest.Manifest) {
		st := &StateManifest{
			Version:   StateVersionV1,
			Kind:      "state",
			Lifecycle: Lifecycle{Order: []string{"a", "b", "c", "d"}},
			Components: map[string]*StateStep{
				"a": {Status: "deployed"},
				"b": {Status: "deployed", RawOutputs: []parameters.RawOutput{{Name: "shared_out", Value: "r"}}},
				"c": {Status: "deployed", RawOutputs: []parameters.RawOutput{{Name: "shared_out", Value: "r"}}},
				"d": {Status: "deployed"},
			},
			CapturedOutputs: []parameters.CapturedOutput{{Name: "shared.out", Value: "v"}},
		}
		stack := &manifest.Manifest{Components: []manifest.ComponentRef{{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "d"}}}
		var cms []manifest.Manifest
		for _, n := range []string{"a", "b", "c", "d"} {
			cms = append(cms, manifest.Manifest{Meta: manifest.Metadata{Kind: "component", Name: n},
				Outputs: []manifest.Output{{Name: "shared.out"}}})
		}
		return st, stack, cms
	}
	for i := 0; i < 40; i++ {
		st, stack, cms := mk()
		v2, _, err := ConvertV1ToV2(st, stack, cms, MigrateOptions{})
		require.NoError(t, err)
		require.Contains(t, outputsOf(v2, "b"), "shared.out", "iteration %d: first raw-output match in lifecycle order must win", i)
		for _, other := range []string{"a", "c", "d"} {
			require.Empty(t, outputsOf(v2, other), "iteration %d", i)
		}
	}
}

func TestConvertV1ToV2_V2PassThroughAndNil(t *testing.T) {
	_, _, err := ConvertV1ToV2(nil, nil, nil, MigrateOptions{})
	assert.Error(t, err)

	st := &StateManifest{Version: CurrentStateVersion, Kind: "state", Components: map[string]*StateStep{
		"x": {Meta: ComponentMetadata{Origin: "orig", Kind: "k"}, CapturedOutputs: []parameters.CapturedOutput{{Name: "o", Value: 1}}},
	}}
	v2, report, err := ConvertV1ToV2(st, nil, nil, MigrateOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, report.KeptOutputs["x"])
	assert.Equal(t, "x", v2.Components["x"].CapturedOutputs[0].Component)
	assert.Equal(t, "orig", v2.Components["x"].CapturedOutputs[0].ComponentOrigin)
}

func TestMigrateStateFiles_BackupAndIdempotence(t *testing.T) {
	path := writeStateFile(t, v1State())
	original, err := os.ReadFile(path)
	require.NoError(t, err)

	report, err := MigrateStateFiles(nil, []string{path}, nil, MigrateOptions{}, true, true)
	require.NoError(t, err)
	assert.Equal(t, StateVersionV1, report.FromVersion)
	assert.Equal(t, StateVersionV1, readStateFile(t, path).Version, "dry run must not write")
	assert.NoFileExists(t, path+".v1.bak")

	_, err = MigrateStateFiles(nil, []string{path}, nil, MigrateOptions{}, false, true)
	require.NoError(t, err)
	assert.Equal(t, CurrentStateVersion, readStateFile(t, path).Version)
	bak, err := os.ReadFile(path + ".v1.bak")
	require.NoError(t, err)
	assert.Equal(t, original, bak)

	// Regression: a second `migrate --backup` used to replace the v1 backup with v2 content.
	_, err = MigrateStateFiles(nil, []string{path}, nil, MigrateOptions{}, false, true)
	require.NoError(t, err)
	bak2, err := os.ReadFile(path + ".v1.bak")
	require.NoError(t, err)
	assert.Equal(t, original, bak2, "v1 backup must survive repeated migrate")
}

func TestMigrateStateFiles_OutputPathLeavesSourceUntouched(t *testing.T) {
	path := writeStateFile(t, v1State())
	out := filepath.Join(t.TempDir(), "v2.state")
	_, err := MigrateStateFiles(nil, []string{path}, []string{out}, MigrateOptions{}, false, false)
	require.NoError(t, err)
	assert.Equal(t, StateVersionV1, readStateFile(t, path).Version)
	assert.Equal(t, CurrentStateVersion, readStateFile(t, out).Version)
}

func TestParseState_RejectsBadKindAndVersion(t *testing.T) {
	plainStorage(t)
	dir := t.TempDir()
	for name, doc := range map[string]string{
		"kind":    "version: 2\nkind: stack\n",
		"version": "version: 9\nkind: state\n",
		"garbage": "{{{",
	} {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(doc), 0600))
		files, errs := storage.Check([]string{p}, "state")
		require.Empty(t, errs)
		_, err := ParseState(files)
		assert.Error(t, err, name)
	}
}

func TestParseState_V1IsConvertedInMemoryOnly(t *testing.T) {
	path := writeStateFile(t, v1State())
	files, _ := storage.Check([]string{path}, "state")
	st, err := ParseState(files)
	require.NoError(t, err)
	assert.Equal(t, CurrentStateVersion, st.Version)
	assert.Equal(t, StateVersionV1, readStateFile(t, path).Version)
}

// The caller keeps mutating the manifest after handing it to the writer; `go test -race`
// used to flag the writer goroutine marshalling it concurrently.
func TestInitWriterSnapshotsManifest(t *testing.T) {
	plainStorage(t)
	path := filepath.Join(t.TempDir(), "hub.yaml.state")
	files, errs := storage.Check([]string{path}, "state")
	require.Empty(t, errs)

	update := InitWriter(files)
	step := &StateStep{Message: "m"}
	st := &StateManifest{Version: CurrentStateVersion, Components: map[string]*StateStep{"c": step}}
	update(st)
	update("sync")
	for i := 0; i < 200; i++ {
		st.Status = "deploying"
		step.CapturedOutputs = append(step.CapturedOutputs, parameters.CapturedOutput{Name: "o", Value: i})
		update(st)
	}
	st.Status = "deployed"
	update(st)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); update("sync") }()
	wg.Wait()
	update("done")
	time.Sleep(200 * time.Millisecond)

	got := readStateFile(t, path)
	assert.Equal(t, "deployed", got.Status)
	assert.Len(t, got.Components["c"].CapturedOutputs, 200)
}

func TestMatchesParamSelector(t *testing.T) {
	p := func(name, comp string) parameters.LockedParameter {
		return parameters.LockedParameter{Name: name, Component: comp}
	}
	cases := []struct {
		sel  string
		p    parameters.LockedParameter
		want bool
	}{
		{"db", p("db", ""), true},
		{"db", p("db", "app"), true},
		{"db|app", p("db", "app"), true},
		{"db|other", p("db", "app"), false},
		{"db", p("dbPassword", ""), false}, // used to match via prefix
		{"db", p("db.host", ""), false},
		{"db.*", p("db.host", ""), true},
		{"db*", p("dbPassword", ""), true},
		{"x", p("db", ""), false},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, matchesParamSelector(c.p, []string{c.sel}), "%s vs %s|%s", c.sel, c.p.Name, c.p.Component)
	}
}

func TestMergeStateParameters_Semantics(t *testing.T) {
	cur := parameters.LockedParameters{
		"kept":  {Name: "kept", Value: "current"},
		"empty": {Name: "empty", Value: ""},
	}
	fromState := []parameters.LockedParameter{
		{Name: "kept", Value: "old"},
		{Name: "empty", Value: "filled"},
		{Name: "stuck", Value: "legacy"},
		{Name: "hub.deploymentId", Value: "uuid"},
		{Name: "reset-me", Value: "r"},
	}

	merged := parameters.LockedParameters{}
	for k, v := range cur {
		merged[k] = v
	}
	mergeStateParameters(merged, fromState, false, []string{"reset-me"})
	assert.Equal(t, "current", merged["kept"].Value, "current manifest value wins")
	assert.Equal(t, "filled", merged["empty"].Value, "empty current value is replaced from state")
	assert.Contains(t, merged, "stuck", "collaborative merge keeps parameters absent from manifest")
	assert.NotContains(t, merged, "reset-me")

	pruned := parameters.LockedParameters{"kept": cur["kept"]}
	mergeStateParameters(pruned, fromState, true, nil)
	assert.NotContains(t, pruned, "stuck", "--prune-state-parameters drops undeclared")
	assert.Contains(t, pruned, "hub.deploymentId", "hub.* parameters are never pruned")
}

func TestMergeStateProvidesDedupAndNoAliasing(t *testing.T) {
	live := map[string][]string{"postgresql": {"db"}}
	saved := map[string][]string{"postgresql": {"db", "db2"}, "kubernetes": {"k8s"}}
	mergeStateProvides(live, saved)
	assert.Equal(t, []string{"db", "db2"}, live["postgresql"])
	live["kubernetes"][0] = "changed"
	assert.Equal(t, "k8s", saved["kubernetes"][0], "merge must copy, not alias, state slices")
}

func TestUpdateStateAndClearComponentOutputs(t *testing.T) {
	st := UpdateState(nil, "db", parameters.LockedParameters{"p": {Name: "p", Value: "v"}}, nil,
		parameters.RawOutputs{"host": "h"},
		parameters.CapturedOutputs{"db:db.host": {Name: "db.host", Component: "other", Value: "h"}},
		[]manifest.Output{{Name: "db.host", Value: "${db.host}"}},
		map[string][]string{"postgresql": {"db"}}, false)
	st.Lifecycle.Order = []string{"db"}
	require.Contains(t, st.Components, "db")
	assert.Equal(t, "db", st.Components["db"].CapturedOutputs[0].Component, "outputs are normalized to their owner")
	assert.Nil(t, st.CapturedOutputs)
	assert.Equal(t, CurrentStateVersion, st.Version)

	st = ClearComponentOutputs(st, "db", parameters.LockedParameters{}, []manifest.Output{{Name: "db.host", Value: "${db.host}"}}, nil)
	assert.Empty(t, st.Components["db"].CapturedOutputs)
	assert.Empty(t, st.Components["db"].RawOutputs)
	assert.Empty(t, st.Provides)
}

func TestUpdateOperationPhasesAndLogs(t *testing.T) {
	st := &StateManifest{}
	st = UpdateOperation(st, "op1", "deploy", "inprogress", map[string]interface{}{"k": "v"})
	st = UpdatePhase(st, "op1", "phase", "start")
	st = UpdatePhase(st, "op1", "phase", "done")
	st = AppendOperationLog(st, "op1", "line1")
	st = AppendOperationLog(st, "op1", "line2")
	st = UpdateOperation(st, "op1", "deploy", "success", nil)

	require.Len(t, st.Operations, 1)
	op := st.Operations[0]
	assert.Equal(t, "success", op.Status)
	assert.Equal(t, map[string]interface{}{"k": "v"}, op.Options, "options survive status update")
	assert.Equal(t, "line1\nline2", op.Logs)
	assert.Equal(t, []LifecyclePhase{{Phase: "phase", Status: "done"}}, op.Phases)

	// unknown op id is tolerated
	st = AppendOperationLog(st, "nope", "x")
	st = UpdatePhase(st, "nope", "p", "s")
	assert.Len(t, st.Operations, 1)
}

func v2StateForEdit() *StateManifest {
	return &StateManifest{
		Version:   CurrentStateVersion,
		Kind:      "state",
		Lifecycle: Lifecycle{Order: []string{"db", "app"}},
		StackParameters: []parameters.LockedParameter{
			{Name: "legacy.flag", Value: "1"},
			{Name: "dns.domain", Value: "example.com"},
			{Name: "password", Component: "db", Value: "pw"},
			{Name: "hub.deploymentId", Value: "uuid"},
		},
		StackOutputs: []parameters.ExpandedOutput{{Name: "db:db.host", Value: "h"}, {Name: "url", Value: "u"}},
		Provides:     map[string][]string{"postgresql": {"db"}},
		Components: map[string]*StateStep{
			"db": {Status: "deployed", Parameters: []parameters.LockedParameter{{Name: "size", Value: "s"}},
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "db", Name: "db.host", Value: "h"},
					{Component: "db", Name: "db.port", Value: 5432},
				}},
			"app": {Status: "deployed", CapturedOutputs: []parameters.CapturedOutput{{Component: "app", Name: "app.url", Value: "u"}}},
		},
	}
}

func TestSetAndGetStateParameters(t *testing.T) {
	path := writeStateFile(t, v2StateForEdit())

	_, err := SetStateParameters([]string{path}, []string{"empty=", "legacy.flag=2", "token|db=t"}, "", "TOKEN_ENV", false)
	require.NoError(t, err)

	v, ok, err := GetStateParameter([]string{path}, "empty", "")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "", v, "explicit empty value must be storable")

	v, _, _ = GetStateParameter([]string{path}, "legacy.flag", "")
	assert.Equal(t, "2", v)
	v, ok, _ = GetStateParameter([]string{path}, "token", "db")
	assert.True(t, ok)
	assert.Equal(t, "t", v)
	_, ok, _ = GetStateParameter([]string{path}, "absent", "")
	assert.False(t, ok)

	_, err = SetStateParameters([]string{path}, []string{"no-equals-sign"}, "", "", false)
	assert.Error(t, err)
	_, err = SetStateParameters([]string{path}, []string{"=v"}, "", "", false)
	assert.Error(t, err)

	// dry-run does not write
	_, err = SetStateParameters([]string{path}, []string{"dry=1"}, "", "", true)
	require.NoError(t, err)
	_, ok, _ = GetStateParameter([]string{path}, "dry", "")
	assert.False(t, ok)
}

func TestSetStateParameterKeepsPreviousEnvBinding(t *testing.T) {
	st := v2StateForEdit()
	st.StackParameters[1].Env = "DOMAIN"
	path := writeStateFile(t, st)
	_, err := SetStateParameters([]string{path}, []string{"dns.domain=other.com"}, "", "", false)
	require.NoError(t, err)
	for _, p := range readStateFile(t, path).StackParameters {
		if p.Name == "dns.domain" {
			assert.Equal(t, "DOMAIN", p.Env)
			assert.Equal(t, "other.com", p.Value)
		}
	}
}

func TestRemoveStateParameters(t *testing.T) {
	path := writeStateFile(t, v2StateForEdit())

	removed, err := RemoveStateParameters([]string{path}, []string{"legacy.*"}, "", false, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"legacy.flag"}, removed)
	assert.Len(t, readStateFile(t, path).StackParameters, 4, "dry run")

	// without --component only global params are matched
	removed, err = RemoveStateParameters([]string{path}, []string{"password"}, "", false, false)
	require.NoError(t, err)
	assert.Empty(t, removed)

	removed, err = RemoveStateParameters([]string{path}, []string{"password", "size"}, "db", false, false)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"password|db", "size|db"}, removed)
	got := readStateFile(t, path)
	assert.Empty(t, got.Components["db"].Parameters)
	for _, p := range got.StackParameters {
		assert.NotEqual(t, "password", p.Name)
	}

	removed, err = RemoveStateParameters([]string{path}, []string{"dns.domain|"}, "", true, false)
	require.NoError(t, err)
	_ = removed
}

func TestRemoveStateOutputsAndComponents(t *testing.T) {
	path := writeStateFile(t, v2StateForEdit())

	removed, err := RemoveStateOutputs([]string{path}, []string{"db.port", "url"}, "", false)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"db:db.port", "stack:url"}, removed)
	got := readStateFile(t, path)
	assert.Len(t, got.Components["db"].CapturedOutputs, 1)
	assert.Len(t, got.StackOutputs, 1)

	removed, err = RemoveStateOutputs([]string{path}, []string{"app:app.url"}, "app", false)
	require.NoError(t, err)
	assert.Equal(t, []string{"app:app.url"}, removed)

	removed, err = RemoveStateComponents([]string{path}, []string{"db", "missing"}, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"db"}, removed)
	got = readStateFile(t, path)
	assert.NotContains(t, got.Components, "db")
	assert.Equal(t, []string{"app"}, got.Lifecycle.Order)
	assert.NotContains(t, got.Provides, "postgresql")
	for _, p := range got.StackParameters {
		assert.NotEqual(t, "db", p.Component)
	}
	for _, o := range got.StackOutputs {
		assert.NotContains(t, o.Name, "db:")
	}
}

func TestListStateParametersMasksSecretsAndSorts(t *testing.T) {
	st := v2StateForEdit()
	st.StackParameters = append(st.StackParameters, parameters.LockedParameter{Name: "api.token", Value: "tok"}, parameters.LockedParameter{Name: "db.password", Value: "pw"})
	path := writeStateFile(t, st)
	entries, err := ListStateParameters([]string{path}, nil, "", false)
	require.NoError(t, err)
	for i := 1; i < len(entries); i++ {
		assert.LessOrEqual(t, entries[i-1].QName, entries[i].QName)
	}
	for _, e := range entries {
		if e.Name == "api.token" || e.Name == "db.password" {
			assert.Equal(t, "(masked)", e.Value)
		}
	}
	db, err := ListStateParameters([]string{path}, nil, "db", false)
	require.NoError(t, err)
	assert.Len(t, db, 1)
}

func TestIsObsoleteStackParam(t *testing.T) {
	exact := map[string]bool{"dns.domain": true, "password|db": true}
	plain := map[string]bool{"dns.domain": true}
	p := func(n, c string) parameters.LockedParameter { return parameters.LockedParameter{Name: n, Component: c} }
	assert.False(t, isObsoleteStackParam(p("legacy", ""), nil, nil), "no manifest => nothing is obsolete")
	assert.False(t, isObsoleteStackParam(p("hub.deploymentId", ""), exact, plain))
	assert.False(t, isObsoleteStackParam(p("dns.domain", ""), exact, plain))
	assert.False(t, isObsoleteStackParam(p("password", "db"), exact, plain))
	assert.True(t, isObsoleteStackParam(p("password", "other"), exact, plain))
	assert.True(t, isObsoleteStackParam(p("legacy", ""), exact, plain))
}

func TestFormatExplainedKVAndShell(t *testing.T) {
	ex := &ExplainedState{
		StackParameters: map[string]string{"dns.domain": "it's.com"},
		StackOutputs:    map[string]string{"url": "multi\nline"},
		Components: map[string]ExplainedComponent{
			"db": {Outputs: map[string]string{"db.host": "h"}},
		},
	}
	kv := string(formatExplainedKV(ex, "", false))
	assert.Equal(t, "db:db.host=h\ndns.domain=it's.com\nurl=multi\\nline\n", kv)
	sh := string(formatExplainedKV(ex, "", true))
	assert.Contains(t, sh, `export DNS_DOMAIN='it'\''s.com'`)
	assert.Contains(t, sh, "export DB_DB_HOST='h'")

	assert.Equal(t, "_1ABC", toShellVarName("1abc"))
	assert.Equal(t, "HUBCTL_VAR", toShellVarName("..."))
}

func TestVisibleComponentOutputsHidesGitOutputsInV2(t *testing.T) {
	outs := []parameters.CapturedOutput{
		{Component: "a", Name: "x", Value: 1},
		{Component: "a", Name: "hub.components.a.git.commit", Value: "c"},
	}
	vis := VisibleComponentOutputs(outs, nil, true)
	require.Len(t, vis, 1)
	assert.Equal(t, "x", vis[0].Name)
}

func TestStateYamlRoundTripV2OmitsGlobalOutputs(t *testing.T) {
	st := v2StateForEdit()
	st.CapturedOutputs = []parameters.CapturedOutput{{Name: "leak", Value: 1}}
	b, err := marshalState(st)
	require.NoError(t, err)
	var back map[string]interface{}
	require.NoError(t, yaml.Unmarshal(b, &back))
	assert.NotContains(t, back, "capturedOutputs")
	assert.Equal(t, "state", back["kind"])
}
