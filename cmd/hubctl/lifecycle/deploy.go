// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/ext"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

const (
	HubEnvVarNameComponentName    = "HUB_COMPONENT"
	HubEnvVarNameComponentDir     = "HUB_COMPONENT_DIR"
	HubEnvVarNameStackBasedir     = "HUB_BASE_DIR"
	HubEnvVarNameRandom           = "HUB_RANDOM"
	HubEnvVarHubStackName         = "HUB_STACK_NAME"
	SkaffoldKubeContextEnvVarName = "SKAFFOLD_KUBE_CONTEXT"
)

// ExpandComponentRangeSpecs expands component selectors including `a...b`, `a..b`, `...b`, and `a...`
// against `order` (lifecycle order for the current operation).
func ExpandComponentRangeSpecs(specs []string, order []string, allowReverse bool) ([]string, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	var expanded []string
	for _, raw := range specs {
		spec := strings.TrimSpace(raw)
		if spec == "" {
			continue
		}
		sep := ""
		if strings.Contains(spec, "...") {
			sep = "..."
		} else if strings.Contains(spec, "..") {
			sep = ".."
		}
		if sep == "" {
			if util.Index(order, spec) < 0 {
				return nil, fmt.Errorf("component `%s` does not exist in lifecycle order %v", spec, order)
			}
			if !util.Contains(expanded, spec) {
				expanded = append(expanded, spec)
			}
			continue
		}

		parts := strings.SplitN(spec, sep, 2)
		left, right := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if left == "" && right == "" {
			return nil, fmt.Errorf("invalid empty component range `%s`", raw)
		}
		startIdx := 0
		endIdx := len(order) - 1
		if left != "" {
			startIdx = util.Index(order, left)
			if startIdx < 0 {
				return nil, fmt.Errorf("component `%s` in range `%s` does not exist in lifecycle order %v", left, raw, order)
			}
		}
		if right != "" {
			endIdx = util.Index(order, right)
			if endIdx < 0 {
				return nil, fmt.Errorf("component `%s` in range `%s` does not exist in lifecycle order %v", right, raw, order)
			}
		}
		if startIdx > endIdx {
			if allowReverse && left != "" && right != "" {
				startIdx, endIdx = endIdx, startIdx
			} else {
				return nil, fmt.Errorf("component range `%s` has start `%s` (%d) after end `%s` (%d) in order %v",
					raw, left, startIdx, right, endIdx, order)
			}
		}
		for i := startIdx; i <= endIdx; i++ {
			if !util.Contains(expanded, order[i]) {
				expanded = append(expanded, order[i])
			}
		}
	}
	return expanded, nil
}

