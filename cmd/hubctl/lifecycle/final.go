package lifecycle

import "github.com/arkadijs/hubctl/cmd/hubctl/state"

// isFinalOfRun tells whether the component at `index` is the last one of this run for the purpose of
// "all stack outputs must exist now" checks (`state.UpdateState(..., final)`).
//
// A full run finishes at the last component of `order`. A partial run (`-c`, `-o`, `-l`) finishes at
// the last *selected* component; stack outputs are only expected to be resolvable then if every
// component after it is already deployed in state (otherwise their outputs legitimately do not
// exist yet and a "not found" warning would be noise).
func isFinalOfRun(order []string, index int, skip func(int, string) bool, st *state.StateManifest) bool {
	for i := index + 1; i < len(order); i++ {
		if !skip(i, order[i]) {
			return false // another component of this run still follows
		}
	}
	for i := index + 1; i < len(order); i++ {
		if !componentDeployedInState(st, order[i]) {
			return false
		}
	}
	return true
}

func componentDeployedInState(st *state.StateManifest, name string) bool {
	if st == nil || st.Components == nil {
		return false
	}
	step := st.Components[name]
	return step != nil && step.Status == "deployed"
}
