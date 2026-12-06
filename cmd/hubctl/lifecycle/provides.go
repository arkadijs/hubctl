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
	"strings"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/kube"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

func captureProvides(component *manifest.ComponentRef, stackBaseDir string, componentsBaseDir string, provides []string,
	componentOutputs parameters.CapturedOutputs) parameters.CapturedOutputs {

	outputs := make(parameters.CapturedOutputs)
	for _, prov := range provides {
		switch prov {
		case "kubernetes":
			kubernetesParams := kube.CaptureKubernetes(component, stackBaseDir, componentsBaseDir, componentOutputs)
			parameters.MergeOutputs(outputs, kubernetesParams)

		default:
		}
	}
	return outputs
}

func mergePlatformProvides(provides map[string][]string, platformProvides []string) {
	platform := "*platform*"
	for _, provide := range platformProvides {
		providers, exist := provides[provide]
		if exist {
			providers = append(providers, platform)
		} else {
			providers = []string{platform}
		}
		provides[provide] = providers
	}
}

// mergeProvides registers what the component provides. It always records the provides, and returns
// an error when the component declared `kubernetes` but its outputs are incomplete: the caller routes
// it through util.MaybeError2 so the state is marked and flushed before exit (honours --force).
func mergeProvides(provides map[string][]string, componentName string, componentProvides []string,
	componentOutputs parameters.CapturedOutputs) error {

	var problem error

	for _, prov := range componentProvides {
		switch prov {
		case "kubernetes":
			epQName := parameters.OutputQualifiedName("kubernetes.api.endpoint", componentName)
			if _, exist := componentOutputs[epQName]; !exist {
				log.Printf("Component `%s` declared to provide `%s` but no `%s` output found",
					componentName, prov, epQName)
				log.Print("Outputs:")
				parameters.PrintCapturedOutputs(componentOutputs)
				if problem == nil {
					problem = fmt.Errorf("component `%s` declared to provide `%s` but no `%s` output found",
						componentName, prov, epQName)
				}
			}
			domainQName := parameters.OutputQualifiedName("dns.domain", componentName)
			nameQName := parameters.OutputQualifiedName("dns.name", componentName)
			_, hasDomain := componentOutputs[domainQName]
			_, hasName := componentOutputs[nameQName]
			if !hasDomain && !hasName &&
				os.Getenv("HUB_DOMAIN_NAME") == "" && os.Getenv("DOMAIN_NAME") == "" &&
				os.Getenv("HUB_STACK_NAME") == "" && os.Getenv("STACK_NAME") == "" {
				log.Printf("Component `%s` declared to provide `%s` but neither `%s` nor `%s` output found",
					componentName, prov, domainQName, nameQName)
				log.Print("Outputs:")
				parameters.PrintCapturedOutputs(componentOutputs)
				if problem == nil {
					problem = fmt.Errorf("component `%s` declared to provide `%s` but neither `%s` nor `%s` output found",
						componentName, prov, domainQName, nameQName)
				}
			}

		default:
		}

		who, exist := provides[prov]
		if !exist {
			who = []string{componentName}
		} else if !util.Contains(who, componentName) { // check because of re-deploy
			if config.Debug {
				log.Printf("`%s` already provides `%s`, but component `%s` also provides `%s`",
					strings.Join(who, ", "), prov, componentName, prov)
			}
			who = append(who, componentName)
		}
		provides[prov] = who
	}
	return problem
}

func eraseProvides(provides map[string][]string, componentName string) {
	for k, v := range provides {
		provides[k] = util.Omit(v, componentName)
		if len(provides[k]) == 0 {
			delete(provides, k)
		}
	}
}
