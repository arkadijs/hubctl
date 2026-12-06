// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"fmt"
	"log"
	"os"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

func Render(manifestFilenames, stateFilenames []string, componentName,
	templateKind, additionalParametersStr string, templates []string) error {

	var stackManifest *manifest.Manifest
	var componentsManifests []manifest.Manifest
	if len(manifestFilenames) > 0 {
		var err error
		stackManifest, componentsManifests, _, err = manifest.ParseManifest(manifestFilenames)
		if err != nil {
			return fmt.Errorf("Unable to parse: %v", err)
		}
	}

	additionalKV, err := util.ParseKvList(additionalParametersStr)
	if err != nil {
		return fmt.Errorf("Unable to parse additional parameters `%s`: %v", additionalParametersStr, err)
	}

	stateFiles, errs := storage.Check(stateFilenames, "state")
	if len(errs) > 0 {
		return fmt.Errorf("Unable to check state files: %s", util.Errors2(errs...))
	}

	dir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("Unable to determine current working directory: %v", err)
	}

	if config.Debug {
		componentNamePrint := "*stack*"
		if componentName != "" {
			componentNamePrint = componentName
		}
		log.Printf("Render `%s` %s templates %v in `%s` with `%s` additional parameters and %v state",
			componentNamePrint, templateKind, templates, dir, additionalParametersStr, stateFilenames)
	}

	additionalParameters := make([]parameters.LockedParameter, 0, len(additionalKV))
	for k, v := range additionalKV {
		additionalParameters = append(additionalParameters, parameters.LockedParameter{
			Component: componentName,
			Name:      k,
			Value:     v,
		})
	}

	var params parameters.LockedParameters
	var orderedOutputs []parameters.CapturedOutput

	if stackManifest != nil && componentName != "" {
		order, err := manifest.GenerateLifecycleOrder(stackManifest)
		if err != nil {
			return err
		}
		stackManifest.Lifecycle.Order = order
		if err := manifest.CheckComponentsExist(stackManifest.Components, componentName); err != nil {
			return err
		}
		component := manifest.ComponentRefByName(stackManifest.Components, componentName)
		componentManifest := manifest.ComponentManifestByRef(componentsManifests, component)

		st, err := state.ParseState(stateFiles)
		if err != nil {
			if err := util.MaybeError("Failed to read %v state files to load component `%s` state: %v",
				stateFilenames, componentName, err); err != nil {
				return err
			}
		}
		stackParameters := make(parameters.LockedParameters)
		if st != nil {
			state.MergeParsedStateParametersAndProvides(st, stackParameters, nil)
			orderedOutputs = state.ResolveComponentOutputs(
				st, stackManifest.Lifecycle.Order, componentName,
				componentManifest.Requires, component.Depends, false,
				st.Provides, componentsManifests,
			)
		}
		expandedComponentParameters, errs := parameters.ExpandParametersOrdered(
			componentName, componentManifest.Meta.Kind, component.Depends,
			stackParameters, orderedOutputs,
			manifest.FlattenParameters(componentManifest.Parameters, componentManifest.Meta.Name))
		if len(errs) > 0 {
			if err := util.MaybeError("Component `%s` parameters expansion failed:\n\t%s",
				componentName, util.Errors("\n\t", errs...)); err != nil {
				return err
			}
		}
		params = parameters.MergeParameters(stackParameters, expandedComponentParameters, additionalParameters)
	} else {
		st, err := state.ParseState(stateFiles)
		if err != nil {
			return fmt.Errorf("Unable to load state: %s", err)
		}
		stateParameters := st.StackParameters
		if componentName != "" && st.Components != nil {
			step, exist := st.Components[componentName]
			if exist {
				stateParameters = step.Parameters
			} else {
				util.Warn("Component `%s` state doesn't exist; using stack-level parameters and outputs instead", componentName)
			}
			orderedOutputs = state.ResolveComponentOutputs(st, st.Lifecycle.Order, componentName, nil, nil, false, st.Provides, componentsManifests)
		} else {
			orderedOutputs = state.ReplayAllOutputs(st, st.Lifecycle.Order)
		}
		params = parameters.ParametersFromList(stateParameters)
		if len(additionalParameters) > 0 {
			params = parameters.MergeParameters(params, additionalParameters)
		}
	}

	outputs := parameters.OutputsFromList(orderedOutputs)
	if config.Debug {
		log.Print("Render parameters:")
		parameters.PrintLockedParameters(params)
		if len(outputs) > 0 {
			log.Print("---")
			parameters.PrintCapturedOutputs(outputs)
		}
	}

	templateSetup := manifest.TemplateSetup{
		Kind:  templateKind,
		Files: templates,
	}

	if componentName == "" {
		componentName = "*stack*"
	}
	ref := &manifest.ComponentRef{Name: componentName}
	if stackManifest != nil && componentName != "*stack*" {
		if found := manifest.ComponentRefByName(stackManifest.Components, componentName); found != nil {
			ref = found
		}
	}
	errs = processTemplatesOrdered(ref, &templateSetup, params, orderedOutputs, true, dir)
	if len(errs) > 0 {
		return util.MaybeError("Failed to process `%s` templates:\n\t%s",
			componentName, util.Errors("\n\t", errs...))
	}
	return nil
}
