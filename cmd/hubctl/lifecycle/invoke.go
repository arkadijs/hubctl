// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"fmt"
	"log"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

func Invoke(request *Request) error {
	stackManifest, componentsManifests, _, err := manifest.ParseManifest(request.ManifestFilenames)
	if err != nil {
		return fmt.Errorf("Unable to parse: %v", err)
	}

	additionalEnvironment, err := util.ParseKvList(request.EnvironmentOverrides)
	if err != nil {
		return fmt.Errorf("Unable to parse additional environment variables `%s`: %v", request.EnvironmentOverrides, err)
	}

	osEnv, err := initOsEnv(request.OsEnvironmentMode)
	if err != nil {
		return fmt.Errorf("Unable to parse OS environment setup: %v", err)
	}

	stateFiles, errs := storage.Check(request.StateFilenames, "state")
	if len(errs) > 0 {
		if err := util.MaybeError("Unable to check state file: %v", util.Errors2(errs...)); err != nil {
			return err
		}
	}

	order, err := manifest.GenerateLifecycleOrder(stackManifest)
	if err != nil {
		return err
	}
	stackManifest.Lifecycle.Order = order

	stackBaseDir, err := util.Basedir(request.ManifestFilenames)
	if err != nil {
		return err
	}
	componentsBaseDir := request.ComponentsBaseDir
	if componentsBaseDir == "" {
		componentsBaseDir = stackBaseDir
	}

	if err := manifest.CheckComponentsExist(stackManifest.Components, request.Component); err != nil {
		return err
	}
	component := manifest.ComponentRefByName(stackManifest.Components, request.Component)
	componentName := manifest.ComponentQualifiedNameFromRef(component)
	componentManifest := manifest.ComponentManifestByRef(componentsManifests, component)
	if err := checkVerbs(request.Component, componentManifest.Lifecycle.Verbs, request.Verb); err != nil {
		return err
	}

	st, err := state.ParseState(stateFiles)
	if err != nil {
		if err := util.MaybeError("Unable to load component `%s` state: %v",
			request.Component, err); err != nil {
			return err
		}
	}
	stackParameters := make(parameters.LockedParameters)
	var orderedOutputs []parameters.CapturedOutput
	if st != nil {
		state.MergeParsedStateParametersAndProvides(st, stackParameters, nil)
		orderedOutputs = state.ResolveComponentOutputs(
			st, stackManifest.Lifecycle.Order, request.Component,
			componentManifest.Requires, component.Depends, false,
			st.Provides, componentsManifests,
		)
	}

	if config.Verbose {
		log.Printf("Invoke `%s` on `%s` with %v manifest and %v state",
			request.Verb, request.Component, request.ManifestFilenames, request.StateFilenames)
	}

	expandedComponentParameters, errs := parameters.ExpandParametersOrdered(componentName, componentManifest.Meta.Kind, component.Depends,
		stackParameters, orderedOutputs, manifest.FlattenParameters(componentManifest.Parameters, componentManifest.Meta.Name))
	if len(errs) > 0 {
		if err := util.MaybeError("Component `%s` parameters expansion failed:\n\t%s",
			componentName, util.Errors("\n\t", errs...)); err != nil {
			return err
		}
	}
	componentParameters := parameters.MergeParameters(make(parameters.LockedParameters), expandedComponentParameters)

	if config.Debug {
		log.Print("Component parameters:")
		parameters.PrintLockedParameters(componentParameters)
	}

	dir, err := manifest.ComponentSourceDirFromRef(component, stackBaseDir, componentsBaseDir)
	if err != nil {
		return err
	}
	if config.Debug {
		log.Printf("Component `%s` directory: %s", request.Component, dir)
	}
	impl, err := findImplementation(dir, request.Verb, componentManifest)
	if err != nil {
		return fmt.Errorf("Failed to %s %s: %v", request.Verb, request.Component, err)
	}
	processEnv := mergeOsEnviron(
		parametersInEnv(component, componentParameters, stackBaseDir),
		additionalEnvironmentToList(additionalEnvironment))
	impl.Env = mergeOsEnviron(osEnv, processEnv)
	if config.Debug && len(processEnv) > 0 {
		log.Print("Component environment:")
		printEnvironment(processEnv)
		if config.Trace {
			log.Print("Full process environment:")
			printEnvironment(impl.Env)
		}
	}

	_, _, err = execImplementation(impl, true, false)

	if err != nil {
		return util.MaybeError("Failed to %s %s: %v", request.Verb, request.Component, err)
	}
	return nil
}

func additionalEnvironmentToList(env map[string]string) []string {
	list := make([]string, 0, len(env))
	for k, v := range env {
		list = append(list, fmt.Sprintf("%s=%s", k, v))
	}
	return list
}
