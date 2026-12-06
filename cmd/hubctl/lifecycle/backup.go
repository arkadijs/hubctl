// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

func BackupCreate(request *Request, bundles []string, jsonOutput, allowPartial bool) error {
	if len(request.StateFilenames) == 0 {
		return errors.New("Backup without state file(s) is not implemented; try --state")
	}

	verb := maybeTestVerb(request.Verb, request.DryRun)

	if len(bundles) == 0 && config.Verbose && !config.Debug {
		config.Verbose = false
		config.AggWarnings = false
	}

	stackManifest, componentsManifests, _, err := manifest.ParseManifest(request.ManifestFilenames)
	if err != nil {
		return fmt.Errorf("Unable to create backup: %v", err)
	}

	osEnv, err := initOsEnv(request.OsEnvironmentMode)
	if err != nil {
		return fmt.Errorf("Unable to parse OS environment setup: %v", err)
	}

	stackBaseDir, err := util.Basedir(request.ManifestFilenames)
	if err != nil {
		return err
	}
	componentsBaseDir := request.ComponentsBaseDir
	if componentsBaseDir == "" {
		componentsBaseDir = stackBaseDir
	}

	order, err := manifest.GenerateLifecycleOrder(stackManifest)
	if err != nil {
		return err
	}
	stackManifest.Lifecycle.Order = order
	components := stackManifest.Components
	if err := checkComponentsManifests(components, componentsManifests); err != nil {
		return err
	}
	if len(request.Components) > 0 {
		if err := manifest.CheckComponentsExist(components, request.Components...); err != nil {
			return err
		}
		components = make([]manifest.ComponentRef, 0, len(request.Components))
		for _, componentName := range request.Components {
			componentRef := manifest.ComponentRefByName(stackManifest.Components, componentName)
			components = append(components, *componentRef)
		}
		order = request.Components
	}
	if err := checkComponentsSourcesExist(order, components, stackBaseDir, componentsBaseDir, nil); err != nil {
		return err
	}
	if len(request.Components) == 0 {
		if err := checkLifecycleOrder(components, stackManifest.Lifecycle); err != nil {
			return err
		}
	}

	implementsBackup := make([]string, 0, len(order))
	for _, componentName := range order {
		component := manifest.ComponentRefByName(components, componentName)
		componentManifest := manifest.ComponentManifestByRef(componentsManifests, component)
		if util.Contains(componentManifest.Lifecycle.Verbs, request.Verb) {
			dir, err := manifest.ComponentSourceDirFromRef(component, stackBaseDir, componentsBaseDir)
			if err != nil {
				return err
			}
			impl, _ := probeImplementation(dir, verb, componentManifest)
			if impl {
				implementsBackup = append(implementsBackup, manifest.ComponentQualifiedNameFromRef(component))
			}
		}
	}
	if len(request.Components) == 0 && len(implementsBackup) == 0 {
		return fmt.Errorf("No component implements `%s` verb", verb)
	}
	if len(request.Components) > 0 && len(request.Components) != len(implementsBackup) {
		var notImplemented []string
		for _, componentName := range request.Components {
			if !util.Contains(implementsBackup, componentName) {
				notImplemented = append(notImplemented, componentName)
			}
		}
		return fmt.Errorf("Component(s) `%s` do not implement `%s` verb", strings.Join(notImplemented, "`, `"), verb)
	}

	optionalRequires := parseRequiresTunning(stackManifest.Lifecycle.Requires)
	requiresOfOptionalComponents := calculateRequiresOfOptionalComponents(componentsManifests, &stackManifest.Lifecycle, stackManifest.Requires)
	stackRequires := maybeOmitCloudRequires(stackManifest.Requires, request.EnabledClouds)
	stackProvides, err := checkStackRequires(stackRequires, optionalRequires, requiresOfOptionalComponents)
	if err != nil {
		return err
	}

	stateFiles, errs := storage.Check(request.StateFilenames, "state")
	if len(errs) > 0 {
		if err := util.MaybeError("Unable to check state files: %v", util.Errors2(errs...)); err != nil {
			return err
		}
	}

	var bundleFiles *storage.Files
	if len(bundles) > 0 {
		checked, errs := storage.Check(bundles, "backup bundle")
		if len(errs) > 0 {
			if err := util.MaybeError("Unable to check backup bundle files: %v", util.Errors2(errs...)); err != nil {
				return err
			}
		}
		bundleFiles = checked
	}

	if config.Verbose {
		printBackupStartBlurb(request, bundles)
	}

	parsedState, err := state.ParseState(stateFiles)
	if err != nil {
		if err := util.MaybeError("Unable to load state %v: %v", request.StateFilenames, err); err != nil {
			return err
		}
	}

	if config.Verbose {
		log.Printf("%s %v", util.Title(verb), implementsBackup)
	}

	bundle := state.BackupManifest{
		Version:    1,
		Kind:       "backup",
		Components: make(map[string]state.ComponentBackup),
	}
	failedComponents := make([]string, 0)

	for componentIndex, componentName := range implementsBackup {
		if config.Verbose {
			log.Printf("%s ***%s*** (%d/%d)", verb, componentName, componentIndex+1, len(implementsBackup))
		}

		component := manifest.ComponentRefByName(components, componentName)
		componentManifest := manifest.ComponentManifestByRef(componentsManifests, component)

		// TODO Should we reload new parameters from elaborate to allow for component's source mismatch?
		// Or it will encourage bad practice?
		stackParameters := make(parameters.LockedParameters)
		var orderedOutputs []parameters.CapturedOutput
		provides := util.CopyMap2(stackProvides)
		if parsedState != nil {
			state.MergeParsedStateParametersAndProvides(parsedState, stackParameters, provides)
			orderedOutputs = state.ResolveComponentOutputs(
				parsedState, stackManifest.Lifecycle.Order, componentName,
				componentManifest.Requires, component.Depends, false,
				provides, componentsManifests,
			)
		}
		allOutputs := parameters.OutputsFromList(orderedOutputs)

		expandedComponentParameters, errs := parameters.ExpandParametersOrdered(componentName, componentManifest.Meta.Kind, component.Depends,
			stackParameters, orderedOutputs,
			manifest.FlattenParameters(componentManifest.Parameters, componentManifest.Meta.Name))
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

		if _, err := prepareComponentRequires(provides, stackManifest.Lifecycle.Order, componentName, componentManifest, stackParameters, allOutputs, optionalRequires, request.EnabledClouds); err != nil {
			util.Warn("Component `%s` requires setup failed: %v", componentName, err)
		}

		dir, err := manifest.ComponentSourceDirFromRef(component, stackBaseDir, componentsBaseDir)
		if err != nil {
			return err
		}
		stdout, _, err := delegate(verb, component, componentManifest, componentParameters, dir, osEnv, "", stackBaseDir)

		var rawOutputs parameters.RawOutputs
		if len(stdout) > 0 {
			rawOutputs = parseTextOutput(stdout)
		}
		status := "error"
		if err != nil || len(rawOutputs) == 0 {
			if err == nil {
				err = errors.New("no outputs emitted by the component")
			}
			log.Printf("Component `%s` failed to %s: %v", componentName, verb, err)
			failedComponents = append(failedComponents, componentName)
			if !allowPartial {
				break
			}
		} else {
			status = "success"
			log.Printf("Component `%s` completed %s", componentName, verb)
		}
		kind, exist := rawOutputs["kind"]
		if !exist || kind == "" {
			kind = componentName
		}
		timestamp := time.Now()
		timestampStr, exist := rawOutputs["timestamp"]
		if exist && timestampStr != "" {
			timestamp2, err := time.Parse(time.RFC3339, timestampStr)
			if err != nil {
				util.Warn("Unable to parse timestamp `%s` emitted by component `%s`: %v; using current time",
					timestampStr, componentName, err)
			} else {
				timestamp = timestamp2
			}
		}
		delete(rawOutputs, "kind")
		delete(rawOutputs, "timestamp")
		outputs := make([]parameters.CapturedOutput, 0, len(rawOutputs))
		for name, value := range rawOutputs {
			outputs = append(outputs, parameters.CapturedOutput{Name: name, Value: value})
		}
		bundle.Components[componentName] = state.ComponentBackup{
			Timestamp: timestamp,
			Status:    status,
			Kind:      kind,
			Outputs:   outputs,
		}
	}

	if len(failedComponents) > 0 {
		log.Printf("Component(s) failed to %s: %v", verb, failedComponents)
		if allowPartial && len(failedComponents) < len(implementsBackup) {
			bundle.Status = "partial"
		} else {
			bundle.Status = "error"
		}
	} else {
		bundle.Status = "success"
	}
	bundle.Timestamp = time.Now()

	format := "yaml"
	marshall := yaml.Marshal
	if jsonOutput {
		format = "json"
		marshall = json.Marshal
	}
	bytes, err := marshall(&bundle)
	if err != nil {
		return fmt.Errorf("Unable to marshal backup bundle into %s: %v", format, err)
	}
	if bundleFiles != nil {
		_, errs := storage.Write(bytes, bundleFiles)
		if len(errs) > 0 {
			return fmt.Errorf("Unable to write backup bundle: %s", util.Errors2(errs...))
		}
	} else {
		fmt.Fprintf(os.Stdout, "--- %s\n", format)
		_, _ = os.Stdout.Write(bytes)
	}

	if config.Verbose {
		printBackupEndBlurb(request, stackManifest)
	}
	return nil
}