func Execute(request *Request, pipe io.WriteCloser) {
	isDeploy := strings.HasPrefix(request.Verb, "deploy")
	isUndeploy := strings.HasPrefix(request.Verb, "undeploy")
	isSomeComponents := len(request.Components) > 0 || request.OffsetComponent != "" || request.LimitComponent != ""

	if request.LoadFinalState {
		util.WarnOnce("Flag `--load-global-state / -g` is deprecated and unnecessary with state v2 (component outputs are always replayed from upstream scope)")
	}

	stackManifest, componentsManifests, chosenManifestFilename, err := manifest.ParseManifest(request.ManifestFilenames)
	if err != nil {
		log.Fatalf("Unable to %s: %s", request.Verb, err)
	}

	if pipe != nil {
		metricTags := fmt.Sprintf("stack:%s", stackManifest.Meta.Name)
		_, _ = pipe.Write([]byte(metricTags))
		pipe.Close()
	}

	environment, err := util.ParseKvList(request.EnvironmentOverrides)
	if err != nil {
		log.Fatalf("Unable to parse environment settings `%s`: %v", request.EnvironmentOverrides, err)
	}

	order, err := manifest.GenerateLifecycleOrder(stackManifest)
	if err != nil {
		log.Fatal(err)
	}
	stackManifest.Lifecycle.Order = order

	stackBaseDir := util.Basedir(request.ManifestFilenames)
	componentsBaseDir := request.ComponentsBaseDir
	if componentsBaseDir == "" {
		componentsBaseDir = stackBaseDir
	}

	components := stackManifest.Components
	checkComponentsManifests(components, componentsManifests)
	checkLifecycleOrder(components, stackManifest.Lifecycle)
	checkLifecycleRequires(components, stackManifest.Lifecycle.Requires)
	checkComponentsDepends(components, stackManifest.Lifecycle.Order)
	manifest.CheckComponentsExist(components, request.OffsetComponent, request.LimitComponent)
	optionalRequires := parseRequiresTunning(stackManifest.Lifecycle.Requires)
	requiresOfOptionalComponents := calculateRequiresOfOptionalComponents(componentsManifests, &stackManifest.Lifecycle, stackManifest.Requires)
	stackRequires := maybeOmitCloudRequires(stackManifest.Requires, request.EnabledClouds)
	provides := checkStackRequires(stackRequires, optionalRequires, requiresOfOptionalComponents)
	mergePlatformProvides(provides, stackManifest.Platform.Provides)
	if config.Debug && len(provides) > 0 {
		log.Print("Requirements provided by:")
		util.PrintDeps(provides)
	}

	osEnv, err := initOsEnv(request.OsEnvironmentMode)
	if err != nil {
		log.Fatalf("Unable to parse OS environment setup: %v", err)
	}

	defer util.Done()

	var stateManifest *state.StateManifest
	var operationsHistory []state.LifecycleOperation
	stateUpdater := func(interface{}) {}
	var operationLogId string
	if len(request.StateFilenames) > 0 {
		stateFiles, errs := storage.Check(request.StateFilenames, "state")
		if len(errs) > 0 {
			util.MaybeFatalf("Unable to check state files: %s", util.Errors2(errs...))
		}
		storage.EnsureNoLockFiles(stateFiles)
		parsed, parsedFilename, err := state.ParseStateRaw(stateFiles)
		if err != nil {
			if isUndeploy || isSomeComponents {
				if !util.NoSuchFile(err) {
					log.Fatalf("Failed to read %v state files: %v", request.StateFilenames, err)
				}
				if isSomeComponents && isDeploy {
					comps := request.OffsetComponent
					if comps == "" {
						comps = strings.Join(request.Components, ", ")
					}
					util.MaybeFatalf("Component `%s` is specified but failed to read %v state file(s): %v",
						comps, request.StateFilenames, err)
				}
			} else if !util.NoSuchFile(err) {
				log.Fatalf("Failed to read %v state files: %v", request.StateFilenames, err)
			}
		} else if parsed != nil {
			if parsed.Version == state.StateVersionV1 {
				if request.MigrateState || config.Force {
					if config.Verbose {
						log.Printf("Migrating v1 state `%s` to v2 format", parsedFilename)
					}
					converted, _, convErr := state.ConvertV1ToV2(parsed, stackManifest, componentsManifests, state.MigrateOptions{})
					if convErr != nil {
						log.Fatalf("Unable to migrate v1 state `%s`: %v", parsedFilename, convErr)
					}
					parsed = converted
				} else {
					log.Fatalf("State file `%s` is in legacy v1 format; run `hubctl state migrate %s %s` first (or pass `--migrate-state`)",
						parsedFilename, chosenManifestFilename, parsedFilename)
				}
			}
			// U1: Always load existing state on subsequent full and partial runs so deploymentId,
			// collaborative StackParameters, checkStateMatch, and v2 component outputs are preserved.
			stateManifest = parsed
			operationsHistory = parsed.Operations
		}

		var syncer func(*state.StateManifest)
		if request.SyncStackInstance && request.StackInstance != "" {
			syncer = hubSyncer(request)
		}
		stateUpdater = state.InitWriter(stateFiles, syncer)

		u, err := uuid.NewRandom()
		if err != nil {
			log.Fatalf("Unable to generate operation Id random v4 UUID: %v", err)
		}
		operationLogId = u.String()
	}

	deploymentIdParameterName := "hub.deploymentId"
	deploymentId := ""
	if stateManifest != nil {
		for _, p := range stateManifest.StackParameters {
			if p.Name == deploymentIdParameterName {
				deploymentId = util.String(p.Value)
				break
			}
		}
	}
	if deploymentId == "" {
		u, err := uuid.NewRandom()
		if err != nil {
			log.Fatalf("Unable to generate `hub.deploymentId` random v4 UUID: %v", err)
		}
		deploymentId = u.String()
	}

	// U9 (by spirit): Resolve hub.stackName from state -> $HUB_STACK_NAME -> util.PlainName(meta.Name)
	stackNameParameterName := "hub.stackName"
	stackName := ""
	if stateManifest != nil {
		for _, p := range stateManifest.StackParameters {
			if p.Name == stackNameParameterName {
				stackName = util.String(p.Value)
				break
			}
		}
	}
	if stackName == "" {
		stackName = os.Getenv(HubEnvVarHubStackName)
	}
	if stackName == "" {
		stackName = util.PlainName(stackManifest.Meta.Name)
	}

	extraExpansionValues := []manifest.Parameter{
		{Name: deploymentIdParameterName, Value: deploymentId},
		{Name: stackNameParameterName, Value: stackName},
	}

	stackParameters, errs := parameters.LockParameters(
		manifest.FlattenParameters(stackManifest.Parameters, chosenManifestFilename),
		extraExpansionValues,
		func(parameter manifest.Parameter) (interface{}, error) {
			return AskParameter(parameter, environment,
				request.Environment, request.StackInstance, request.Application,
				isDeploy)
		})
	if len(errs) > 0 {
		log.Fatalf("Failed to lock stack parameters:\n\t%s", util.Errors("\n\t", errs...))
	}

	if stateManifest != nil {
		checkStateMatch(stateManifest, stackManifest, stackParameters)
		state.MergeParsedStateParametersWithOptions(stateManifest, stackParameters, provides,
			request.PruneStateParameters, request.ResetStateParameters)
	}
	if stateManifest == nil && isDeploy {
		stateManifest = &state.StateManifest{
			Version: state.CurrentStateVersion,
			Meta: state.Metadata{
				Kind: stackManifest.Kind,
				Name: stackManifest.Meta.Name,
			},
			Components: make(map[string]*state.StateStep),
			Operations: operationsHistory,
		}
	}
	// Working in-memory state used for upstream output replay even when `--no-state` is set
	liveState := stateManifest
	if liveState == nil {
		liveState = &state.StateManifest{
			Version:    state.CurrentStateVersion,
			Lifecycle:  state.Lifecycle{Order: stackManifest.Lifecycle.Order},
			Components: make(map[string]*state.StateStep),
		}
	}

	addLockedParameter(stackParameters, deploymentIdParameterName, "DEPLOYMENT_ID", deploymentId)
	addLockedParameter(stackParameters, stackNameParameterName, "STACK_NAME", stackName)
	stackParametersNoLinks := parameters.ParametersWithoutLinks(stackParameters)

	order = stackManifest.Lifecycle.Order
	liveState.Lifecycle.Order = order

	offsetGuessed := false
	if isUndeploy {
		order = util.Reverse(order)

		if request.GuessComponent && stateManifest != nil && !isSomeComponents {
			for i, component := range order {
				if _, exist := stateManifest.Components[component]; exist {
					if i == 0 {
						break
					}
					if config.Verbose {
						log.Printf("State file has a state for `%[1]s` - setting `--offset %[1]s`", component)
					}
					request.OffsetComponent = component
					offsetGuessed = true
					break
				}
			}
		}
	}

	// E2: Expand `a...b`, `...b`, `a...` component ranges against execution `order`
	expandedComponents, err := ExpandComponentRangeSpecs(request.Components, order, isUndeploy)
	if err != nil {
		log.Fatalf("Invalid component selection: %v", err)
	}
	request.Components = expandedComponents

	if config.Verbose {
		printStartBlurb(request, chosenManifestFilename, stackManifest)
	}

	offsetComponentIndex := util.Index(order, request.OffsetComponent)
	limitComponentIndex := util.Index(order, request.LimitComponent)
	if offsetComponentIndex >= 0 && limitComponentIndex >= 0 &&
		limitComponentIndex < offsetComponentIndex && !offsetGuessed {
		log.Fatalf("Specified --limit %s (%d) is before specified --offset %s (%d) in component order",
			request.LimitComponent, limitComponentIndex, request.OffsetComponent, offsetComponentIndex)
	}
	hasRangeBounds := offsetComponentIndex >= 0 || limitComponentIndex >= 0
	inOffsetLimitRange := func(i int) bool {
		if offsetComponentIndex >= 0 && i < offsetComponentIndex {
			return false
		}
		if limitComponentIndex >= 0 && i > limitComponentIndex {
			return false
		}
		return true
	}
	skipComponent := func(i int, name string) bool {
		if len(request.Components) > 0 && hasRangeBounds {
			return !util.Contains(request.Components, name) && !inOffsetLimitRange(i)
		}
		if len(request.Components) > 0 {
			return !util.Contains(request.Components, name)
		}
		if hasRangeBounds {
			return !inOffsetLimitRange(i)
		}
		return false
	}

	checkComponentsSourcesExist(order, components, stackBaseDir, componentsBaseDir, skipComponent)
	checkLifecycleVerbs(order, components, componentsManifests, stackManifest.Lifecycle.Verbs, stackBaseDir, componentsBaseDir, skipComponent)

	failedComponents := make([]string, 0)

	if stateManifest != nil {
		stateManifest = state.UpdateOperation(stateManifest, operationLogId, request.Verb, "in-progress",
			map[string]interface{}{"args": os.Args})
	}

	ctx := watchInterrupt()
	interrupted := false

NEXT_COMPONENT:
	for componentIndex, componentName := range order {
		if ctx.Err() != nil {
			interrupted = true
			break
		}
		if skipComponent(componentIndex, componentName) {
			if config.Debug {
				log.Printf("Skip %s", componentName)
			}
			continue
		}

		if config.Verbose {
			log.Printf(util.HighlightColor("%s ***%s*** (%d/%d)"), maybeTestVerb(request.Verb, request.DryRun),
				componentName, componentIndex+1, len(components))
		}

		component := manifest.ComponentRefByName(components, componentName)
		componentManifest := manifest.ComponentManifestByRef(componentsManifests, component)

		// State v2: Replay upstream component outputs deterministically respecting lifecycle.order -> requires: -> depends:
		upstreamOrderedOutputs := state.ResolveComponentOutputs(
			liveState,
			stackManifest.Lifecycle.Order,
			componentName,
			componentManifest.Requires,
			component.Depends,
			isDeploy,
			provides,
			componentsManifests,
		)
		upstreamOutputsMap := parameters.OutputsFromList(upstreamOrderedOutputs)

		var updateStateComponentFailed func(string, bool)
		if stateManifest != nil {
			stateManifest = state.UpdateComponentStartTimestamp(stateManifest, componentName)
			updateStateComponentFailed = func(msg string, final bool) {
				stateManifest = state.UpdateComponentStatus(stateManifest, componentName, &componentManifest.Meta, "error", msg)
				stateManifest = state.UpdatePhase(stateManifest, operationLogId, componentName, "error")
				stateManifest.Provides = noEnvironmentProvides(provides)
				if !config.Force && !optionalComponent(&stackManifest.Lifecycle, componentName) {
					stateManifest = state.UpdateStackStatus(stateManifest, "incomplete", msg)
				}
				if final {
					stateManifest = state.UpdateOperation(stateManifest, operationLogId, request.Verb, "error", nil)
				}
				stateUpdater(stateManifest)
			}
		}

		if isDeploy && len(component.Depends) > 0 {
			failed := make([]string, 0, len(component.Depends))
			for _, dependency := range component.Depends {
				if util.Contains(failedComponents, dependency) {
					failed = append(failed, dependency)
				}
			}
			if len(failed) > 0 {
				maybeFatalIfMandatory(&stackManifest.Lifecycle, componentName,
					fmt.Sprintf("Component `%s` failed to %s: depends on failed optional component `%s`",
						componentName, request.Verb, strings.Join(failed, ", ")),
					updateStateComponentFailed)
				failedComponents = append(failedComponents, componentName)
				continue NEXT_COMPONENT
			}
		}

		expandedComponentParameters, expansionErrs := parameters.ExpandParametersOrdered(
			componentName, componentManifest.Meta.Kind, component.Depends,
			stackParameters, upstreamOrderedOutputs,
			manifest.FlattenParameters(componentManifest.Parameters, componentManifest.Meta.Name))
		expandedComponentParameters = addHubProvides(expandedComponentParameters, provides)
		allParameters := parameters.MergeParameters(stackParametersNoLinks, expandedComponentParameters)
		optionalParametersFalse := calculateOptionalFalseParameters(componentName, allParameters, optionalRequires)
		if len(optionalParametersFalse) > 0 {
			log.Printf("Surprisingly, let skip `%s` due to optional parameter %v evaluated to false", componentName, optionalParametersFalse)
			if stateManifest != nil {
				stateManifest = state.EraseComponentEmptyState(stateManifest, componentName)
			}
			continue NEXT_COMPONENT
		}
		if len(expansionErrs) > 0 {
			log.Printf("Component `%s` failed to %s", componentName, request.Verb)
			maybeFatalIfMandatory(&stackManifest.Lifecycle, componentName,
				fmt.Sprintf("Component `%s` parameters expansion failed:\n\t%s",
					componentName, util.Errors("\n\t", expansionErrs...)),
				updateStateComponentFailed)
			failedComponents = append(failedComponents, componentName)
			continue NEXT_COMPONENT
		}

		componentParameters := parameters.MergeParameters(make(parameters.LockedParameters), expandedComponentParameters)

		if optionalNotProvided, err := prepareComponentRequires(provides, stackManifest.Lifecycle.Order, componentName, componentManifest, allParameters, upstreamOutputsMap, optionalRequires, request.EnabledClouds); len(optionalNotProvided) > 0 || err != nil {
			if err != nil {
				if request.Verb == "undeploy" {
					util.Warn("%v", err)
				} else {
					maybeFatalIfMandatory(&stackManifest.Lifecycle, componentName, fmt.Sprintf("%v", err), updateStateComponentFailed)
					continue NEXT_COMPONENT
				}
			}
			if len(optionalNotProvided) > 0 {
				log.Printf("Skip %s due to unsatisfied optional requirements %v", componentName, optionalNotProvided)
				continue NEXT_COMPONENT
			}
		}

		if stateManifest != nil {
			if isDeploy {
				stateManifest = state.UpdateState(stateManifest, componentName,
					stackParameters, expandedComponentParameters,
					nil, nil, stackManifest.Outputs,
					noEnvironmentProvides(provides),
					false)
			}
			status := fmt.Sprintf("%sing", request.Verb)
			stateManifest = state.UpdateComponentStatus(stateManifest, componentName, &componentManifest.Meta, status, "")
			stateManifest = state.UpdateStackStatus(stateManifest, status, "")
			stateManifest = state.UpdatePhase(stateManifest, operationLogId, componentName, "in-progress")
			stateUpdater(stateManifest)
			stateUpdater("sync")
		}

		randomSize := 128
		if opts := componentManifest.Lifecycle.Options; opts != nil {
			if rnd := opts.Random; rnd != nil && rnd.Bytes > 0 {
				randomSize = rnd.Bytes
			}
		}
		randomStr, random, err := util.Random(randomSize)
		if err != nil {
			util.Warn("Unable to set %s: %v", HubEnvVarNameRandom, err)
		}
		componentDir := manifest.ComponentSourceDirFromRef(component, stackBaseDir, componentsBaseDir)

		verb := maybeTestVerb(request.Verb, request.DryRun)

		preHookVerb := fmt.Sprintf("pre-%s", verb)
		stdout, stderr, err := fireHooks(preHookVerb, stackBaseDir, componentDir, component,
			componentParameters, osEnv)
		if err != nil {
			if stateManifest != nil && request.WriteOplogToStateOnError {
				stateManifest = state.AppendOperationLog(stateManifest, operationLogId,
					fmt.Sprintf("%v%s", err, formatStdoutStderr(stdout, stderr)))
			}
			util.MaybeFatalf2(updateStateComponentFailed, "One of %s hooks failed. See logs", preHookVerb)
		}

		stdout, stderr, err = delegate(verb,
			component, componentManifest, componentParameters,
			componentDir, osEnv, randomStr, stackBaseDir)
		var rawOutputs parameters.RawOutputs
		ownComponentOutputs := make(parameters.CapturedOutputs)
		if err != nil {
			if stateManifest != nil && request.WriteOplogToStateOnError {
				stateManifest = state.AppendOperationLog(stateManifest, operationLogId,
					fmt.Sprintf("%v%s", err, formatStdoutStderr(stdout, stderr)))
			}
			if ctx.Err() != nil {
				interrupted = true
				if stateManifest != nil {
					stateManifest = state.UpdateComponentStatus(stateManifest, componentName, &componentManifest.Meta, "interrupted", err.Error())
					stateManifest = state.UpdatePhase(stateManifest, operationLogId, componentName, "interrupted")
				}
				break NEXT_COMPONENT
			}
			maybeFatalIfMandatory(&stackManifest.Lifecycle, componentName,
				fmt.Sprintf("Component `%s` failed to %s: %v", componentName, request.Verb, err),
				updateStateComponentFailed)
			failedComponents = append(failedComponents, componentName)
		} else if isDeploy {
			rawOutputsCaptured, componentOutputs, dynamicProvides, errs :=
				captureOutputs(componentName, componentDir, componentManifest, componentParameters,
					stdout, random)
			rawOutputs = rawOutputsCaptured
			if len(errs) > 0 {
				log.Printf("Component `%s` failed to %s", componentName, request.Verb)
				maybeFatalIfMandatory(&stackManifest.Lifecycle, componentName,
					fmt.Sprintf("Component `%s` outputs capture failed:\n\t%s",
						componentName, util.Errors("\n\t", errs...)),
					updateStateComponentFailed)
				failedComponents = append(failedComponents, componentName)
			}
			if len(componentOutputs) > 0 &&
				(config.Debug || (config.Verbose && len(request.Components) == 1)) {
				log.Print("Component outputs:")
				parameters.PrintCapturedOutputs(componentOutputs)
			}
			parameters.MergeOutputs(ownComponentOutputs, componentOutputs)

			if request.GitOutputs {
				if config.Debug || (config.Verbose && request.GitOutputsStatus) {
					log.Print("Checking Git status")
				}
				git := gitOutputs(componentName, componentDir, request.GitOutputsStatus)
				if config.Debug && len(git) > 0 {
					log.Print("Implicit Git outputs added:")
					parameters.PrintCapturedOutputs(git)
				}
				parameters.MergeOutputs(ownComponentOutputs, git)
			}

			componentComplexOutputs := captureProvides(component, stackBaseDir, componentsBaseDir,
				componentManifest.Provides, componentOutputs)
			if len(componentComplexOutputs) > 0 &&
				(config.Debug || (config.Verbose && len(request.Components) == 1)) {
				log.Print("Component additional outputs captured:")
				parameters.PrintCapturedOutputs(componentComplexOutputs)
			}
			parameters.MergeOutputs(ownComponentOutputs, componentComplexOutputs)

			mergeProvides(provides, componentName, append(dynamicProvides, componentManifest.Provides...), ownComponentOutputs)
		} else if isUndeploy {
			eraseProvides(provides, componentName)
			liveState = state.ClearComponentOutputs(liveState, componentName, stackParameters, stackManifest.Outputs, noEnvironmentProvides(provides))
		}

		postHookVerb := fmt.Sprintf("post-%s", verb)
		stdout, stderr, err = fireHooks(postHookVerb, stackBaseDir, componentDir, component,
			componentParameters, osEnv)
		if err != nil {
			if stateManifest != nil && request.WriteOplogToStateOnError {
				stateManifest = state.AppendOperationLog(stateManifest, operationLogId,
					fmt.Sprintf("%v%s", err, formatStdoutStderr(stdout, stderr)))
			}
			util.MaybeFatalf2(updateStateComponentFailed, "One of %s hooks failed. See logs", postHookVerb)
		}

		if ctx.Err() != nil {
			interrupted = true
			break
		}

		if isDeploy {
			final := componentIndex == len(order)-1
			liveState = state.UpdateState(liveState, componentName,
				stackParameters, expandedComponentParameters,
				rawOutputs, ownComponentOutputs, stackManifest.Outputs,
				noEnvironmentProvides(provides), final)
			if stateManifest != nil {
				stateManifest = liveState
			}
		}

		if err == nil && isDeploy {
			readyOrdered := state.ResolveComponentOutputs(
				liveState,
				stackManifest.Lifecycle.Order,
				componentName,
				componentManifest.Requires,
				component.Depends,
				false, // include own outputs for component readyConditions
				provides,
				componentsManifests,
			)
			err = waitForReadyConditions(ctx, componentManifest.Lifecycle.ReadyConditions, componentParameters, parameters.OutputsFromList(readyOrdered), component.Depends)
			if err != nil {
				if ctx.Err() != nil {
					interrupted = true
					break
				}
				log.Printf("Component `%s` failed to %s", componentName, request.Verb)
				maybeFatalIfMandatory(&stackManifest.Lifecycle, componentName,
					fmt.Sprintf("Component `%s` ready condition failed: %v", componentName, err),
					updateStateComponentFailed)
				failedComponents = append(failedComponents, componentName)
			}
		}

		if err == nil && config.Verbose {
			log.Printf("Component `%s` completed %s", componentName, request.Verb)
		}

		if stateManifest != nil {
			if !util.Contains(failedComponents, componentName) {
				stateManifest = state.UpdateComponentStatus(stateManifest, componentName, &componentManifest.Meta,
					fmt.Sprintf("%sed", request.Verb), "")
				stateManifest = state.UpdatePhase(stateManifest, operationLogId, componentName, "success")
				stateUpdater(stateManifest)
			}
		}
	}

	if ctx.Err() != nil {
		interrupted = true
	}

	if interrupted {
		if stateManifest != nil {
			stateManifest = state.UpdateStackStatus(stateManifest, "interrupted", "Lifecycle operation interrupted")
			stateManifest = state.UpdateOperation(stateManifest, operationLogId, request.Verb, "interrupted", nil)
			stateUpdater(stateManifest)
			stateUpdater("sync")
		}
		util.Done()
		os.Exit(130)
	}

	stackReadyConditionFailed := false
	allReplayedOutputs := state.ReplayAllOutputs(liveState, stackManifest.Lifecycle.Order)
	if isDeploy {
		err := waitForReadyConditions(ctx, stackManifest.Lifecycle.ReadyConditions, stackParameters, parameters.OutputsFromList(allReplayedOutputs), nil)
		if err != nil {
			message := fmt.Sprintf("Stack ready condition failed: %v", err)
			if stateManifest != nil {
				stateManifest = state.UpdateStackStatus(stateManifest, "incomplete", message)
				stateManifest = state.UpdateOperation(stateManifest, operationLogId, request.Verb, "error", nil)
				stateUpdater(stateManifest)
			}
			util.MaybeFatalf("%s", message)
			stackReadyConditionFailed = true
		}
	}

	if stateManifest != nil {
		if !stackReadyConditionFailed {
			status, message := calculateStackStatus(stackManifest, stateManifest, request.Verb)
			stateManifest = state.UpdateStackStatus(stateManifest, status, message)
			stateManifest = state.UpdateOperation(stateManifest, operationLogId, request.Verb, "success", nil)
			stateUpdater(stateManifest)
		}
		stateUpdater("sync")
	}

	var stackOutputs []parameters.ExpandedOutput
	if stateManifest != nil {
		stackOutputs = stateManifest.StackOutputs
	} else {
		stackOutputs = parameters.ExpandRequestedOutputsFromList(stackParameters, allReplayedOutputs, stackManifest.Outputs, false)
	}

	if config.Verbose {
		if isDeploy {
			provides2 := noEnvironmentProvides(provides)
			if len(provides2) > 0 {
				log.Printf("%s provides:", util.Title(stackManifest.Kind))
				util.PrintDeps(provides2)
			}
			printStackOutputs(stackOutputs)
		}
		printEndBlurb(request, stackManifest)
	}
}

