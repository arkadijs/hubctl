// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package state

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

type ParamListEntry struct {
	Name      string `json:"name" yaml:"name"`
	Component string `json:"component,omitempty" yaml:"component,omitempty"`
	QName     string `json:"qName" yaml:"qName"`
	Value     string `json:"value" yaml:"value"`
	Env       string `json:"env,omitempty" yaml:"env,omitempty"`
	Obsolete  bool   `json:"obsolete,omitempty" yaml:"obsolete,omitempty"`
}

func checkWritableStateFiles(statePaths []string) (*storage.Files, error) {
	files, errs := storage.Check(statePaths, "state")
	if len(errs) > 0 {
		return nil, fmt.Errorf("unable to check state files: %s", util.Errors2(errs...))
	}
	if err := storage.EnsureNoLockFiles(files); err != nil {
		return nil, err
	}
	return files, nil
}

// MigrateStateFiles converts a state file from v1 to v2 (writing in-place or to outputStatePaths).
func MigrateStateFiles(elaboratePaths, statePaths, outputStatePaths []string, opts MigrateOptions, dryRun, backup bool) (*MigrateReport, error) {
	inFiles, err := checkWritableStateFiles(statePaths)
	if err != nil {
		return nil, err
	}
	rawState, sourceFilename, err := ParseStateRaw(inFiles)
	if err != nil {
		return nil, err
	}

	var stackManifest *manifest.Manifest
	var componentManifests []manifest.Manifest
	if len(elaboratePaths) > 0 {
		stackManifest, componentManifests, _, err = manifest.ParseManifest(elaboratePaths)
		if err != nil {
			return nil, fmt.Errorf("unable to parse elaborate manifest: %w", err)
		}
		order, err := manifest.GenerateLifecycleOrder(stackManifest)
		if err != nil {
			return nil, err
		}
		stackManifest.Lifecycle.Order = order
	}

	v2, report, err := ConvertV1ToV2(rawState, stackManifest, componentManifests, opts)
	if err != nil {
		return nil, err
	}

	if rawState.Version == CurrentStateVersion && len(outputStatePaths) == 0 {
		// already migrated: do not rewrite, and never overwrite an earlier `.v1.bak` with v2 content
		return report, nil
	}

	if dryRun {
		return report, nil
	}

	if backup && len(outputStatePaths) == 0 && sourceFilename != "" && !strings.Contains(sourceFilename, "://") {
		bakPath := sourceFilename + ".v1.bak"
		if _, statErr := os.Stat(bakPath); statErr == nil {
			// the first backup holds the original v1 content: never overwrite it
			util.Warn("Keeping existing backup `%s`", bakPath)
		} else if rawBytes, readErr := os.ReadFile(sourceFilename); readErr == nil {
			if err := os.WriteFile(bakPath, rawBytes, 0600); err != nil {
				return nil, fmt.Errorf("unable to write backup `%s`: %w", bakPath, err)
			}
		}
	}

	outFiles := inFiles
	if len(outputStatePaths) > 0 {
		outFiles, err = checkWritableStateFiles(outputStatePaths)
		if err != nil {
			return nil, err
		}
	}

	v2.Timestamp = time.Now()
	if err := WriteState(v2, outFiles); err != nil {
		return nil, err
	}
	return report, nil
}

