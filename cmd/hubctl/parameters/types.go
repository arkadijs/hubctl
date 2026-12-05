// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package parameters

import (
	"fmt"
	"sort"
)

type LockedParameter struct {
	Component string `yaml:",omitempty"`
	Name      string
	Value     interface{}
	Env       string `yaml:",omitempty"`
}

type RawOutput struct {
	Name  string
	Value string
}

type CapturedOutput struct {
	Component       string      `yaml:",omitempty" json:"component,omitempty"`
	ComponentOrigin string      `yaml:"componentOrigin,omitempty" json:"-"`
	ComponentKind   string      `yaml:"componentKind,omitempty" json:"-"`
	Name            string      `json:"name"`
	Value           interface{} `json:"value"`
	Brief           string      `yaml:",omitempty" json:"brief,omitempty"`
	Kind            string      `yaml:",omitempty" json:"kind,omitempty"`
}

type LockedParameters map[string]LockedParameter
type RawOutputs map[string]string
type CapturedOutputs map[string]CapturedOutput

type ExpandedOutput struct {
	Name  string
	Value interface{}
	Brief string `yaml:",omitempty"`
	Kind  string `yaml:",omitempty"`
}

func (p *LockedParameter) QName() string {
	return lockedParameterQualifiedName(p)
}

func (o *CapturedOutput) QName() string {
	return capturedOutputQualifiedName(o)
}

func lockedParameterQualifiedName(parameter *LockedParameter) string {
	return parameterQualifiedName(parameter.Name, parameter.Component)
}

func capturedOutputQualifiedName(output *CapturedOutput) string {
	return OutputQualifiedName(output.Name, output.Component)
}

func parameterQualifiedName(name, component string) string {
	if component != "" {
		return fmt.Sprintf("%s|%s", name, component)
	}
	return name
}

func OutputQualifiedName(name, component string) string {
	if component != "" {
		return fmt.Sprintf("%s:%s", component, name)
	}
	return name
}

// SortedOutputsList returns CapturedOutputs in deterministic QName order.
func SortedOutputsList(outputs CapturedOutputs) []CapturedOutput {
	if len(outputs) == 0 {
		return nil
	}
	keys := make([]string, 0, len(outputs))
	for k := range outputs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]CapturedOutput, 0, len(keys))
	for _, k := range keys {
		out = append(out, outputs[k])
	}
	return out
}