func optionalComponent(lifecycle *manifest.Lifecycle, componentName string) bool {
	return (len(lifecycle.Mandatory) > 0 && !util.Contains(lifecycle.Mandatory, componentName)) ||
		util.Contains(lifecycle.Optional, componentName)
}

func maybeFatalIfMandatory(lifecycle *manifest.Lifecycle, componentName string, msg string, cleanup func(string, bool)) {
	if optionalComponent(lifecycle, componentName) {
		util.Warn("%s", msg)
		if cleanup != nil {
			cleanup(msg, false)
		}
	} else {
		util.MaybeFatalf2(cleanup, "%s", msg)
	}
}

func addLockedParameter(params parameters.LockedParameters, name, env, value string) {
	if p, exist := params[name]; !exist || util.Empty(p.Value) {
		if exist && p.Env != "" {
			env = p.Env
		}
		if config.Debug {
			log.Printf("Adding implicit parameter %s = `%s` (env: %s)", name, value, env)
		}
		params[name] = parameters.LockedParameter{Name: name, Value: value, Env: env}
	}
}

func addLockedParameter2(params []parameters.LockedParameter, name, env, value string) []parameters.LockedParameter {
	for i := range params {
		p := &params[i]
		if p.Name == name {
			if p.Env == "" {
				p.Env = env
			}
			if util.Empty(p.Value) {
				p.Value = value
			}
			return params
		}
	}
	if config.Debug {
		log.Printf("Adding implicit parameter %s = `%s` (env: %s)", name, value, env)
	}
	return append(params, parameters.LockedParameter{Name: name, Value: value, Env: env})
}