// EditStateFile decrypts/decompresses a state file to YAML, opens it in $VISUAL/$EDITOR/editorCmd,
// validates the edited state, and writes it back compressed/encrypted.
func EditStateFile(statePaths []string, editorCmd string) (bool, error) {
	files, err := checkWritableStateFiles(statePaths)
	if err != nil {
		return false, err
	}
	rawBytes, stateFilename, err := storage.Read(files)
	if err != nil {
		return false, err
	}

	// Validate initial state before opening editor
	var initial StateManifest
	if err := yaml.Unmarshal(rawBytes, &initial); err != nil {
		return false, fmt.Errorf("unable to parse `%s`: %w", stateFilename, err)
	}

	tmpFile, err := os.CreateTemp("", "hubctl-state-*.yaml")
	if err != nil {
		return false, fmt.Errorf("unable to create temporary file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	if err := tmpFile.Chmod(0600); err != nil {
		tmpFile.Close()
		return false, err
	}
	if _, err := tmpFile.Write(rawBytes); err != nil {
		tmpFile.Close()
		return false, err
	}
	if err := tmpFile.Close(); err != nil {
		return false, err
	}

	if editorCmd == "" {
		editorCmd = os.Getenv("VISUAL")
	}
	if editorCmd == "" {
		editorCmd = os.Getenv("EDITOR")
	}
	if editorCmd == "" {
		editorCmd = "vi"
	}

	var cmd *exec.Cmd
	if strings.ContainsAny(editorCmd, " \t") {
		cmd = exec.Command("sh", "-c", editorCmd+" \"$1\"", "sh", tmpPath)
	} else {
		binPath, lookErr := exec.LookPath(editorCmd)
		if lookErr != nil {
			return false, fmt.Errorf("editor `%s` not found in PATH: %w", editorCmd, lookErr)
		}
		cmd = exec.Command(binPath, tmpPath)
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return false, fmt.Errorf("editor `%s` exited with error: %w", editorCmd, err)
	}

	editedBytes, err := os.ReadFile(tmpPath)
	if err != nil {
		return false, fmt.Errorf("unable to read edited temp file: %w", err)
	}
	if bytes.Equal(bytes.TrimSpace(rawBytes), bytes.TrimSpace(editedBytes)) {
		return false, nil
	}

	var edited StateManifest
	if err := yaml.Unmarshal(editedBytes, &edited); err != nil {
		return false, fmt.Errorf("edited state is not valid YAML: %w", err)
	}
	if edited.Kind != "state" {
		return false, fmt.Errorf("edited state `kind` must be `state` (got `%s`)", edited.Kind)
	}
	if edited.Version != StateVersionV1 && edited.Version != CurrentStateVersion {
		return false, fmt.Errorf("edited state `version` must be 1 or 2 (got %d)", edited.Version)
	}
	if edited.Version == CurrentStateVersion {
		normalizeV2ComponentOutputs(&edited)
		edited.CapturedOutputs = nil
	}
	edited.Timestamp = time.Now()

	if err := WriteState(&edited, files); err != nil {
		return false, err
	}
	return true, nil
}

func declaredParameterSet(elaboratePaths []string) (map[string]bool, map[string]bool, error) {
	if len(elaboratePaths) == 0 {
		return nil, nil, nil
	}
	stackManifest, componentManifests, chosen, err := manifest.ParseManifest(elaboratePaths)
	if err != nil {
		return nil, nil, err
	}
	exactQNames := make(map[string]bool)
	plainNames := make(map[string]bool)
	for _, p := range manifest.FlattenParameters(stackManifest.Parameters, chosen) {
		exactQNames[p.QName()] = true
		plainNames[p.Name] = true
	}
	for _, cm := range componentManifests {
		compName := manifest.ComponentQualifiedNameFromMeta(&cm.Meta)
		for _, p := range manifest.FlattenParameters(cm.Parameters, compName) {
			if p.Component == "" {
				p.Component = compName
			}
			exactQNames[p.QName()] = true
			if p.Kind == "user" {
				plainNames[p.Name] = true
			}
		}
	}
	return exactQNames, plainNames, nil
}

func isObsoleteStackParam(p parameters.LockedParameter, exactQNames, plainNames map[string]bool) bool {
	if strings.HasPrefix(p.Name, "hub.") {
		return false
	}
	if exactQNames == nil {
		return false
	}
	if exactQNames[p.QName()] {
		return false
	}
	if p.Component == "" && plainNames[p.Name] {
		return false
	}
	return true
}

// ListStateParameters lists stackParameters (with optional component filter and obsolete detection).
func ListStateParameters(statePaths, elaboratePaths []string, componentFilter string, onlyObsolete bool) ([]ParamListEntry, error) {
	files, errs := storage.Check(statePaths, "state")
	if len(errs) > 0 {
		return nil, fmt.Errorf("unable to check state files: %s", util.Errors2(errs...))
	}
	st, err := ParseState(files)
	if err != nil {
		return nil, err
	}
	exactQNames, plainNames, err := declaredParameterSet(elaboratePaths)
	if err != nil {
		return nil, err
	}

	entries := make([]ParamListEntry, 0, len(st.StackParameters))
	for _, p := range st.StackParameters {
		if componentFilter != "" && p.Component != componentFilter {
			continue
		}
		obsolete := isObsoleteStackParam(p, exactQNames, plainNames)
		if onlyObsolete && !obsolete {
			continue
		}
		val := util.String(p.Value)
		if !config.Trace && util.LooksLikeSecret(p.Name) && val != "" {
			val = "(masked)"
		}
		entries = append(entries, ParamListEntry{
			Name:      p.Name,
			Component: p.Component,
			QName:     p.QName(),
			Value:     val,
			Env:       p.Env,
			Obsolete:  obsolete,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].QName < entries[j].QName
	})
	return entries, nil
}

func GetStateParameter(statePaths []string, name, component string) (string, bool, error) {
	files, errs := storage.Check(statePaths, "state")
	if len(errs) > 0 {
		return "", false, fmt.Errorf("unable to check state files: %s", util.Errors2(errs...))
	}
	st, err := ParseState(files)
	if err != nil {
		return "", false, err
	}
	targetQName := name
	if component != "" && !strings.Contains(name, "|") {
		lp := parameters.LockedParameter{Name: name, Component: component}
		targetQName = lp.QName()
	}
	for _, p := range st.StackParameters {
		if p.QName() == targetQName {
			return util.String(p.Value), true, nil
		}
	}
	return "", false, nil
}

// SetStateParameters sets or updates stack parameters in state (supporting explicit empty values `key=""`).
func SetStateParameters(statePaths []string, assignments []string, defaultComponent, envName string, dryRun bool) ([]parameters.LockedParameter, error) {
	files, err := checkWritableStateFiles(statePaths)
	if err != nil {
		return nil, err
	}
	st, _, err := ParseStateRaw(files)
	if err != nil {
		return nil, err
	}

	paramMap := make(map[string]parameters.LockedParameter, len(st.StackParameters))
	for _, p := range st.StackParameters {
		paramMap[p.QName()] = p
	}

	var updated []parameters.LockedParameter
	for _, assign := range assignments {
		kv := strings.SplitN(assign, "=", 2)
		if len(kv) != 2 || strings.TrimSpace(kv[0]) == "" {
			return nil, fmt.Errorf("invalid assignment `%s` (expected key=value)", assign)
		}
		name, comp := util.SplitQName(strings.TrimSpace(kv[0]))
		if comp == "" {
			comp = defaultComponent
		}
		lp := parameters.LockedParameter{
			Name:      name,
			Component: comp,
			Value:     kv[1],
			Env:       envName,
		}
		if prev, ok := paramMap[lp.QName()]; ok && lp.Env == "" {
			lp.Env = prev.Env
		}
		paramMap[lp.QName()] = lp
		updated = append(updated, lp)
	}

	st.StackParameters = parameters.LockedParametersToList(paramMap)
	st.Timestamp = time.Now()
	if !dryRun {
		if err := WriteState(st, files); err != nil {
			return nil, err
		}
	}
	return updated, nil
}

func matchParamPattern(pattern string, p parameters.LockedParameter, componentFilter string, allComponents bool) bool {
	qName := p.QName()
	if strings.Contains(pattern, "|") {
		matched, _ := filepath.Match(pattern, qName)
		return matched || pattern == qName
	}
	if !allComponents {
		if p.Component != componentFilter {
			return false
		}
	}
	matched, _ := filepath.Match(pattern, p.Name)
	return matched || pattern == p.Name
}

// RemoveStateParameters drops matching global or component-scoped parameters from state.
func RemoveStateParameters(statePaths []string, patterns []string, componentFilter string, allComponents, dryRun bool) ([]string, error) {
	files, err := checkWritableStateFiles(statePaths)
	if err != nil {
		return nil, err
	}
	st, _, err := ParseStateRaw(files)
	if err != nil {
		return nil, err
	}

	var removed []string
	keptStackParams := make([]parameters.LockedParameter, 0, len(st.StackParameters))
	for _, p := range st.StackParameters {
		drop := false
		for _, pat := range patterns {
			if matchParamPattern(pat, p, componentFilter, allComponents) {
				drop = true
				break
			}
		}
		if drop {
			removed = append(removed, p.QName())
		} else {
			keptStackParams = append(keptStackParams, p)
		}
	}
	st.StackParameters = keptStackParams

	if allComponents || componentFilter != "" {
		for compName, step := range st.Components {
			if step == nil {
				continue
			}
			if !allComponents && compName != componentFilter {
				continue
			}
			keptCompParams := make([]parameters.LockedParameter, 0, len(step.Parameters))
			for _, p := range step.Parameters {
				drop := false
				for _, pat := range patterns {
					rawPat, patComp := util.SplitQName(pat)
					if patComp != "" && patComp != compName {
						continue
					}
					if ok, _ := filepath.Match(rawPat, p.Name); ok || rawPat == p.Name {
						drop = true
						break
					}
				}
				if drop {
					tag := p.Name + "|" + compName
					if !util.Contains(removed, tag) {
						removed = append(removed, tag)
					}
				} else {
					keptCompParams = append(keptCompParams, p)
				}
			}
			step.Parameters = keptCompParams
		}
	}

	sort.Strings(removed)
	if len(removed) > 0 && !dryRun {
		st.Timestamp = time.Now()
		if err := WriteState(st, files); err != nil {
			return nil, err
		}
	}
	return removed, nil
}

// PruneObsoleteStateParameters removes stackParameters not declared in hub.yaml.elaborate.
func PruneObsoleteStateParameters(statePaths, elaboratePaths []string, includeComponents, dryRun bool) ([]string, error) {
	if len(elaboratePaths) == 0 {
		return nil, fmt.Errorf("elaborate manifest (-m) is required to prune obsolete parameters")
	}
	files, err := checkWritableStateFiles(statePaths)
	if err != nil {
		return nil, err
	}
	st, _, err := ParseStateRaw(files)
	if err != nil {
		return nil, err
	}

	stackManifest, componentManifests, chosen, err := manifest.ParseManifest(elaboratePaths)
	if err != nil {
		return nil, err
	}
	exactQNames, plainNames, err := declaredParameterSet(elaboratePaths)
	if err != nil {
		return nil, err
	}
	_ = chosen

	var removed []string
	kept := make([]parameters.LockedParameter, 0, len(st.StackParameters))
	for _, p := range st.StackParameters {
		if isObsoleteStackParam(p, exactQNames, plainNames) {
			removed = append(removed, p.QName())
		} else {
			kept = append(kept, p)
		}
	}
	st.StackParameters = kept

	if includeComponents && st.Components != nil {
		compDeclared := make(map[string]map[string]bool)
		for i := range stackManifest.Components {
			ref := &stackManifest.Components[i]
			cName := manifest.ComponentQualifiedNameFromRef(ref)
			cm := manifest.ComponentManifestByRef(componentManifests, ref)
			if cm != nil {
				names := make(map[string]bool)
				for _, p := range manifest.FlattenParameters(cm.Parameters, cName) {
					names[p.Name] = true
				}
				compDeclared[cName] = names
			}
		}
		for compName, step := range st.Components {
			if step == nil {
				continue
			}
			declared, ok := compDeclared[compName]
			if !ok {
				continue
			}
			keptComp := make([]parameters.LockedParameter, 0, len(step.Parameters))
			for _, p := range step.Parameters {
				if strings.HasPrefix(p.Name, "hub.") || declared[p.Name] {
					keptComp = append(keptComp, p)
				} else {
					tag := p.Name + "|" + compName
					if !util.Contains(removed, tag) {
						removed = append(removed, tag)
					}
				}
			}
			step.Parameters = keptComp
		}
	}

	sort.Strings(removed)
	if len(removed) > 0 && !dryRun {
		st.Timestamp = time.Now()
		if err := WriteState(st, files); err != nil {
			return nil, err
		}
	}
	return removed, nil
}

// RemoveStateOutputs removes matching outputs from component state (and matching stackOutputs).
func RemoveStateOutputs(statePaths []string, patterns []string, componentFilter string, dryRun bool) ([]string, error) {
	files, err := checkWritableStateFiles(statePaths)
	if err != nil {
		return nil, err
	}
	st, _, err := ParseStateRaw(files)
	if err != nil {
		return nil, err
	}

	var removed []string
	for compName, step := range st.Components {
		if step == nil {
			continue
		}
		if componentFilter != "" && compName != componentFilter {
			continue
		}
		kept := make([]parameters.CapturedOutput, 0, len(step.CapturedOutputs))
		for _, o := range step.CapturedOutputs {
			owner := o.Component
			if owner == "" {
				owner = compName
			}
			qName := parameters.OutputQualifiedName(o.Name, owner)
			drop := false
			for _, pat := range patterns {
				if strings.Contains(pat, ":") {
					if ok, _ := filepath.Match(pat, qName); ok || pat == qName {
						drop = true
						break
					}
				} else {
					if ok, _ := filepath.Match(pat, o.Name); ok || pat == o.Name {
						drop = true
						break
					}
				}
			}
			if drop {
				if !util.Contains(removed, qName) {
					removed = append(removed, qName)
				}
			} else {
				kept = append(kept, o)
			}
		}
		step.CapturedOutputs = kept
	}

	keptStackOut := make([]parameters.ExpandedOutput, 0, len(st.StackOutputs))
	for _, so := range st.StackOutputs {
		drop := false
		for _, pat := range patterns {
			if ok, _ := filepath.Match(pat, so.Name); ok || pat == so.Name {
				drop = true
				break
			}
		}
		if drop {
			tag := "stack:" + so.Name
			if !util.Contains(removed, tag) {
				removed = append(removed, tag)
			}
		} else {
			keptStackOut = append(keptStackOut, so)
		}
	}
	st.StackOutputs = keptStackOut

	sort.Strings(removed)
	if len(removed) > 0 && !dryRun {
		st.Timestamp = time.Now()
		if err := WriteState(st, files); err != nil {
			return nil, err
		}
	}
	return removed, nil
}

// RemoveStateComponents drops one or more components completely from state.
func RemoveStateComponents(statePaths []string, componentNames []string, dryRun bool) ([]string, error) {
	files, err := checkWritableStateFiles(statePaths)
	if err != nil {
		return nil, err
	}
	st, _, err := ParseStateRaw(files)
	if err != nil {
		return nil, err
	}

	var removed []string
	for _, comp := range componentNames {
		found := false
		if st.Components != nil {
			if _, ok := st.Components[comp]; ok {
				delete(st.Components, comp)
				found = true
			}
		}
		if util.Contains(st.Lifecycle.Order, comp) {
			st.Lifecycle.Order = util.Omit(st.Lifecycle.Order, comp)
			found = true
		}
		eraseComponentFromProvides(st.Provides, comp)
		keptParams := make([]parameters.LockedParameter, 0, len(st.StackParameters))
		for _, p := range st.StackParameters {
			if p.Component == comp {
				found = true
				continue
			}
			keptParams = append(keptParams, p)
		}
		st.StackParameters = keptParams

		keptStackOutputs := make([]parameters.ExpandedOutput, 0, len(st.StackOutputs))
		for _, so := range st.StackOutputs {
			if strings.HasPrefix(so.Name, comp+":") {
				found = true
				continue
			}
			keptStackOutputs = append(keptStackOutputs, so)
		}
		st.StackOutputs = keptStackOutputs

		if found {
			removed = append(removed, comp)
		}
	}

	sort.Strings(removed)
	if len(removed) > 0 && !dryRun {
		st.Timestamp = time.Now()
		if err := WriteState(st, files); err != nil {
			return nil, err
		}
	}
	return removed, nil
}

func FormatEntriesJSONOrYAML(v interface{}, asJSON bool) ([]byte, error) {
	if asJSON {
		return json.MarshalIndent(v, "", "  ")
	}
	return yaml.Marshal(v)
}
