package state

import (
	"fmt"
	"sort"
	"strings"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
)

const (
	LevelError   = "error"
	LevelWarning = "warning"
	LevelInfo    = "info"
)

// ValidationIssue is a single finding of `hubctl state validate`.
type ValidationIssue struct {
	Level     string `json:"level" yaml:"level"`
	Code      string `json:"code" yaml:"code"`
	Component string `json:"component,omitempty" yaml:"component,omitempty"`
	Message   string `json:"message" yaml:"message"`
}

type ValidationReport struct {
	Version         int               `json:"version" yaml:"version"`
	Status          string            `json:"status,omitempty" yaml:"status,omitempty"`
	ManifestChecked bool              `json:"manifestChecked" yaml:"manifestChecked"`
	Issues          []ValidationIssue `json:"issues" yaml:"issues"`
}

func (r *ValidationReport) add(level, code, component, format string, args ...interface{}) {
	r.Issues = append(r.Issues, ValidationIssue{
		Level: level, Code: code, Component: component, Message: fmt.Sprintf(format, args...),
	})
}

func (r *ValidationReport) Count(level string) int {
	n := 0
	for _, i := range r.Issues {
		if i.Level == level {
			n++
		}
	}
	return n
}

func (r *ValidationReport) HasErrors() bool { return r.Count(LevelError) > 0 }

var knownComponentStatuses = map[string]bool{
	"": true, "deployed": true, "undeployed": true, "deploying": true, "undeploying": true,
	"error": true, "interrupted": true,
}

var knownStackStatuses = map[string]bool{
	"": true, "deployed": true, "undeployed": true, "deploying": true, "undeploying": true,
	"incomplete": true, "error": true, "interrupted": true,
}

// implicit providers that are not components
var pseudoProviders = map[string]bool{"*platform*": true, "*environment*": true}

// ValidateStateFiles reads a (v1 or v2) state file as-is and validates it, optionally against
// the elaborated stack manifest.
func ValidateStateFiles(elaboratePaths, statePaths []string) (*ValidationReport, error) {
	files, errs := storage.Check(statePaths, "state")
	if len(errs) > 0 {
		return nil, fmt.Errorf("unable to check state files: %s", errsString(errs))
	}
	st, _, err := ParseStateRaw(files)
	if err != nil {
		return nil, err
	}
	var stack *manifest.Manifest
	if len(elaboratePaths) > 0 {
		stack, _, _, err = manifest.ParseManifest(elaboratePaths)
		if err != nil {
			return nil, fmt.Errorf("unable to parse elaborate manifest: %w", err)
		}
		order, err := manifest.GenerateLifecycleOrder(stack)
		if err != nil {
			return nil, err
		}
		stack.Lifecycle.Order = order
	}
	return ValidateState(st, stack), nil
}

func errsString(errs []error) string {
	parts := make([]string, 0, len(errs))
	for _, e := range errs {
		parts = append(parts, e.Error())
	}
	return strings.Join(parts, "; ")
}

// ValidateState checks internal consistency of the state and, when `stack` (elaborated manifest with
// Lifecycle.Order set) is given, consistency with the manifest. It never modifies the state.
func ValidateState(st *StateManifest, stack *manifest.Manifest) *ValidationReport {
	rep := &ValidationReport{Version: st.Version, Status: st.Status, ManifestChecked: stack != nil, Issues: []ValidationIssue{}}
	isV2 := st.Version >= CurrentStateVersion

	if !isV2 {
		rep.add(LevelWarning, "v1-format", "",
			"state is version %d; migrate with `hubctl state migrate` (output ownership and stack outputs are not validated for v1)", st.Version)
		if len(st.CapturedOutputs) > 0 {
			rep.add(LevelInfo, "v1-global-outputs", "", "%d cumulative global output(s) in v1 `capturedOutputs`", len(st.CapturedOutputs))
		}
	} else if len(st.CapturedOutputs) > 0 {
		rep.add(LevelWarning, "v2-global-outputs", "",
			"v2 state must not carry top-level `capturedOutputs` (%d found)", len(st.CapturedOutputs))
	}

	if !knownStackStatuses[st.Status] {
		rep.add(LevelWarning, "unknown-stack-status", "", "unknown stack status `%s`", st.Status)
	}

	validateOrder(rep, st, stack)
	validateComponents(rep, st, isV2)
	validateProvides(rep, st)
	validateStatuses(rep, st)
	if stack != nil {
		validateAgainstManifest(rep, st, stack, isV2)
	}

	sort.SliceStable(rep.Issues, func(i, j int) bool {
		return levelRank(rep.Issues[i].Level) < levelRank(rep.Issues[j].Level)
	})
	return rep
}