func addHubProvides(params []parameters.LockedParameter, provides map[string][]string) []parameters.LockedParameter {
	return addLockedParameter2(params, "hub.provides", "HUB_PROVIDES", strings.Join(util.SortedKeys2(provides), " "))
}

func maybeTestVerb(verb string, test bool) string {
	if test {
		return verb + "-test"
	}
	return verb
}

// U2: Hook search path (componentDir -> stackBaseDir -> bin -> .hubctl -> .hub -> extensions -> PATH)
// and execution inside `componentDir` with HUB_COMPONENT_DIR & HUB_BASE_DIR set.
func fireHooks(trigger, stackBaseDir, componentDir string, component *manifest.ComponentRef,
	componentParameters parameters.LockedParameters, osEnv []string) ([]byte, []byte, error) {
	hooks := findHooksByTrigger(trigger, component.Hooks)
	if len(hooks) == 0 {
		return nil, nil, nil
	}

	searchDirs := []string{
		componentDir,
		stackBaseDir,
		filepath.Join(stackBaseDir, "bin"),
		filepath.Join(stackBaseDir, ".hubctl"),
		filepath.Join(stackBaseDir, ".hubctl", "bin"),
		filepath.Join(stackBaseDir, ".hub"),
		filepath.Join(stackBaseDir, ".hub", "bin"),
	}
	searchDirs = append(searchDirs, ext.ExtensionDirs()...)
	searchDirs = append(searchDirs, filepath.SplitList(os.Getenv("PATH"))...)

	for _, hook := range hooks {
		script, err := findScript(hook.File, searchDirs...)
		if err != nil || script == "" {
			if hook.Error == "ignore" {
				log.Printf("Error ignored locating hook `%s`: %v", hook.File, err)
				continue
			}
			log.Printf("Error: unable to locate hook script `%s`: %v", hook.File, err)
			if err == nil {
				err = os.ErrNotExist
			}
			return nil, nil, err
		}
		log.Printf("Running %s script: %s", trigger, util.HighlightColor(hook.File))
		if hook.Brief != "" {
			log.Printf("Brief: %s", hook.Brief)
		}
		if config.Verbose && len(componentParameters) > 0 {
			log.Print("Environment:")
			parameters.PrintLockedParameters(componentParameters)
		}
		stdout, stderr, err := delegateHook(script, stackBaseDir, componentDir, component, componentParameters, osEnv)
		if err != nil {
			if strings.Contains(err.Error(), "permission denied") {
				log.Print("Error: permission denied (file not executable)")
				return stdout, stderr, err
			} else if hook.Error == "ignore" {
				log.Printf("Error ignored: %s", err.Error())
				continue
			}
			log.Printf("Error: %s", err.Error())
			return stdout, stderr, err
		}
	}

	return nil, nil, nil
}

