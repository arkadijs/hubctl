// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package state

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

type MigrateOptions struct {
	KeepUnmatched        bool
	KeepUndeclared       bool
	KeepOrphanComponents bool
}

type PrunedOutputRecord struct {
	ObservedIn string
	Component  string
	Name       string
	Reason     string
}

type FuzzyAttributionRecord struct {
	Component string
	Name      string
	Reason    string
}

type MigrateReport struct {
	FromVersion       int
	ToVersion         int
	KeptOutputs       map[string]int
	PrunedOutputs     []PrunedOutputRecord
	PrunedComponents  []string
	FuzzyAttributions []FuzzyAttributionRecord
}

type observedOutput struct {
	output     parameters.CapturedOutput
	observedIn string
	orderIdx   int
	timestamp  time.Time
}

var kubernetesWellKnownOutputs = []string{
	"dns.domain",
	"dns.name",
	"kubernetes.flavor",
	"kubernetes.api.endpoint",
	"kubernetes.api.token",
	"kubernetes.api.caCert",
	"kubernetes.api.clientCert",
	"kubernetes.api.clientKey",
	"kubernetes.eks.cluster",
	"kubernetes.gke.cluster",
}

// ConvertV1ToV2 converts a v1 StateManifest (with cumulative CapturedOutputs snapshots)
// into a clean v2 StateManifest with strictly component-scoped outputs and fuzzy pruning.
func ConvertV1ToV2(v1 *StateManifest, stackManifest *manifest.Manifest, componentManifests []manifest.Manifest, opts MigrateOptions) (*StateManifest, *MigrateReport, error) {
	if v1 == nil {
		return nil, nil, fmt.Errorf("nil state manifest")
	}

	report := &MigrateReport{
		FromVersion: v1.Version,
		ToVersion:   CurrentStateVersion,
		KeptOutputs: make(map[string]int),
	}

	v2 := cloneStateHeader(v1)
	v2.Version = CurrentStateVersion
	v2.CapturedOutputs = nil

	if v1.Version == CurrentStateVersion {
		normalizeV2ComponentOutputs(v2)
		for comp, step := range v2.Components {
			if step != nil {
				report.KeptOutputs[comp] = len(step.CapturedOutputs)
			}
		}
		return v2, report, nil
	}

	order := effectiveOrder(v1, stackManifest)
	v2.Lifecycle.Order = order

	manifestComponents := make(map[string]*manifest.Manifest)
	declaredOutputsByComp := make(map[string]map[string]manifest.Output)
	if stackManifest != nil && len(componentManifests) > 0 {
		for i := range stackManifest.Components {
			ref := &stackManifest.Components[i]
			compName := manifest.ComponentQualifiedNameFromRef(ref)
			cm := manifest.ComponentManifestByRef(componentManifests, ref)
			if cm != nil {
				manifestComponents[compName] = cm
				outMap := make(map[string]manifest.Output, len(cm.Outputs))
				for _, o := range cm.Outputs {
					outMap[o.Name] = o
				}
				if util.Contains(cm.Provides, "kubernetes") {
					for _, ko := range kubernetesWellKnownOutputs {
						if _, exists := outMap[ko]; !exists {
							outMap[ko] = manifest.Output{Name: ko}
						}
					}
				}
				declaredOutputsByComp[compName] = outMap
			}
		}
	}

	activeComponents := make(map[string]bool)
	if stackManifest != nil && !opts.KeepOrphanComponents {
		for _, name := range manifest.ComponentsNamesFromRefs(stackManifest.Components) {
			activeComponents[name] = true
		}
		for compName := range v2.Components {
			if !activeComponents[compName] {
				delete(v2.Components, compName)
				eraseComponentFromProvides(v2.Provides, compName)
				report.PrunedComponents = append(report.PrunedComponents, compName)
			}
		}
		sort.Strings(report.PrunedComponents)
	} else {
		for compName := range v2.Components {
			activeComponents[compName] = true
		}
		for _, compName := range order {
			if _, ok := v2.Components[compName]; ok {
				activeComponents[compName] = true
			}
		}
	}

	orderIndex := make(map[string]int, len(order))
	for idx, name := range order {
		orderIndex[name] = idx
	}

	// Build chronological first-appearance map along lifecycle.order for unattributed outputs
	firstAppearanceComp := computeChronologicalFirstAppearance(v1, order)

	// Collect all output observations across per-component snapshots and top-level CapturedOutputs
	var observations []observedOutput
	orderedCompKeys := make([]string, 0, len(v1.Components))
	for compName := range v1.Components {
		orderedCompKeys = append(orderedCompKeys, compName)
	}
	sort.Slice(orderedCompKeys, func(i, j int) bool {
		idxI, okI := orderIndex[orderedCompKeys[i]]
		idxJ, okJ := orderIndex[orderedCompKeys[j]]
		if okI && okJ {
			return idxI < idxJ
		}
		if okI != okJ {
			return okI
		}
		return orderedCompKeys[i] < orderedCompKeys[j]
	})

	for _, compName := range orderedCompKeys {
		step := v1.Components[compName]
		if step == nil {
			continue
		}
		idx, ok := orderIndex[compName]
		if !ok {
			idx = len(order)
		}
		for _, out := range step.CapturedOutputs {
			observations = append(observations, observedOutput{
				output:     out,
				observedIn: compName,
				orderIdx:   idx,
				timestamp:  step.Timestamp,
			})
		}
	}
	for _, out := range v1.CapturedOutputs {
		observations = append(observations, observedOutput{
			output:     out,
			observedIn: "*global*",
			orderIdx:   len(order) + 1,
			timestamp:  v1.Timestamp,
		})
	}

	type chosenOutput struct {
		output     parameters.CapturedOutput
		fromSelf   bool
		timestamp  time.Time
		insertRank int
	}
	perCompChosen := make(map[string]map[string]chosenOutput)
	prunedSeen := make(map[string]bool)
	recordPruned := func(observedIn, comp, name, reason string) {
		key := fmt.Sprintf("%s|%s|%s", comp, name, reason)
		if prunedSeen[key] {
			return
		}
		prunedSeen[key] = true
		report.PrunedOutputs = append(report.PrunedOutputs, PrunedOutputRecord{
			ObservedIn: observedIn,
			Component:  comp,
			Name:       name,
			Reason:     reason,
		})
	}

	rank := 0
	for _, obs := range observations {
		rank++
		out := obs.output
		owner := out.Component
		fuzzyReason := ""

		// 1. Implicit git outputs: hub.components.<comp>.git.*
		if owner == "" && strings.HasPrefix(out.Name, "hub.components.") {
			rest := strings.TrimPrefix(out.Name, "hub.components.")
			if dot := strings.Index(rest, "."); dot > 0 {
				owner = rest[:dot]
				fuzzyReason = "git-output-prefix"
			}
		}

		// 2. Unattributed legacy/synthetic outputs: fuzzy attribution
		if owner == "" {
			owner, fuzzyReason = fuzzyAttributeOutput(out, obs, v1, order, activeComponents, manifestComponents, declaredOutputsByComp, firstAppearanceComp)
			if owner == "" {
				if opts.KeepUnmatched && obs.observedIn != "*global*" && activeComponents[obs.observedIn] {
					owner = obs.observedIn
					fuzzyReason = "keep-unmatched-fallback"
				} else {
					recordPruned(obs.observedIn, "", out.Name, "unmatched-unattributed")
					continue
				}
			}
			report.FuzzyAttributions = append(report.FuzzyAttributions, FuzzyAttributionRecord{
				Component: owner,
				Name:      out.Name,
				Reason:    fuzzyReason,
			})
		}

		// 3. Validate owner is active and not undeployed
		if !activeComponents[owner] {
			recordPruned(obs.observedIn, owner, out.Name, "orphan-component")
			continue
		}
		ownerStep := v2.Components[owner]
		if ownerStep == nil {
			recordPruned(obs.observedIn, owner, out.Name, "missing-component-state")
			continue
		}
		if ownerStep.Status == "undeployed" {
			recordPruned(obs.observedIn, owner, out.Name, "undeployed-component")
			continue
		}

		// 4. Optional manifest-assisted pruning of obsolete intra-component outputs
		if !opts.KeepUndeclared && !strings.HasPrefix(out.Name, "hub.components.") {
			if declared, hasManifest := declaredOutputsByComp[owner]; hasManifest {
				if _, ok := declared[out.Name]; !ok {
					recordPruned(obs.observedIn, owner, out.Name, "not-in-component-manifest")
					continue
				}
			}
		}

		// 5. Select authoritative value for (owner, out.Name):
		// Owner's own StateStep snapshot always takes priority over copies in downstream components.
		out.Component = owner
		if out.ComponentOrigin == "" && ownerStep.Meta.Origin != "" {
			out.ComponentOrigin = ownerStep.Meta.Origin
		}
		if out.ComponentKind == "" && ownerStep.Meta.Kind != "" {
			out.ComponentKind = ownerStep.Meta.Kind
		}

		if perCompChosen[owner] == nil {
			perCompChosen[owner] = make(map[string]chosenOutput)
		}
		fromSelf := obs.observedIn == owner
		prev, exists := perCompChosen[owner][out.Name]
		if !exists {
			perCompChosen[owner][out.Name] = chosenOutput{
				output:     out,
				fromSelf:   fromSelf,
				timestamp:  obs.timestamp,
				insertRank: rank,
			}
		} else if fromSelf && !prev.fromSelf {
			perCompChosen[owner][out.Name] = chosenOutput{
				output:     out,
				fromSelf:   true,
				timestamp:  obs.timestamp,
				insertRank: prev.insertRank,
			}
		} else if fromSelf == prev.fromSelf && obs.timestamp.After(prev.timestamp) {
			perCompChosen[owner][out.Name] = chosenOutput{
				output:     out,
				fromSelf:   fromSelf,
				timestamp:  obs.timestamp,
				insertRank: prev.insertRank,
			}
		}
	}

	// Write cleaned, deterministically ordered outputs into each v2 StateStep
	for compName, step := range v2.Components {
		if step == nil {
			continue
		}
		if step.Status == "undeployed" {
			step.CapturedOutputs = nil
			step.RawOutputs = nil
			report.KeptOutputs[compName] = 0
			continue
		}
		chosenMap := perCompChosen[compName]
		if len(chosenMap) == 0 {
			step.CapturedOutputs = nil
			report.KeptOutputs[compName] = 0
			continue
		}
		items := make([]chosenOutput, 0, len(chosenMap))
		for _, item := range chosenMap {
			items = append(items, item)
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].output.Name != items[j].output.Name {
				return items[i].output.Name < items[j].output.Name
			}
			return items[i].insertRank < items[j].insertRank
		})
		outs := make([]parameters.CapturedOutput, 0, len(items))
		for _, item := range items {
			outs = append(outs, item.output)
		}
		step.CapturedOutputs = outs
		report.KeptOutputs[compName] = len(outs)
	}

	// Recompute or prune StackOutputs
	if stackManifest != nil {
		stackParams := parameters.ParametersFromList(v2.StackParameters)
		allOrdered := ReplayAllOutputs(v2, order)
		v2.StackOutputs = parameters.ExpandRequestedOutputsFromList(stackParams, allOrdered, stackManifest.Outputs, false)
	} else if len(v2.StackOutputs) > 0 {
		cleanedStackOutputs := make([]parameters.ExpandedOutput, 0, len(v2.StackOutputs))
		for _, so := range v2.StackOutputs {
			if i := strings.Index(so.Name, ":"); i > 0 {
				comp := so.Name[:i]
				if !activeComponents[comp] {
					continue
				}
				if step := v2.Components[comp]; step != nil && step.Status == "undeployed" {
					continue
				}
			}
			cleanedStackOutputs = append(cleanedStackOutputs, so)
		}
		v2.StackOutputs = cleanedStackOutputs
	}

	dedupFuzzyAttributions(report)
	return v2, report, nil
}

