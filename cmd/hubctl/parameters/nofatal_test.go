package parameters

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
)

// regression: a substitution that itself still needs expansion used to terminate the process
func TestExpandRequestedOutputsNestedSubstitutionIsNotFatal(t *testing.T) {
	params := LockedParameters{"stack.p": {Name: "stack.p", Value: "${other}"}}
	req := []manifest.Output{
		{Name: "nested", Value: "x-${stack.p}"},
		{Name: "ok", Value: "const"},
	}
	got := ExpandRequestedOutputsFromList(params, nil, req, false)
	byName := map[string]ExpandedOutput{}
	for _, o := range got {
		byName[o.Name] = o
	}
	assert.NotContains(t, byName, "nested", "half-expanded value must not be emitted")
	assert.Equal(t, "const", byName["ok"].Value)
}

func TestCelRuntimeInitReportsErrorsInsteadOfExiting(t *testing.T) {
	require.NoError(t, celInitErr)
	v, err := CelEval("1 + 2", "", nil, map[string]interface{}{})
	require.NoError(t, err)
	assert.Equal(t, "3", v)
}