func findHooksByTrigger(trigger string, hooks []manifest.Hook) []manifest.Hook {
	matches := make([]manifest.Hook, 0)
	for i := range hooks {
		hook := hooks[i]
		for t := range hook.Triggers {
			matched, _ := filepath.Match(hook.Triggers[t], trigger)
			if matched {
				matches = append(matches, hook)
				break
			}
		}
	}
	return matches
}

func findScript(script string, dirs ...string) (string, error) {
	var result string
	if filepath.IsAbs(script) {
		dir, f := filepath.Split(script)
		found, err := probeScript(dir, f)
		if err != nil {
			return "", err
		}
		if found == "" {
			return "", os.ErrNotExist
		}
		result = filepath.Join(dir, found)
	} else {
		for _, dir := range dirs {
			if dir == "" {
				continue
			}
			candidate := filepath.Join(dir, script)
			d, f := filepath.Split(candidate)
			found, _ := probeScript(d, f)
			if found != "" {
				result = filepath.Join(d, found)
				break
			}
		}
	}
	if result == "" {
		return "", os.ErrNotExist
	}
	if !filepath.IsAbs(result) {
		abs, err := filepath.Abs(result)
		if err != nil {
			return "", err
		}
		result = abs
	}
	return result, nil
}

func delegateHook(script, stackDir, componentDir string, component *manifest.ComponentRef,
	componentParameters parameters.LockedParameters, osEnv []string) ([]byte, []byte, error) {

	execDir := componentDir
	if execDir == "" {
		execDir = component.Source.Dir
	}
	if !filepath.IsAbs(execDir) {
		abs, err := filepath.Abs(filepath.Join(stackDir, execDir))
		if err != nil {
			return nil, nil, err
		}
		execDir = abs
	}

	processEnv := parametersInEnvWithDir(component, componentParameters, stackDir, execDir)
	command := &exec.Cmd{
		Path: script,
		Args: []string{script},
		Dir:  execDir,
		Env:  mergeOsEnviron(osEnv, processEnv),
	}
	return execImplementation(command, false, true)
}