func fuzzyAttributeOutput(
	out parameters.CapturedOutput,
	obs observedOutput,
	v1 *StateManifest,
	order []string,
	activeComponents map[string]bool,
	manifestComponents map[string]*manifest.Manifest,
	declaredOutputsByComp map[string]map[string]manifest.Output,
	firstAppearanceComp map[string]string,
) (string, string) {
	isEligible := func(comp string) bool {
		if !activeComponents[comp] {
			return false
		}
		step := v1.Components[comp]
		return step != nil && step.Status != "undeployed"
	}

	// Pass A: Manifest-assisted matching
	if len(declaredOutputsByComp) > 0 {
		var candidates []string
		for comp, outMap := range declaredOutputsByComp {
			if !isEligible(comp) {
				continue
			}
			if _, ok := outMap[out.Name]; ok {
				candidates = append(candidates, comp)
			}
		}
		// map iteration order is random; keep attribution deterministic: lifecycle order first, then name
		orderPos := func(c string) int {
			if i := util.Index(order, c); i >= 0 {
				return i
			}
			return len(order)
		}
		sort.Slice(candidates, func(i, j int) bool {
			if pi, pj := orderPos(candidates[i]), orderPos(candidates[j]); pi != pj {
				return pi < pj
			}
			return candidates[i] < candidates[j]
		})
		if len(candidates) == 1 {
			return candidates[0], "manifest-declared-output"
		}
		if len(candidates) > 1 {
			// Disambiguate by ComponentOrigin/Kind, RawOutputs, then firstAppearance / order
			for _, comp := range candidates {
				step := v1.Components[comp]
				if out.ComponentOrigin != "" && step.Meta.Origin == out.ComponentOrigin {
					return comp, "manifest+origin"
				}
				if hasMatchingRawOutput(step.RawOutputs, out.Name, declaredOutputsByComp[comp][out.Name].FromTfVar) {
					return comp, "manifest+raw-output"
				}
			}
			if first, ok := firstAppearanceComp[out.Name]; ok && util.Contains(candidates, first) {
				return first, "manifest+first-appearance"
			}
			for _, c := range order {
				if util.Contains(candidates, c) {
					return c, "manifest+lifecycle-order"
				}
			}
			return candidates[0], "manifest-multi-fallback"
		}
		return "", ""
	}

	// Pass B: Pure state heuristics
	bestComp := ""
	bestScore := 0
	bestReason := ""

	k8sProviders := v1.Provides["kubernetes"]

	for _, comp := range order {
		if !isEligible(comp) {
			continue
		}
		step := v1.Components[comp]
		score := 0
		reason := ""

		if out.ComponentOrigin != "" && step.Meta.Origin == out.ComponentOrigin {
			score += 50
			reason = "meta-origin"
		}
		if out.ComponentKind != "" && step.Meta.Kind == out.ComponentKind {
			score += 30
			if reason == "" {
				reason = "meta-kind"
			}
		}
		if hasMatchingRawOutput(step.RawOutputs, out.Name, "") {
			score += 45
			if reason == "" {
				reason = "raw-output-match"
			}
		}
		if strings.HasPrefix(out.Name, comp+".") || (step.Meta.Kind != "" && strings.HasPrefix(out.Name, step.Meta.Kind+".")) {
			score += 35
			if reason == "" {
				reason = "name-prefix"
			}
		}
		if util.Contains(kubernetesWellKnownOutputs, out.Name) && util.Contains(k8sProviders, comp) {
			score += 40
			if reason == "" {
				reason = "kubernetes-provider"
			}
		}
		if firstAppearanceComp[out.Name] == comp {
			score += 25
			if reason == "" {
				reason = "chronological-diff"
			}
		}
		if obs.observedIn == comp && score == 0 && len(v1.Components) == 1 {
			score += 10
			reason = "sole-component"
		}

		if score > bestScore {
			bestScore = score
			bestComp = comp
			bestReason = reason
		}
	}

	return bestComp, bestReason
}

