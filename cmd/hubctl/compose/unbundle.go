// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package compose

import (
	"fmt"
	"log"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

func BackupUnbundle(bundlesFilenames [][]string, parametersFiles []string,
	rename, erase, includeOnly []string) error {

	renames, err := prepareComponentRenames(rename)
	if err != nil {
		return err
	}

	if len(parametersFiles) == 0 && config.Verbose && !config.Debug {
		config.Verbose = false
		config.AggWarnings = false
	}

	if config.Verbose {
		params := ""
		if len(parametersFiles) > 0 {
			params = fmt.Sprintf(" into %v", parametersFiles)
		}
		log.Printf("Unbundling %v%s", bundlesFilenames, params)
	}

	bundles, err := parseBundles(bundlesFilenames)
	if err != nil {
		return err
	}

	var outputs *storage.Files
	if len(parametersFiles) > 0 {
		checked, errs := storage.Check(parametersFiles, "restore parameters")
		if len(errs) > 0 {
			if config.Force {
				util.Warn("Unable to check output parameters file(s): %v", util.Errors2(errs...))
			} else {
				return fmt.Errorf("Unable to check output parameters file(s): %v", util.Errors2(errs...))
			}
		}
		outputs = checked
	}

	allBackups := extractBackups(bundles, renames, erase, includeOnly)
	backups := selectBackups(allBackups)
	warnBackupPriority(backups, allBackups)
	params := transformBackupsToParameters(backups)
	yamlBytes, err := yaml.Marshal(params)
	if err != nil {
		return fmt.Errorf("Unable to marshal parameters into YAML: %v", err)
	}
	if outputs != nil {
		_, errs := storage.Write(yamlBytes, outputs)
		if len(errs) > 0 {
			return fmt.Errorf("Unable to write restore parameters: %s", util.Errors2(errs...))
		}

	} else {
		_, _ = os.Stdout.Write([]byte("--- yaml\n"))
		_, _ = os.Stdout.Write(yamlBytes)
	}
	return nil
}

func prepareComponentRenames(rename []string) (map[string]string, error) {
	renames := make(map[string]string)
	for _, ren := range rename {
		fromTo := strings.Split(ren, ":")
		if len(fromTo) != 2 {
			return nil, fmt.Errorf("Bad component rename specification `%s`", ren)
		}
		from := fromTo[0]
		to := fromTo[1]
		if from == "" || to == "" {
			return nil, fmt.Errorf("Bad component rename specification `%s`", ren)
		}
		toAlready, exist := renames[from]
		if exist {
			return nil, fmt.Errorf("`%s` already renamed to `%s`, cannot rename to `%s`", from, toAlready, to)
		}
		renames[from] = to
	}
	return renames, nil
}

func parseBundles(bundlesFilenames [][]string) ([]*state.BackupManifest, error) {
	bundles := make([]*state.BackupManifest, 0, len(bundlesFilenames))
	for _, filename := range bundlesFilenames {
		bundle, err := state.ParseBackupBundles(filename)
		if err != nil {
			return nil, err
		}
		bundles = append(bundles, bundle)
	}
	return bundles, nil
}

func extractBackups(bundles []*state.BackupManifest,
	renames map[string]string, erase, includeOnly []string) map[string][]state.ComponentBackup {

	allBackups := make(map[string][]state.ComponentBackup)
	for fileIndex, bundle := range bundles {
		for componentName, backup := range bundle.Components {
			if util.Contains(erase, componentName) {
				continue
			}
			if len(includeOnly) > 0 && !util.Contains(includeOnly, componentName) {
				continue
			}

			renamedTo, renamed := renames[componentName]
			if renamed {
				componentName = renamedTo
			}

			prev, exist := allBackups[componentName]
			backup.Source = bundle.Source
			backup.FileIndex = fileIndex
			if !exist {
				allBackups[componentName] = []state.ComponentBackup{backup}
			} else {
				allBackups[componentName] = append(prev, backup)
			}
		}
	}
	return allBackups
}

func selectBackups(allBackups map[string][]state.ComponentBackup) map[string]state.ComponentBackup {
	backups := make(map[string]state.ComponentBackup)
	for componentName, componentBackups := range allBackups {
		var i int
		for i = len(componentBackups) - 1; i >= 0; i-- {
			backup := componentBackups[i]
			if backup.Status == "success" {
				backups[componentName] = backup
				break
			}
		}
		if i < 0 {
			util.Warn("No valid backup found for component `%s`", componentName)
		}
	}
	return backups
}

func warnBackupPriority(backups map[string]state.ComponentBackup, allBackups map[string][]state.ComponentBackup) {
	for componentName, componentBackup := range backups {
		others := allBackups[componentName]
		for i := len(others) - 1; i >= 0; i-- {
			other := others[i]
			if componentBackup.Source != other.Source {
				if componentBackup.FileIndex < other.FileIndex && other.Status == "error" {
					util.Warn("Component `%s` backup from `%s` (status `%s`) is used instead of backup from `%s` (status `%s`)",
						componentName,
						componentBackup.Source, componentBackup.Status,
						other.Source, other.Status)
				}
				if componentBackup.Timestamp.Before(other.Timestamp) && componentBackup.FileIndex > other.FileIndex {
					util.Warn("Component `%s` backup from `%s` (timestamp `%s`) is used instead of backup from `%s` (timestamp `%s`)",
						componentName,
						componentBackup.Source, componentBackup.Timestamp.String(),
						other.Source, other.Timestamp.String())
				}
			}
		}
	}
}

func transformBackupsToParameters(backups map[string]state.ComponentBackup) *manifest.ParametersManifest {
	params := make([]manifest.Parameter, 0, len(backups))
	names := make([]string, 0, len(backups))
	for componentName := range backups {
		names = append(names, componentName)
	}
	sort.Strings(names) // deterministic output
	for _, componentName := range names {
		componentBackup := backups[componentName]
		// TODO find a common root and output a parameters sub-tree with single `component:` declaration
		for _, output := range componentBackup.Outputs {
			params = append(params, manifest.Parameter{
				Component: componentName,
				Name:      output.Name,
				Value:     output.Value,
			})
		}
	}
	return &manifest.ParametersManifest{Parameters: params}
}
