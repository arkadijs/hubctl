// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

// check there is a perfect match between components in Stack manifest and accompanied Components manifests
func checkComponentsManifests(components []manifest.ComponentRef, componentsManifests []manifest.Manifest) error {
	refs := manifest.ComponentsNamesFromRefs(components)
	docs := manifest.ComponentsNamesFromManifests(componentsManifests)
	sort.Strings(refs)
	sort.Strings(docs)
	if !util.Equal(refs, docs) {
		return fmt.Errorf("Components in stack manifest: %s;\n\tdoes not match components manifest documents: %s\n\t%s",
			strings.Join(refs, ", "), strings.Join(docs, ", "),
			"(do you have YAML file(s) with \\r\\n line endings?)")
	}
	return nil
}

// check sources is an accessible local directory
func checkComponentsSourcesExist(order []string, components []manifest.ComponentRef, stackBaseDir, componentsBaseDir string,
	skip func(int, string) bool) error {
	for i, name := range order {
		if skip != nil && skip(i, name) {
			continue
		}
		component := manifest.ComponentRefByName(components, name)
		compName := manifest.ComponentQualifiedNameFromRef(component)
		dir, err := manifest.ComponentSourceDirFromRef(component, stackBaseDir, componentsBaseDir)
		if err != nil {
			return err
		}
		info, err := os.Stat(dir)
		if err != nil {
			return fmt.Errorf("`%s` source directory for component `%s` not found: %v", dir, compName, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("`%s` source for component `%s` is not a directory", dir, compName)
		}
	}
	return nil
}

// check manifest.Lifecycle verbs
func checkLifecycleVerbs(order []string, components []manifest.ComponentRef, componentsManifests []manifest.Manifest,
	verbs []string, stackBaseDir, componentsBaseDir string,
	skip func(int, string) bool) error {

	optionalVerbs := []string{"backup"}
	for i, name := range order {
		if skip != nil && skip(i, name) {
			continue
		}
		component := manifest.ComponentRefByName(components, name)
		dir, err := manifest.ComponentSourceDirFromRef(component, stackBaseDir, componentsBaseDir)
		if err != nil {
			return err
		}
		for _, verb := range verbs {
			if util.Contains(optionalVerbs, verb) {
				continue
			}
			componentManifest := manifest.ComponentManifestByRef(componentsManifests, component)
			impl, err := probeImplementation(dir, verb, componentManifest)
			if !impl {
				msg := fmt.Sprintf("`%s` component in `%s` has no `%s` implementation: %v",
					manifest.ComponentQualifiedNameFromRef(component), dir, verb, err)
				if componentManifest.Lifecycle.Bare == "allow" {
					if config.Debug {
						log.Print(msg)
					}
				} else {
					return fmt.Errorf("%s;\n\tTry setting `lifecycle.bare: allow` in component's manifest if it's your intention", msg)
				}
			}
		}
	}
	return nil
}

func checkLifecycleOrder(components []manifest.ComponentRef, lifecycle manifest.Lifecycle) error {
	refs := manifest.ComponentsNamesFromRefs(components)
	sorted := make([]string, len(refs))
	copy(sorted, refs)
	order := make([]string, len(lifecycle.Order))
	copy(order, lifecycle.Order)
	sort.Strings(sorted)
	sort.Strings(order)
	if !util.Equal(sorted, order) {
		lifecycleOrder := "(not specified)"
		if len(lifecycle.Order) > 0 {
			lifecycleOrder = strings.Join(lifecycle.Order, ", ")
		}
		return fmt.Errorf("Components: %s;\n\tdoes not match `lifecycle.order`: %s",
			strings.Join(refs, ", "), lifecycleOrder)
	}

	if len(lifecycle.Mandatory) > 0 && len(lifecycle.Optional) > 0 {
		util.Warn("Both\n\tlifecycle.mandatory = %v and\n\tlifecycle.optional = %v are set",
			lifecycle.Mandatory, lifecycle.Optional)
	}
	if !util.ContainsAll(sorted, lifecycle.Mandatory) {
		return fmt.Errorf("lifecycle.mandatory = %v does not match component list:\n\t%v", lifecycle.Mandatory, sorted)
	}
	if !util.ContainsAll(sorted, lifecycle.Optional) {
		return fmt.Errorf("lifecycle.optional = %v does not match component list:\n\t%v", lifecycle.Optional, sorted)
	}
	return nil
}

func checkVerbs(componentName string, availableVerbs []string, verb string) error {
	for _, supported := range availableVerbs {
		if verb == supported {
			return nil
		}
	}
	available := "(none)"
	if len(availableVerbs) > 0 {
		available = strings.Join(availableVerbs, ", ")
	}
	return util.MaybeError("Verb `%s` is not supported by component `%s`, available verbs: %s",
		verb, componentName, available)
}

func checkLifecycleRequires(components []manifest.ComponentRef, requires manifest.RequiresTuning) error {
	refs := manifest.ComponentsNamesFromRefs(components)
	sorted := make([]string, len(refs))
	copy(sorted, refs)
	sort.Strings(sorted)
	for _, req := range requires.Optional {
		i := strings.Index(req, ":")
		if i > 0 && i < len(req)-1 {
			component := req[i+1:]
			if !util.Contains(refs, component) {
				return fmt.Errorf("lifecycle.requires.optional = %s component `%s` does not match component list:\n\t%v",
					req, component, sorted)
			}
		}
	}
	return nil
}

func checkComponentsDepends(components []manifest.ComponentRef, order []string) error {
	for _, component := range components {
		if len(component.Depends) > 0 && !util.ContainsAll(order, component.Depends) {
			var missing []string
			for _, dep := range component.Depends {
				if !util.Contains(order, dep) {
					missing = append(missing, dep)
				}
			}
			return fmt.Errorf("Component `%s` `depends: %v` does not match component list",
				manifest.ComponentQualifiedNameFromRef(&component), missing)
		}
	}
	return nil
}

func checkStateMatch(state *state.StateManifest, elaborate *manifest.Manifest, stackParameters parameters.LockedParameters) error {
	errs := make([]error, 0)

	if state.Meta.Name != "" && state.Meta.Name != elaborate.Meta.Name {
		errs = append(errs, fmt.Errorf("State meta.name = `%s` does not match elaborate meta.name = `%s`",
			state.Meta.Name, elaborate.Meta.Name))
	}

	parametersToMatch := []string{"cloud.kind", "cloud.region", "terraform.bucket.name", "dns.name", "dns.domain"}
	for _, name := range parametersToMatch {
		if stackParam, exist := stackParameters[name]; exist {
			for _, stateParam := range state.StackParameters {
				if stateParam.QName() == name {
					if util.String(stateParam.Value) != util.String(stackParam.Value) {
						errs = append(errs, fmt.Errorf("Parameter `%s` state value `%v` does not match stack parameter value `%v`",
							name, stateParam.Value, stackParam.Value))
					}
					break
				}
			}
		}
	}

	if len(state.Components) > 2 {
		stateComponents := make([]string, 0, len(state.Components))
		stackComponents := manifest.ComponentsNamesFromRefs(elaborate.Components)
		found := 0
		for stateComponent := range state.Components {
			stateComponents = append(stateComponents, stateComponent)
			if util.Contains(stackComponents, stateComponent) {
				found++
			}
		}
		if found < len(stateComponents)/2 {
			sort.Strings(stackComponents)
			sort.Strings(stateComponents)
			errs = append(errs, fmt.Errorf("State components:\n\t\t%s\n\t\t\tdoes not match stack components:\n\t\t%s",
				strings.Join(stateComponents, ", "), strings.Join(stackComponents, ", ")))
		}
	}

	if len(errs) > 0 {
		msg := fmt.Sprintf("State file does not match deployment manifest (elaborate):\n\t%s", util.Errors("\n\t", errs...))
		if config.Force {
			util.Warn("%s", msg)
		} else {
			return errors.New(msg)
		}
	}
	return nil
}