func delegate(verb string, component *manifest.ComponentRef, componentManifest *manifest.Manifest,
	componentParameters parameters.LockedParameters,
	dir string, osEnv []string, random string, baseDir string) ([]byte, []byte, error) {

	if config.Debug && len(componentParameters) > 0 {
		log.Print("Component parameters:")
		parameters.PrintLockedParameters(componentParameters)
	}

	componentName := manifest.ComponentQualifiedNameFromRef(component)
	errs := processTemplates(component, &componentManifest.Templates, componentParameters, nil, dir)
	if len(errs) > 0 {
		return nil, nil, fmt.Errorf("Failed to process templates:\n\t%s", util.Errors("\n\t", errs...))
	}

	processEnv := parametersInEnvWithDir(component, componentParameters, baseDir, dir)
	impl, err := findImplementation(dir, verb, componentManifest)
	if err != nil {
		if componentManifest.Lifecycle.Bare == "allow" {
			if config.Verbose {
				log.Printf("Skip `%s`: %v", componentName, err)
			}
			return nil, nil, nil
		}
		return nil, nil, err
	}
	skaffoldEnvironment := skaffoldEnv(impl, processEnv)
	impl.Env = mergeOsEnviron(osEnv, processEnv, randomEnv(random), skaffoldEnvironment)
	if config.Debug && len(processEnv) > 0 {
		log.Print("Component environment:")
		printEnvironment(processEnv)
		printEnvironment(skaffoldEnvironment)
		if config.Trace {
			log.Print("Full process environment:")
			printEnvironment(impl.Env)
		}
	}

	stdout, stderr, err := execImplementation(impl, false, true)
	return stdout, stderr, err
}

