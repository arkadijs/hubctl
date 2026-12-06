// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/logrusorgru/aurora/v4"
	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

type ExplainedComponent struct {
	Timestamp  time.Time         `yaml:",omitempty" json:"timestamp,omitempty"`
	Timestamps Timestamps        `yaml:",omitempty" json:"timestamps,omitempty"`
	Status     string            `yaml:",omitempty" json:"status,omitempty"`
	Message    string            `yaml:",omitempty" json:"message,omitempty"`
	Parameters map[string]string `yaml:",omitempty" json:"parameters,omitempty"`
	Outputs    map[string]string `yaml:",omitempty" json:"outputs,omitempty"`
	RawOutputs map[string]string `yaml:"rawOutputs,omitempty" json:"rawOutputs,omitempty"`
}

type ExplainedState struct {
	Meta            Metadata                      `yaml:",omitempty" json:"meta,omitempty"`
	Timestamp       time.Time                     `yaml:",omitempty" json:"timestamp,omitempty"`
	Status          string                        `yaml:",omitempty" json:"status,omitempty"`
	Message         string                        `yaml:",omitempty" json:"message,omitempty"`
	StackParameters map[string]string             `yaml:"stackParameters,omitempty" json:"stackParameters,omitempty"`
	StackOutputs    map[string]string             `yaml:"stackOutputs,omitempty" json:"stackOutputs,omitempty"`
	Provides        map[string][]string           `yaml:",omitempty" json:"provides,omitempty"`
	Components      map[string]ExplainedComponent `yaml:",omitempty" json:"components,omitempty"`
}