func levelRank(l string) int {
	switch l {
	case LevelError:
		return 0
	case LevelWarning:
		return 1
	}
	return 2
}

func validateOrder(rep *ValidationReport, st *StateManifest, stack *manifest.Manifest) {
	seen := map[string]bool{}
	inOrder := map[string]bool{}
	for _, name := range st.Lifecycle.Order {
		if name == "" {
			rep.add(LevelError, "order-empty-entry", "", "`lifecycle.order` contains an empty component name")
			continue
		}
		if seen[name] {
			rep.add(LevelError, "order-duplicate", name, "component appears more than once in `lifecycle.order`")
		}
		seen[name] = true
		inOrder[name] = true
		if _, ok := st.Components[name]; !ok {
			rep.add(LevelWarning, "order-unknown-component", name,
				"listed in `lifecycle.order` but has no entry in `components` (never deployed or removed)")
		}
	}
	for _, name := range sortedKeys(st.Components) {
		if !inOrder[name] {
			rep.add(LevelWarning, "component-not-in-order", name,
				"has state but is missing from `lifecycle.order`: its outputs are never replayed")
		}
	}
	if len(st.Lifecycle.Order) == 0 && len(st.Components) > 0 {
		rep.add(LevelError, "order-missing", "", "state has components but an empty `lifecycle.order`")
	}
	_ = stack
}

func validateComponents(rep *ValidationReport, st *StateManifest, isV2 bool) {
	for _, name := range sortedKeys(st.Components) {
		step := st.Components[name]
		if step == nil {
			rep.add(LevelError, "component-null", name, "component entry is empty")
			continue
		}
		if !knownComponentStatuses[step.Status] {
			rep.add(LevelWarning, "unknown-component-status", name, "unknown component status `%s`", step.Status)
		}
		if isV2 {
			for _, o := range step.CapturedOutputs {
				if o.Component != "" && o.Component != name {
					rep.add(LevelError, "output-wrong-owner", name,
						"output `%s` is owned by `%s` but stored under `%s`", o.Name, o.Component, name)
				}
			}
			if step.Status == "undeployed" && len(step.CapturedOutputs) > 0 {
				rep.add(LevelWarning, "undeployed-with-outputs", name,
					"undeployed component still carries %d output(s) that are replayed to downstream components", len(step.CapturedOutputs))
			}
		}
		dups := map[string]int{}
		for _, o := range step.CapturedOutputs {
			dups[o.Name]++
		}
		for _, n := range sortedKeys2(dups) {
			if dups[n] > 1 {
				rep.add(LevelWarning, "output-duplicate", name, "output `%s` is stored %d times", n, dups[n])
			}
		}
	}
}

func validateProvides(rep *ValidationReport, st *StateManifest) {
	for _, prov := range sortedProvides(st.Provides) {
		for _, who := range st.Provides[prov] {
			if pseudoProviders[who] {
				continue
			}
			step, ok := st.Components[who]
			if !ok || step == nil {
				rep.add(LevelError, "provides-missing-component", who,
					"`provides[%s]` points to component `%s` which has no state", prov, who)
				continue
			}
			if step.Status == "undeployed" {
				rep.add(LevelWarning, "provides-undeployed-component", who,
					"`provides[%s]` points to undeployed component `%s`", prov, who)
			}
		}
	}
}

