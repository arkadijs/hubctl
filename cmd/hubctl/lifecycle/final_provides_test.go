package lifecycle

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
)

func stateWith(statuses map[string]string) *state.StateManifest {
	st := &state.StateManifest{Components: map[string]*state.StateStep{}}
	for name, status := range statuses {
		st.Components[name] = &state.StateStep{Status: status}
	}
	return st
}

func selecting(names ...string) func(int, string) bool {
	return func(_ int, name string) bool {
		for _, n := range names {
			if n == name {
				return false
			}
		}
		return true // skip
	}
}

func TestIsFinalOfRun(t *testing.T) {
	order := []string{"vpc", "db", "cache", "app"}
	allDeployed := stateWith(map[string]string{"vpc": "deployed", "db": "deployed", "cache": "deployed", "app": "deployed"})
	noneDeployed := stateWith(nil)

	// full run: only the very last component is final
	all := selecting(order...)
	for i, want := range []bool{false, false, false, true} {
		assert.Equal(t, want, isFinalOfRun(order, i, all, noneDeployed), "full run, index %d", i)
	}

	// `-c db` with everything after already deployed: db is final -> stack outputs are expected
	assert.True(t, isFinalOfRun(order, 1, selecting("db"), allDeployed))
	// `-c db` but downstream never deployed: outputs of cache/app legitimately don't exist yet
	assert.False(t, isFinalOfRun(order, 1, selecting("db"), stateWith(map[string]string{"vpc": "deployed", "db": "deployed"})))
	// `-c db,cache`: db is not the last selected one, cache is
	assert.False(t, isFinalOfRun(order, 1, selecting("db", "cache"), allDeployed))
	assert.True(t, isFinalOfRun(order, 2, selecting("db", "cache"), allDeployed))
	// `-c app` (last component) is always final
	assert.True(t, isFinalOfRun(order, 3, selecting("app"), noneDeployed))
	// undeployed downstream component does not count as deployed
	assert.False(t, isFinalOfRun(order, 1, selecting("db"),
		stateWith(map[string]string{"cache": "undeployed", "app": "deployed"})))
	// nil state
	assert.False(t, isFinalOfRun(order, 1, selecting("db"), nil))
	assert.True(t, isFinalOfRun(order, 3, selecting("app"), nil))
}

func TestMergeProvidesReportsMissingKubernetesOutputsButRecords(t *testing.T) {
	provides := map[string][]string{}
	err := mergeProvides(provides, "k8s", []string{"kubernetes", "other"}, parameters.CapturedOutputs{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kubernetes.api.endpoint")
	// provides are recorded regardless, so --force can proceed
	assert.Equal(t, []string{"k8s"}, provides["kubernetes"])
	assert.Equal(t, []string{"k8s"}, provides["other"])
}

func TestMergeProvidesOK(t *testing.T) {
	t.Setenv("HUB_STACK_NAME", "demo")
	outs := parameters.CapturedOutputs{}
	for _, o := range []parameters.CapturedOutput{
		{Component: "k8s", Name: "kubernetes.api.endpoint", Value: "https://x"},
	} {
		outs[o.QName()] = o
	}
	provides := map[string][]string{"kubernetes": {"other"}}
	require.NoError(t, mergeProvides(provides, "k8s", []string{"kubernetes"}, outs))
	require.NoError(t, mergeProvides(provides, "k8s", []string{"kubernetes"}, outs)) // re-deploy: no duplicates
	assert.Equal(t, []string{"other", "k8s"}, provides["kubernetes"])
}

func TestMergeProvidesNeedsDomainOrName(t *testing.T) {
	for _, k := range []string{"HUB_DOMAIN_NAME", "DOMAIN_NAME", "HUB_STACK_NAME", "STACK_NAME"} {
		t.Setenv(k, "")
	}
	outs := parameters.CapturedOutputs{}
	o := parameters.CapturedOutput{Component: "k8s", Name: "kubernetes.api.endpoint", Value: "https://x"}
	outs[o.QName()] = o
	err := mergeProvides(map[string][]string{}, "k8s", []string{"kubernetes"}, outs)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "neither")
}

func TestCheckStackRequiresAssumesUnknownRequirement(t *testing.T) {
	provided, err := checkStackRequires([]string{"ingress", "some-custom-capability"}, nil, nil)
	require.NoError(t, err, "requirements without a built-in check must not abort")
	assert.Equal(t, []string{providedByEnv}, provided["ingress"])
	assert.Equal(t, []string{providedByEnv}, provided["some-custom-capability"])
}

func TestCheckStackRequiresReturnsError(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no terraform binary
	delete(requirementsVerified, "terraform")
	provided, err := checkStackRequires([]string{"terraform"}, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "terraform")
	assert.Empty(t, provided)

	// optional requirement is skipped, not an error
	_, err = checkStackRequires([]string{"terraform"}, map[string][]string{"terraform": {"comp"}}, nil)
	assert.NoError(t, err)
}