func Explain(elaborateManifests, stateFilenames []string, opLog, global bool, componentName string, rawOutputs bool,
	format string /*text, kv, sh, json, yaml*/, color bool) error {

	if (color || config.Tty) && format == "text" {
		headColor = func(str string) string {
			return aurora.Green(str).String()
		}
	} else {
		headColor = func(str string) string { return str }
	}

	if format != "text" && config.Verbose && !config.Debug {
		config.Verbose = false
	}

	if opLog && format != "text" {
		return errors.New("Lifecycle operations log can only be explained in text format")
	}

	st, err := ParseStateFiles(stateFilenames)
	if err != nil {
		return err
	}
	components := st.Lifecycle.Order
	if len(components) == 0 {
		components = effectiveOrder(st, nil)
	}

	if opLog {
		printOpLog(st)
		return nil
	}

	var stackManifest *manifest.Manifest
	if len(elaborateManifests) > 0 {
		var err error
		stackManifest, _, _, err = manifest.ParseManifest(elaborateManifests)
		if err != nil {
			util.Warn("Unable to parse: %v", err)
		} else if stackManifest != nil {
			order, err := manifest.GenerateLifecycleOrder(stackManifest)
			if err != nil {
				return err
			}
			stackManifest.Lifecycle.Order = order
			components = stackManifest.Lifecycle.Order
		}
	}

	var prevOutputs []parameters.CapturedOutput
	isV2 := st.Version >= CurrentStateVersion

	if componentName != "" {
		if stackManifest != nil {
			if err := manifest.CheckComponentsExist(stackManifest.Components, componentName); err != nil {
				return err
			}
		}
		if !isV2 {
			for i, c := range components {
				if c == componentName && i > 0 {
					if prevComponentState, exist := st.Components[components[i-1]]; exist {
						prevOutputs = prevComponentState.CapturedOutputs
					}
				}
			}
		}
		components = []string{componentName}
	}

	if format == "text" {
		if global || componentName == "" {
			fmt.Printf("Kind: %s\n", st.Meta.Kind)
			fmt.Printf("Name: %s\n", st.Meta.Name)
			fmt.Printf("Timestamp: %v\n", st.Timestamp.Truncate(time.Second))
			fmt.Printf("Status: %s\n", st.Status)
			if st.Message != "" {
				fmt.Printf("Message: %s\n", st.Message)
			}
			fmt.Print(headColor("Stack parameters:\n"))
			printLockedParameters(st.StackParameters)
			printStackOutputs(st.StackOutputs)
			printProvides(st.Provides)
		}

		if !global || componentName != "" {
			for _, component := range components {
				if step, exist := st.Components[component]; exist && step != nil {
					fmt.Printf("Component: %s\n", headColor(component))
					printComponenentState(component, step, prevOutputs, rawOutputs, isV2)
					if !isV2 {
						prevOutputs = step.CapturedOutputs
					}
				}
			}
		}
		return nil
	}

	explained := ExplainedState{
		Meta:            st.Meta,
		Timestamp:       st.Timestamp,
		Status:          st.Status,
		Message:         st.Message,
		StackParameters: make(map[string]string),
		StackOutputs:    make(map[string]string),
		Components:      make(map[string]ExplainedComponent),
	}

	if global || componentName == "" {
		for _, parameter := range st.StackParameters {
			explained.StackParameters[parameter.QName()] = util.String(parameter.Value)
		}
		for _, output := range st.StackOutputs {
			explained.StackOutputs[output.Name] = util.String(output.Value)
		}
		explained.Provides = st.Provides
	}

	if !global || componentName != "" {
		for _, component := range components {
			if step, exist := st.Components[component]; exist && step != nil {
				comp := ExplainedComponent{
					Timestamp:  step.Timestamp,
					Timestamps: step.Timestamps,
					Status:     step.Status,
					Message:    step.Message,
					Parameters: make(map[string]string),
					Outputs:    make(map[string]string),
					RawOutputs: make(map[string]string),
				}
				for _, parameter := range step.Parameters {
					comp.Parameters[parameter.Name] = util.String(parameter.Value)
				}
				compOutputs := VisibleComponentOutputs(step.CapturedOutputs, prevOutputs, isV2)
				for _, output := range compOutputs {
					comp.Outputs[output.Name] = util.String(output.Value)
				}
				if !isV2 {
					prevOutputs = step.CapturedOutputs
				}
				if rawOutputs {
					for _, output := range step.RawOutputs {
						comp.RawOutputs[output.Name] = output.Value
					}
				}
				explained.Components[component] = comp
			}
		}
	}

	var outBytes []byte

	switch format {
	case "json":
		outBytes, err = json.MarshalIndent(&explained, "", "  ")
	case "yaml":
		outBytes, err = yaml.Marshal(&explained)
	case "kv":
		outBytes = formatExplainedKV(&explained, componentName, false)
	case "sh":
		outBytes = formatExplainedKV(&explained, componentName, true)
	default:
		return fmt.Errorf("`%s` output format is not implemented", format)
	}

	if err != nil {
		return fmt.Errorf("Unable to explain in `%s` format: %v", format, err)
	}

	written, err := os.Stdout.Write(outBytes)
	if err != nil || written != len(outBytes) {
		return fmt.Errorf("Error writing output (wrote %d out of %d bytes): %v", written, len(outBytes), err)
	}
	return nil
}

var nonShellIdentRe = regexp.MustCompile(`[^a-zA-Z0-9_]+`)

func toShellVarName(key string) string {
	s := strings.ToUpper(nonShellIdentRe.ReplaceAllString(key, "_"))
	s = strings.Trim(s, "_")
	if s == "" {
		return "HUBCTL_VAR"
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "_" + s
	}
	return s
}

func shellSingleQuote(val string) string {
	return "'" + strings.ReplaceAll(val, "'", `'\''`) + "'"
}