func validateStatuses(rep *ValidationReport, st *StateManifest) {
	problems := []string{}
	for _, name := range sortedKeys(st.Components) {
		if step := st.Components[name]; step != nil {
			switch step.Status {
			case "error", "interrupted", "deploying", "undeploying":
				problems = append(problems, name+"="+step.Status)
			}
		}
	}
	if st.Status == "deployed" && len(problems) > 0 {
		rep.add(LevelError, "status-inconsistent", "",
			"stack status is `deployed` but components are not settled: %s", strings.Join(problems, ", "))
	}
	if st.Status == "undeployed" {
		var live []string
		for _, name := range sortedKeys(st.Components) {
			if step := st.Components[name]; step != nil && (step.Status == "deployed" || step.Status == "") {
				live = append(live, name)
			}
		}
		if len(live) > 0 {
			rep.add(LevelError, "status-inconsistent", "",
				"stack status is `undeployed` but components are still deployed: %s", strings.Join(live, ", "))
		}
	}
	for _, op := range st.Operations {
		if op.Status == "in-progress" {
			rep.add(LevelWarning, "operation-in-progress", "",
				"operation `%s` (%s) is still `in-progress`: interrupted run or concurrent operator", op.Operation, op.Id)
		}
	}
}

func validateAgainstManifest(rep *ValidationReport, st *StateManifest, stack *manifest.Manifest, isV2 bool) {
	inManifest := map[string]bool{}
	for _, name := range stack.Lifecycle.Order {
		inManifest[name] = true
	}
	for _, name := range sortedKeys(st.Components) {
		if !inManifest[name] {
			rep.add(LevelWarning, "component-not-in-manifest", name,
				"has state but is not part of the manifest (orphan; remove with `hubctl state component rm`)")
		}
	}
	for _, name := range stack.Lifecycle.Order {
		step, ok := st.Components[name]
		if !ok || step == nil {
			rep.add(LevelInfo, "component-not-in-state", name, "declared in the manifest but not deployed yet")
		}
	}
	for _, name := range st.Lifecycle.Order {
		if !inManifest[name] {
			rep.add(LevelInfo, "order-not-in-manifest", name, "state `lifecycle.order` entry is not part of the manifest")
		}
	}

	if !isV2 {
		return
	}
	params := make(parameters.LockedParameters, len(st.StackParameters))
	for _, p := range st.StackParameters {
		params[p.QName()] = p
	}
	order := st.Lifecycle.Order
	recomputed := parameters.ExpandRequestedOutputsFromList(params, ReplayAllOutputs(st, order), stack.Outputs, false)
	want := map[string]string{}
	for _, o := range recomputed {
		want[o.Name] = fmt.Sprint(o.Value)
	}
	have := map[string]string{}
	for _, o := range st.StackOutputs {
		have[o.Name] = fmt.Sprint(o.Value)
	}
	for _, n := range sortedKeys3(want) {
		h, ok := have[n]
		switch {
		case !ok:
			rep.add(LevelWarning, "stack-output-missing", "", "stack output `%s` can be computed but is missing from `stackOutputs`", n)
		case h != want[n]:
			rep.add(LevelWarning, "stack-output-stale", "",
				"stack output `%s` differs from recomputation from component outputs (state value is stale; redeploy or fix with `hubctl state edit`)", n)
		}
	}
	declared := map[string]bool{}
	for _, o := range stack.Outputs {
		declared[o.Name] = true
	}
	for _, n := range sortedKeys3(have) {
		if _, ok := want[n]; !ok {
			if declared[n] {
				rep.add(LevelWarning, "stack-output-unresolvable", "",
					"stack output `%s` is in `stackOutputs` but cannot be recomputed from component outputs", n)
			} else {
				rep.add(LevelWarning, "stack-output-undeclared", "", "stack output `%s` is not declared in the manifest", n)
			}
		}
	}
}

func sortedKeys(m map[string]*StateStep) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeys2(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeys3(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedProvides(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
