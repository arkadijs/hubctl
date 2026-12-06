// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package state

import (
	"log"
	"strings"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

// ResolveComponentOutputs replays available outputs of upstream components in deterministic
// priority order for evaluating targetComponent:
//  1. Upstream components in lifecycle.order (0..targetIdx-1 on deploy; 0..targetIdx otherwise)
//  2. Upstream providers matching targetRequires (via runtime state/live `provides` and static `componentManifests`)
//  3. Explicit `targetDepends` components (targetDepends[0] highest priority)
func ResolveComponentOutputs(
	st *StateManifest,
	order []string,
	targetComponent string,
	targetRequires []string,
	targetDepends []string,
	isDeploy bool,
	provides map[string][]string,
	componentManifests []manifest.Manifest,
) []parameters.CapturedOutput {
	if st == nil || len(st.Components) == 0 {
		return nil
	}
	if len(order) == 0 {
		order = effectiveOrder(st, nil)
	}

	limit := len(order)
	if targetComponent != "" && targetComponent != "*stack*" {
		idx := util.Index(order, targetComponent)
		if idx >= 0 {
			if isDeploy {
				limit = idx
			} else {
				limit = idx + 1
			}
		}
	}

	upstreamComponents := make([]string, 0, limit)
	for i := 0; i < limit && i < len(order); i++ {
		compName := order[i]
		step, exist := st.Components[compName]
		if !exist || step == nil || step.Status == "undeployed" || len(step.CapturedOutputs) == 0 {
			continue
		}
		upstreamComponents = append(upstreamComponents, compName)
	}

	effectiveProvides := make(map[string][]string)
	if st.Provides != nil {
		for k, v := range st.Provides {
			effectiveProvides[k] = append([]string(nil), v...)
		}
	}
	for k, v := range provides {
		for _, p := range v {
			if !util.Contains(effectiveProvides[k], p) {
				effectiveProvides[k] = append(effectiveProvides[k], p)
			}
		}
	}
	for i := range componentManifests {
		cm := &componentManifests[i]
		cName := manifest.ComponentQualifiedNameFromMeta(&cm.Meta)
		for _, prov := range cm.Provides {
			if !util.Contains(effectiveProvides[prov], cName) {
				effectiveProvides[prov] = append(effectiveProvides[prov], cName)
			}
			if prov == "kubernetes" && !util.Contains(effectiveProvides["kubectl"], cName) {
				effectiveProvides["kubectl"] = append(effectiveProvides["kubectl"], cName)
			}
		}
	}
	if k8sProvs, ok := effectiveProvides["kubernetes"]; ok {
		for _, p := range k8sProvs {
			if !util.Contains(effectiveProvides["kubectl"], p) {
				effectiveProvides["kubectl"] = append(effectiveProvides["kubectl"], p)
			}
		}
	}

	var replayed []parameters.CapturedOutput
	appendCompOutputs := func(compName string) {
		step, exist := st.Components[compName]
		if !exist || step == nil || step.Status == "undeployed" {
			return
		}
		for _, out := range step.CapturedOutputs {
			if out.Component == "" {
				out.Component = compName
			}
			if out.ComponentOrigin == "" && step.Meta.Origin != "" {
				out.ComponentOrigin = step.Meta.Origin
			}
			if out.ComponentKind == "" && step.Meta.Kind != "" {
				out.ComponentKind = step.Meta.Kind
			}
			replayed = append(replayed, out)
		}
	}

	// Tier 1: Base upstream order (0 .. limit-1)
	for _, compName := range upstreamComponents {
		appendCompOutputs(compName)
	}

	// Tier 2: `requires:` affinity boost — upstream providers of targetRequires win over unrelated components.
	// Reverse targetRequires so targetRequires[0] is applied last (highest priority among requirements).
	if len(targetRequires) > 0 {
		for _, req := range util.Reverse(targetRequires) {
			providers := effectiveProvides[req]
			if len(providers) == 0 {
				continue
			}
			for _, compName := range upstreamComponents {
				if util.Contains(providers, compName) {
					if config.Trace {
						log.Printf("Prioritizing outputs from `%s` for `%s` requirement `%s`", compName, targetComponent, req)
					}
					appendCompOutputs(compName)
				}
			}
		}
	}

	// Tier 3: Explicit `depends:` override (targetDepends[0] applied last => highest priority)
	if len(targetDepends) > 0 {
		if config.Verbose {
			var activeDeps []string
			for _, dep := range targetDepends {
				if step, ok := st.Components[dep]; ok && step != nil && len(step.CapturedOutputs) > 0 && step.Status != "undeployed" {
					activeDeps = append(activeDeps, dep)
				}
			}
			if len(activeDeps) > 0 {
				log.Printf("Prioritizing outputs from component(s) %v due to `depends` declaration", activeDeps)
			}
		}
		for _, dep := range util.Reverse(targetDepends) {
			appendCompOutputs(dep)
		}
	}

	return replayed
}

// ReplayAllOutputs replays outputs from all active components in lifecycle.order.
func ReplayAllOutputs(st *StateManifest, order []string) []parameters.CapturedOutput {
	return ResolveComponentOutputs(st, order, "", nil, nil, false, nil, nil)
}

func MergeState(stateFiles *storage.Files,
	componentName string, depends []string, order []string, isDeploy bool,
	params parameters.LockedParameters, outputs parameters.CapturedOutputs, provides map[string][]string) (*StateManifest, error) {

	return MergeStateWithRequires(stateFiles, componentName, nil, depends, order, isDeploy, params, outputs, provides, nil)
}

func MergeStateWithRequires(stateFiles *storage.Files,
	componentName string, requires []string, depends []string, order []string, isDeploy bool,
	params parameters.LockedParameters, outputs parameters.CapturedOutputs, provides map[string][]string,
	componentManifests []manifest.Manifest) (*StateManifest, error) {

	st, err := ParseState(stateFiles)
	if err != nil {
		return nil, err
	}
	MergeParsedStateWithRequires(st, componentName, requires, depends, order, isDeploy, params, outputs, provides, componentManifests)
	return st, nil
}

func MergeParsedState(st *StateManifest,
	componentName string, depends []string, order []string, isDeploy bool,
	params parameters.LockedParameters, outputs parameters.CapturedOutputs, provides map[string][]string) {

	MergeParsedStateWithRequires(st, componentName, nil, depends, order, isDeploy, params, outputs, provides, nil)
}

func MergeParsedStateWithRequires(st *StateManifest,
	componentName string, requires []string, depends []string, order []string, isDeploy bool,
	params parameters.LockedParameters, outputs parameters.CapturedOutputs, provides map[string][]string,
	componentManifests []manifest.Manifest) {

	MergeParsedStateParametersAndProvides(st, params, provides)
	if outputs != nil {
		replayed := ResolveComponentOutputs(st, order, componentName, requires, depends, isDeploy, provides, componentManifests)
		for _, o := range replayed {
			outputs[o.QName()] = o
		}
	}
}

func MergeParsedStateParametersAndProvides(st *StateManifest,
	params parameters.LockedParameters, provides map[string][]string) {

	MergeParsedStateParametersWithOptions(st, params, provides, false, nil)
}

func MergeParsedStateParametersWithOptions(st *StateManifest,
	params parameters.LockedParameters, provides map[string][]string,
	skipObsolete bool, resetParams []string) {

	if params != nil {
		mergeStateParameters(params, st.StackParameters, skipObsolete, resetParams)
	}
	if provides != nil {
		mergeStateProvides(provides, st.Provides)
	}
}

func mergeStateParameters(params parameters.LockedParameters, add []parameters.LockedParameter, skipObsolete bool, resetParams []string) {
	for _, p := range add {
		qName := p.QName()
		if len(resetParams) > 0 && matchesParamSelector(p, resetParams) {
			if config.Verbose {
				log.Printf("Skipping state value for reset parameter `%s`", qName)
			}
			continue
		}
		mergeStateParameter(params, p, skipObsolete)
	}
}

func matchesParamSelector(p parameters.LockedParameter, selectors []string) bool {
	qName := p.QName()
	for _, sel := range selectors {
		if sel == qName || sel == p.Name {
			return true
		}
		// explicit trailing `*` glob only: `db.*` matches `db.host`, but `db` must not match `dbPassword`
		if strings.HasSuffix(sel, "*") {
			prefix := strings.TrimSuffix(sel, "*")
			if strings.HasPrefix(qName, prefix) || strings.HasPrefix(p.Name, prefix) {
				return true
			}
		}
	}
	return false
}

func mergeStateParameter(params parameters.LockedParameters, add parameters.LockedParameter, skipObsolete bool) {
	qName := add.QName()
	current, exists := params[qName]
	if exists {
		curValue := util.String(current.Value)
		addValue := util.String(add.Value)
		if curValue != addValue {
			if util.Empty(current.Value) {
				util.Warn("Parameter `%s` empty value is replaced by value `%s` from state",
					qName, util.Trim(util.MaybeMaskedValue(config.Trace, qName, addValue)))
				current.Value = add.Value
			} else {
				util.Warn("Parameter `%s` current value `%s` does not match value `%s` from state - keeping current value",
					qName,
					util.Trim(util.MaybeMaskedValue(config.Trace, qName, curValue)),
					util.Trim(util.MaybeMaskedValue(config.Trace, qName, addValue)))
			}
		}
		if current.Env != add.Env {
			if current.Env == "" {
				if config.Debug {
					log.Printf("Parameter `%s` environment variable setup is updated to `%s` from state",
						qName, add.Env)
				}
				current.Env = add.Env
			} else if add.Env != "" {
				util.Warn("Parameter `%s` current environment variable setup `%s` does not match setup `%s` from state - keeping current setup",
					qName, current.Env, add.Env)
			}
		}
		params[qName] = current
	} else {
		if skipObsolete && !strings.HasPrefix(add.Name, "hub.") {
			if config.Verbose {
				log.Printf("Pruning obsolete state parameter `%s` not present in manifest", qName)
			}
			return
		}
		params[qName] = add
	}
}

func mergeStateProvides(provides map[string][]string, stProvides map[string][]string) {
	for prov, by := range stProvides {
		who, exist := provides[prov]
		if !exist {
			cp := make([]string, len(by))
			copy(cp, by)
			provides[prov] = cp
		} else {
			merged := make([]string, len(who), len(who)+len(by))
			copy(merged, who)
			for _, comp := range by {
				if !util.Contains(who, comp) {
					merged = append(merged, comp)
				}
			}
			provides[prov] = merged
		}
	}
}