func formatExplainedKV(explained *ExplainedState, componentName string, shellMode bool) []byte {
	flat := make(map[string]string)
	if componentName != "" {
		if comp, ok := explained.Components[componentName]; ok {
			for k, v := range comp.Parameters {
				flat[k] = v
			}
			for k, v := range comp.Outputs {
				flat[k] = v
			}
		}
	} else {
		for k, v := range explained.StackParameters {
			flat[k] = v
		}
		for k, v := range explained.StackOutputs {
			flat[k] = v
		}
		compNames := make([]string, 0, len(explained.Components))
		for c := range explained.Components {
			compNames = append(compNames, c)
		}
		sort.Strings(compNames)
		for _, c := range compNames {
			for k, v := range explained.Components[c].Outputs {
				flat[c+":"+k] = v
			}
		}
	}

	keys := make([]string, 0, len(flat))
	for k := range flat {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf bytes.Buffer
	for _, k := range keys {
		v := flat[k]
		if shellMode {
			fmt.Fprintf(&buf, "export %s=%s\n", toShellVarName(k), shellSingleQuote(v))
		} else {
			fmt.Fprintf(&buf, "%s=%s\n", k, strings.ReplaceAll(v, "\n", "\\n"))
		}
	}
	return buf.Bytes()
}

var headColor = func(str string) string {
	return str
}

func VisibleComponentOutputs(curr, prev []parameters.CapturedOutput, isV2 bool) []parameters.CapturedOutput {
	if !isV2 {
		return DiffOutputs(curr, prev)
	}
	visible := make([]parameters.CapturedOutput, 0, len(curr))
	for _, c := range curr {
		if strings.HasPrefix(c.Name, "hub.components.") {
			continue
		}
		visible = append(visible, c)
	}
	return visible
}

func printComponenentState(componentName string, step *StateStep, prevOutputs []parameters.CapturedOutput, rawOutputs bool, isV2 bool) {
	fmt.Printf("-- Timestamp: %v\n", step.Timestamp.Truncate(time.Second))
	if t := step.Timestamps; !t.End.IsZero() && !t.Start.IsZero() {
		fmt.Printf("-- Duration: %v\n", t.End.Sub(t.Start).Round(time.Second).String())
	}
	fmt.Printf("-- Status: %s\n", step.Status)
	if step.Meta.Origin != "" && step.Meta.Origin != componentName {
		fmt.Printf("-- Origin: %s\n", step.Meta.Origin)
	}
	if step.Meta.Kind != "" && step.Meta.Kind != step.Meta.Origin {
		fmt.Printf("-- Kind: %s\n", step.Meta.Kind)
	}
	if step.Meta.Title != "" {
		fmt.Printf("-- Title: %s\n", step.Meta.Title)
	}
	version := step.Meta.Version
	if version == "" && step.Version != "" {
		version = step.Version
	}
	if version != "" {
		fmt.Printf("-- Version: %s\n", version)
	}
	if step.Message != "" {
		fmt.Printf("-- Message: %s\n", step.Message)
	}
	fmt.Print("-- Parameters:\n")
	printLockedParameters(step.Parameters)
	if rawOutputs && len(step.RawOutputs) > 0 {
		fmt.Print("-- Raw outputs:\n")
		printRawOutputs(step.RawOutputs)
	}
	fmt.Print("-- Outputs:\n")
	if isV2 {
		printComponentOwnOutputs(step.CapturedOutputs)
	} else {
		printDiffOutputs(step.CapturedOutputs, prevOutputs)
	}
}

func printComponentOwnOutputs(outputs []parameters.CapturedOutput) {
	for _, c := range outputs {
		if strings.HasPrefix(c.Name, "hub.components.") {
			continue
		}
		kind := ""
		if c.Kind != "" {
			kind = fmt.Sprintf("[%s] ", c.Kind)
		}
		brief := ""
		if c.Brief != "" {
			brief = fmt.Sprintf(" [%s]", c.Brief)
		}
		value := util.Wrap(util.String(c.Value))
		fmt.Printf("\t%s%s%s => `%s`\n", kind, c.Name, brief, value)
	}
}

func printLockedParameters(params []parameters.LockedParameter) {
	for _, parameter := range params {
		qName := parameter.QName()
		env := ""
		if parameter.Env != "" {
			env = fmt.Sprintf(" (env:%s)", parameter.Env)
		}
		fmt.Printf("\t%s => `%s`%s\n", qName, util.Wrap(util.String(parameter.Value)), env)
	}
}

func printDiffOutputs(curr, prev []parameters.CapturedOutput) {
	keys := make(map[string]string)
	for _, p := range prev {
		str := util.String(p.Value)
		keys[p.QName()] = str
		keys[p.Name] = str
	}
	for _, c := range curr {
		if strings.HasPrefix(c.Name, "hub.components.") {
			continue
		}
		qName := c.QName()
		if _, exist := keys[qName]; !exist {
			over, overExist := keys[c.Name]
			kind := ""
			if c.Kind != "" {
				kind = fmt.Sprintf("[%s] ", c.Kind)
			}
			brief := ""
			if c.Brief != "" {
				brief = fmt.Sprintf(" [%s]", c.Brief)
			}
			value := util.Wrap(util.String(c.Value))
			if !overExist {
				fmt.Printf("\t%s%s%s => `%s`\n", kind, c.Name, brief, value)
			} else if util.String(c.Value) != over {
				fmt.Printf("\t%s%s%s => `%s` (was: `%s`)\n", kind, c.Name, brief, value, util.Wrap(over))
			} else {
				fmt.Printf("\t%s%s%s => `%s`\n", kind, qName, brief, value)
			}
		}
	}
}

func DiffOutputs(curr, prev []parameters.CapturedOutput) []parameters.CapturedOutput {
	keys := make(map[string]struct{})
	for _, p := range prev {
		keys[p.QName()] = struct{}{}
	}
	sz := len(curr) - len(prev)
	if sz < 0 {
		sz = 0
	}
	diff := make([]parameters.CapturedOutput, 0, sz)
	for _, c := range curr {
		if strings.HasPrefix(c.Name, "hub.components.") {
			continue
		}
		if _, exist := keys[c.QName()]; !exist {
			diff = append(diff, c)
		}
	}
	return diff
}

func printRawOutputs(rawOutputs []parameters.RawOutput) {
	for _, o := range rawOutputs {
		fmt.Printf("\t%s = %s\n", o.Name, o.Value)
	}
}

func printStackOutputs(expanded []parameters.ExpandedOutput) {
	if len(expanded) > 0 {
		fmt.Print(headColor("Stack outputs:\n"))
		for _, expandedOutput := range expanded {
			brief := ""
			if expandedOutput.Brief != "" {
				brief = fmt.Sprintf("[%s] ", expandedOutput.Brief)
			}
			kind := ""
			if expandedOutput.Kind != "" {
				kind = fmt.Sprintf("[%s] ", expandedOutput.Kind)
			}
			fmt.Printf("\t%s%s%s = %s\n", brief, kind, expandedOutput.Name, expandedOutput.Value)
		}
	}
}

func printProvides(deps map[string][]string) {
	if len(deps) > 0 {
		fmt.Print(headColor("Provides:\n"))
		keys := make([]string, 0, len(deps))
		for name := range deps {
			keys = append(keys, name)
		}
		sort.Strings(keys)

		for _, name := range keys {
			fmt.Printf("\t%s => %s\n", name, strings.Join(deps[name], ", "))
		}
	}
}

func printOpLog(st *StateManifest) {
	ops := st.Operations
	if len(ops) == 0 {
		fmt.Print("No operations log\n")
		return
	}
	fmt.Print("Operations:\n")
	for _, op := range ops {
		fmt.Print(formatOperation(op, true))
	}
}

func formatOperation(op LifecycleOperation, showLogs bool) string {
	ident := "\t"
	logs := ""
	if showLogs && op.Logs != "" {
		logs = fmt.Sprintf("%sLogs:\n%s\t%s\n",
			ident, ident, strings.Join(strings.Split(op.Logs, "\n"), "\n"+ident+"\t"))
	}
	initiator := ""
	if op.Initiator != "" {
		initiator = fmt.Sprintf(" by %s", op.Initiator)
	}
	options := ""
	if len(op.Options) > 0 {
		options = fmt.Sprintf("%sOptions: %v\n", ident, op.Options)
	}
	description := ""
	if op.Description != "" {
		description = fmt.Sprintf(" (%s)", op.Description)
	}
	phases := ""
	if len(op.Phases) > 0 {
		phases = fmt.Sprintf("%sPhases:\n%s\t%s\n", ident, ident, formatLifecyclePhases(op.Phases, ident))
	}
	return fmt.Sprintf("%s%s %s - %s %v%s%s %s\n%s%s%s",
		ident, headColor("Operation:"), op.Operation, op.Status, op.Timestamp.Truncate(time.Second), initiator, description, op.Id,
		options, phases, logs)
}

func formatLifecyclePhases(phases []LifecyclePhase, ident string) string {
	str := make([]string, 0, len(phases))
	for _, phase := range phases {
		str = append(str, fmt.Sprintf("%s - %s", phase.Phase, phase.Status))
	}
	return strings.Join(str, "\n"+ident+"\t")
}