func hasMatchingRawOutput(raw []parameters.RawOutput, outputName, fromTfVar string) bool {
	if len(raw) == 0 {
		return false
	}
	tfKey := fromTfVar
	if i := strings.Index(tfKey, "/"); i > 0 {
		tfKey = tfKey[:i]
	}
	snake := strings.ReplaceAll(outputName, ".", "_")
	lastDot := outputName
	if i := strings.LastIndex(outputName, "."); i >= 0 && i < len(outputName)-1 {
		lastDot = outputName[i+1:]
	}
	for _, r := range raw {
		if (tfKey != "" && r.Name == tfKey) ||
			r.Name == outputName ||
			r.Name == snake ||
			r.Name == lastDot {
			return true
		}
	}
	return false
}

func computeChronologicalFirstAppearance(v1 *StateManifest, order []string) map[string]string {
	first := make(map[string]string)
	for _, comp := range order {
		step, ok := v1.Components[comp]
		if !ok || step == nil || step.Status == "undeployed" {
			continue
		}
		for _, o := range step.CapturedOutputs {
			if o.Component == "" {
				if _, seen := first[o.Name]; !seen {
					first[o.Name] = comp
				}
			}
		}
	}
	return first
}

func effectiveOrder(st *StateManifest, stackManifest *manifest.Manifest) []string {
	if stackManifest != nil && len(stackManifest.Lifecycle.Order) > 0 {
		return append([]string(nil), stackManifest.Lifecycle.Order...)
	}
	if len(st.Lifecycle.Order) > 0 {
		var filtered []string
		for _, c := range st.Lifecycle.Order {
			if _, ok := st.Components[c]; ok || stackManifest != nil {
				filtered = append(filtered, c)
			}
		}
		if len(filtered) > 0 {
			return filtered
		}
	}
	keys := make([]string, 0, len(st.Components))
	for k := range st.Components {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func cloneStateHeader(src *StateManifest) *StateManifest {
	dst := *src
	if len(src.Lifecycle.Order) > 0 {
		dst.Lifecycle.Order = append([]string(nil), src.Lifecycle.Order...)
	}
	if len(src.StackParameters) > 0 {
		dst.StackParameters = append([]parameters.LockedParameter(nil), src.StackParameters...)
	}
	if len(src.StackOutputs) > 0 {
		dst.StackOutputs = append([]parameters.ExpandedOutput(nil), src.StackOutputs...)
	}
	if src.Provides != nil {
		dst.Provides = util.CopyMap2(src.Provides)
	}
	if src.Components != nil {
		dst.Components = make(map[string]*StateStep, len(src.Components))
		for k, step := range src.Components {
			if step == nil {
				continue
			}
			cp := *step
			if len(step.Parameters) > 0 {
				cp.Parameters = append([]parameters.LockedParameter(nil), step.Parameters...)
			}
			if len(step.RawOutputs) > 0 {
				cp.RawOutputs = append([]parameters.RawOutput(nil), step.RawOutputs...)
			}
			if len(step.CapturedOutputs) > 0 {
				cp.CapturedOutputs = append([]parameters.CapturedOutput(nil), step.CapturedOutputs...)
			}
			dst.Components[k] = &cp
		}
	}
	if len(src.Operations) > 0 {
		dst.Operations = append([]LifecycleOperation(nil), src.Operations...)
	}
	return &dst
}

func eraseComponentFromProvides(provides map[string][]string, comp string) {
	if provides == nil {
		return
	}
	for k, list := range provides {
		filtered := util.Omit(list, comp)
		if len(filtered) == 0 {
			delete(provides, k)
		} else {
			provides[k] = filtered
		}
	}
}

func dedupFuzzyAttributions(report *MigrateReport) {
	if len(report.FuzzyAttributions) == 0 {
		return
	}
	seen := make(map[string]bool)
	uniq := make([]FuzzyAttributionRecord, 0, len(report.FuzzyAttributions))
	for _, rec := range report.FuzzyAttributions {
		k := rec.Component + ":" + rec.Name
		if !seen[k] {
			seen[k] = true
			uniq = append(uniq, rec)
		}
	}
	report.FuzzyAttributions = uniq
}