func randomEnv(random string) []string {
	if random == "" {
		return nil
	}
	return []string{fmt.Sprintf("%s=%s", HubEnvVarNameRandom, random)}
}

func skaffoldEnv(impl *exec.Cmd, processEnv []string) []string {
	if len(impl.Args) > 0 && impl.Args[0] == "skaffold" {
		for _, envEntry := range processEnv {
			if strings.HasPrefix(envEntry, SkaffoldKubeContextEnvVarName+"=") {
				return nil
			}
		}
		for _, envEntry := range processEnv {
			for _, domainVar := range []string{"DOMAIN_NAME", "DOMAIN"} {
				if strings.HasPrefix(envEntry, domainVar+"=") {
					kv := strings.SplitN(envEntry, "=", 2)
					return []string{fmt.Sprintf("%s=%s", SkaffoldKubeContextEnvVarName, kv[1])}
				}
			}
		}
	}
	return nil
}

func parametersInEnv(component *manifest.ComponentRef, componentParameters parameters.LockedParameters, baseDir string) []string {
	return parametersInEnvWithDir(component, componentParameters, baseDir, "")
}

func parametersInEnvWithDir(component *manifest.ComponentRef, componentParameters parameters.LockedParameters, baseDir, resolvedComponentDir string) []string {
	componentName := manifest.ComponentQualifiedNameFromRef(component)
	envParameters := make([]string, 0)
	envSetBy := make(map[string]string)
	envValue := make(map[string]string)
	for _, parameter := range componentParameters {
		if parameter.Env == "" {
			continue
		}
		currentValue := strings.TrimSpace(util.MaybeJson(parameter.Value))
		envParameters = append(envParameters, fmt.Sprintf("%s=%s", parameter.Env, currentValue))
		name := parameter.QName()
		setBy, exist := envSetBy[parameter.Env]
		if exist {
			prevValue := envValue[parameter.Env]
			if prevValue != currentValue {
				util.Warn("Env var `%s=%s` set by `%s` overridden by `%s` to `%s`",
					parameter.Env, prevValue, setBy, name, currentValue)
			}
		}
		envSetBy[parameter.Env] = name
		envValue[parameter.Env] = currentValue
	}

	envComponentName := "COMPONENT_NAME"
	if setBy, exist := envSetBy[envComponentName]; !exist {
		envParameters = append(envParameters, fmt.Sprintf("%s=%s", envComponentName, componentName))
	} else if config.Debug && envValue[envComponentName] != componentName {
		log.Printf("Component `%s` env var `%s=%s` set by `%s`",
			componentName, envComponentName, envValue[envComponentName], setBy)
	}

	if baseDir != "" && !filepath.IsAbs(baseDir) {
		if abs, err := filepath.Abs(baseDir); err == nil {
			baseDir = abs
		} else {
			util.Warn("Unable to take absolute path for %s (%s): %v", HubEnvVarNameStackBasedir, baseDir, err)
		}
	}

	componentDir := resolvedComponentDir
	if componentDir == "" {
		if filepath.IsAbs(component.Source.Dir) {
			componentDir = component.Source.Dir
		} else {
			componentDir = filepath.Join(baseDir, component.Source.Dir)
		}
	}
	if componentDir != "" && !filepath.IsAbs(componentDir) {
		if abs, err := filepath.Abs(componentDir); err == nil {
			componentDir = abs
		} else {
			util.Warn("Unable to set absolute path for %s (%s): %v", HubEnvVarNameComponentDir, componentName, err)
		}
	}

	envParameters = append(envParameters, fmt.Sprintf("%s=%s", HubEnvVarNameComponentName, componentName))
	if componentDir != "" {
		envParameters = append(envParameters, fmt.Sprintf("%s=%s", HubEnvVarNameComponentDir, componentDir))
	}
	if baseDir != "" {
		envParameters = append(envParameters, fmt.Sprintf("%s=%s", HubEnvVarNameStackBasedir, baseDir))
	}

	return mergeOsEnviron(envParameters)
}
