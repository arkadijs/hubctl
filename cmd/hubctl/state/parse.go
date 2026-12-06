// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package state

import (
	"fmt"

	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

// ParseStateFiles checks and loads state from the first usable of `stateManifests`.
func ParseStateFiles(stateManifests []string) (*StateManifest, error) {
	stateFiles, errs := storage.Check(stateManifests, "state")
	if len(errs) > 0 {
		return nil, fmt.Errorf("Unable to check state files: %s", util.Errors2(errs...))
	}
	st, err := ParseState(stateFiles)
	if err != nil {
		return nil, fmt.Errorf("Unable to load state: %v", err)
	}
	return st, nil
}

// ParseStateRaw reads and unmarshals a state file (v1 or v2) without auto-converting v1 to v2.
func ParseStateRaw(files *storage.Files) (*StateManifest, string, error) {
	yamlDocument, stateFilename, err := storage.Read(files)
	if err != nil {
		return nil, stateFilename, err
	}

	var st StateManifest
	if err := yaml.Unmarshal(yamlDocument, &st); err != nil {
		return nil, stateFilename, fmt.Errorf("Unable to parse `%s`: %v", stateFilename, err)
	}

	if config.Trace {
		printState(&st)
	}

	if st.Kind != "state" {
		return nil, stateFilename, fmt.Errorf("State file kind = `%s` but it must be `state`", st.Kind)
	}
	if st.Version != StateVersionV1 && st.Version != CurrentStateVersion {
		return nil, stateFilename, fmt.Errorf("State file version = `%d` (supported: `1` or `2`); update hubctl", st.Version)
	}

	if st.Version == CurrentStateVersion {
		normalizeV2ComponentOutputs(&st)
	}

	return &st, stateFilename, nil
}

// ParseState reads a state file, transparently normalizing legacy v1 state into v2 in memory for callers.
func ParseState(files *storage.Files) (*StateManifest, error) {
	st, stateFilename, err := ParseStateRaw(files)
	if err != nil {
		return nil, err
	}
	if st.Version == StateVersionV1 {
		util.WarnOnce("State file `%s` is in v1 format; convert it permanently with `hubctl state migrate %s`",
			stateFilename, stateFilename)
		v2, _, err := ConvertV1ToV2(st, nil, nil, MigrateOptions{})
		if err != nil {
			return nil, fmt.Errorf("Unable to convert v1 state `%s` in memory: %v", stateFilename, err)
		}
		return v2, nil
	}
	return st, nil
}

func normalizeV2ComponentOutputs(st *StateManifest) {
	if st == nil || st.Components == nil {
		return
	}
	for compName, step := range st.Components {
		if step == nil {
			continue
		}
		for i := range step.CapturedOutputs {
			if step.CapturedOutputs[i].Component == "" {
				step.CapturedOutputs[i].Component = compName
			}
			if step.CapturedOutputs[i].ComponentOrigin == "" && step.Meta.Origin != "" {
				step.CapturedOutputs[i].ComponentOrigin = step.Meta.Origin
			}
			if step.CapturedOutputs[i].ComponentKind == "" && step.Meta.Kind != "" {
				step.CapturedOutputs[i].ComponentKind = step.Meta.Kind
			}
		}
	}
}

// ParseBackupBundles checks and loads a backup bundle from the first usable of `backupBundles`.
func ParseBackupBundles(backupBundles []string) (*BackupManifest, error) {
	bundleFiles, errs := storage.Check(backupBundles, "backup bundle")
	if len(errs) > 0 {
		return nil, fmt.Errorf("Unable to check backup bundle files: %s", util.Errors2(errs...))
	}
	bundle, err := ParseBackupBundle(bundleFiles)
	if err != nil {
		return nil, fmt.Errorf("Unable to load backup bundle: %v", err)
	}
	return bundle, nil
}

func ParseBackupBundle(files *storage.Files) (*BackupManifest, error) {
	yamlDocument, bundleFilename, err := storage.Read(files)
	if err != nil {
		return nil, err
	}

	var bundle BackupManifest
	if err := yaml.Unmarshal(yamlDocument, &bundle); err != nil {
		return nil, fmt.Errorf("Unable to parse `%s`: %v", bundleFilename, err)
	}

	if bundle.Kind != "backup" {
		return nil, fmt.Errorf("Backup bundle file kind = `%s` but it must be `backup`", bundle.Kind)
	}

	bundle.Source = bundleFilename
	return &bundle, nil
}
