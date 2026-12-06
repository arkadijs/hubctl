// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package kube

import (
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

const (
	kubernetesStackNameOutput     = "dns.name"
	kubernetesDomainOutput        = "dns.domain"
	kubernetesFlavorOutput        = "kubernetes.flavor"
	kubernetesApiEndpointOutput   = "kubernetes.api.endpoint"
	kubernetesApiTokenOutput      = "kubernetes.api.token"
	kubernetesApiCaCertOutput     = "kubernetes.api.caCert"
	kubernetesApiClientCertOutput = "kubernetes.api.clientCert"
	kubernetesApiClientKeyOutput  = "kubernetes.api.clientKey"
	kubernetesEksClusterOutput    = "kubernetes.eks.cluster"
	kubernetesGkeClusterOutput    = "kubernetes.gke.cluster"
	kubernetesFileRefPrefix       = "file:"
)

var (
	KubernetesDefaultProviders = []string{
		"kubernetes", "eks", "gke", "aks",
		"stack-k8s-aws", "stack-k8s-eks", "stack-k8s-gke", "stack-k8s-aks",
		"k8s-aws", "k8s-eks", "k8s-gke", "k8s-aks", "k8s-hybrid",
		"k8s-metal", "k8s-openshift"}
	kubernetesApiKeysFileSuf = map[string]string{
		kubernetesApiCaCertOutput:     "-ca.pem",
		kubernetesApiClientCertOutput: "-client.pem",
		kubernetesApiClientKeyOutput:  "-client-key.pem",
	}
	KubernetesParameters = []string{kubernetesDomainOutput, kubernetesFlavorOutput, kubernetesApiEndpointOutput,
		kubernetesApiTokenOutput, kubernetesApiCaCertOutput, kubernetesApiClientCertOutput, kubernetesApiClientKeyOutput,
		kubernetesEksClusterOutput, kubernetesGkeClusterOutput}
	KubernetesKeysParameters = []string{
		kubernetesApiCaCertOutput, kubernetesApiClientCertOutput, kubernetesApiClientKeyOutput}
	KubernetesSecretParameters = []string{
		kubernetesApiTokenOutput, kubernetesApiCaCertOutput, kubernetesApiClientCertOutput, kubernetesApiClientKeyOutput}
)

func CaptureKubernetes(component *manifest.ComponentRef, stackBaseDir string, componentsBaseDir string,
	componentOutputs parameters.CapturedOutputs) parameters.CapturedOutputs {

	outputs := make(parameters.CapturedOutputs)

	componentName := manifest.ComponentQualifiedNameFromRef(component)
	flavor := "k8s-aws"
	if o, exist := componentOutputs[parameters.OutputQualifiedName(kubernetesFlavorOutput, componentName)]; exist {
		flavor = util.String(o.Value)
	}

	domainQName := parameters.OutputQualifiedName(kubernetesDomainOutput, componentName)
	if _, exists := componentOutputs[domainQName]; !exists {
		util.Warn("Component `%s` declared to provide Kubernetes but no `%s` output found", componentName, domainQName)
		if len(componentOutputs) > 0 {
			log.Print("Outputs:")
			parameters.PrintCapturedOutputs(componentOutputs)
		}
		return outputs
	}

	switch flavor {
	case "k8s-aws":
		var missing []string
		for _, outputName := range KubernetesKeysParameters {
			outputQName := parameters.OutputQualifiedName(outputName, componentName)
			if _, exists := componentOutputs[outputQName]; !exists {
				missing = append(missing, outputName)
			}
		}
		if len(missing) > 0 {
			util.Warn("Component `%s` declared to provide Kubernetes but some key/certs output(s) are missing: %v",
				componentName, missing)
		}

	case "eks":
		caQName := parameters.OutputQualifiedName(kubernetesApiCaCertOutput, componentName)
		_, exists := componentOutputs[caQName]
		if !exists {
			util.Warn("Component `%s` declared to provide EKS Kubernetes but no `%s` output found", componentName, caQName)
			if config.Debug && len(componentOutputs) > 0 {
				log.Print("Outputs:")
				parameters.PrintCapturedOutputs(componentOutputs)
			}
		}

	case "openshift":
		tokenQName := parameters.OutputQualifiedName(kubernetesApiTokenOutput, componentName)
		_, exists := componentOutputs[tokenQName]
		if !exists {
			util.Warn("Component `%s` declared to provide OpenShift Kubernetes but no `%s` output found", componentName, tokenQName)
			if config.Debug && len(componentOutputs) > 0 {
				log.Print("Outputs:")
				parameters.PrintCapturedOutputs(componentOutputs)
			}
		}

	case "gke":
		caQName := parameters.OutputQualifiedName(kubernetesApiCaCertOutput, componentName)
		tokenQName := parameters.OutputQualifiedName(kubernetesApiTokenOutput, componentName)
		_, caExists := componentOutputs[caQName]
		_, tokenExists := componentOutputs[tokenQName]
		if !caExists || !tokenExists {
			util.Warn("Component `%s` declared to provide GKE Kubernetes but no `%s` or `%s` output found", componentName, tokenQName, caQName)
			if config.Debug && len(componentOutputs) > 0 {
				log.Print("Outputs:")
				parameters.PrintCapturedOutputs(componentOutputs)
			}
		}

	case "aks":
		caQName := parameters.OutputQualifiedName(kubernetesApiCaCertOutput, componentName)
		tokenQName := parameters.OutputQualifiedName(kubernetesApiTokenOutput, componentName)
		_, caExists := componentOutputs[caQName]
		_, tokenExists := componentOutputs[tokenQName]
		if !caExists || !tokenExists {
			util.Warn("Component `%s` declared to provide AKS Kubernetes but no `%s` or `%s` output found", componentName, tokenQName, caQName)
			if config.Debug && len(componentOutputs) > 0 {
				log.Print("Outputs:")
				parameters.PrintCapturedOutputs(componentOutputs)
			}
		}
	}

	return outputs
}

func firstNonEmptyEnviron(names ...string) (string, string) {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return n, v
		}
	}
	return "", ""
}

func SetupKubernetes(params parameters.LockedParameters,
	provider string, outputs parameters.CapturedOutputs,
	context string, overwrite, keepPems bool) error {

	kubectl := "kubectl"

	domain, _ := mayOutput(params, outputs, provider, kubernetesDomainOutput)
	if domain == "" {
		if envName, val := firstNonEmptyEnviron("HUB_DOMAIN_NAME", "DOMAIN_NAME"); val != "" {
			if config.Debug {
				log.Printf("Using `%s` from %s as %s", val, envName, kubernetesDomainOutput)
			}
			domain = val
		} else if stackName, _ := mayOutput(params, outputs, provider, kubernetesStackNameOutput); stackName != "" {
			if config.Debug {
				log.Printf("Using `%s` from %s as Kubernetes context domain", stackName, kubernetesStackNameOutput)
			}
			domain = stackName
		} else if envName, val := firstNonEmptyEnviron("HUB_STACK_NAME", "STACK_NAME"); val != "" {
			if config.Debug {
				log.Printf("Using `%s` from %s as Kubernetes context domain", val, envName)
			}
			domain = val
		}
	}
	if domain == "" {
		return util.MaybeError("Unable to setup Kubeconfig: neither `%s` / `%s` nor HUB_DOMAIN_NAME / HUB_STACK_NAME is set",
			kubernetesDomainOutput, kubernetesStackNameOutput)
	}
	if context == "" {
		context = domain
	}

	flavor, _ := mayOutput(params, outputs, provider, kubernetesFlavorOutput)
	if flavor == "" {
		flavor = "k8s-aws"
	}

	eksClusterName := ""
	bearerToken := ""
	switch flavor {
	case "eks":
		var err error
		eksClusterName, err = mustOutput(params, outputs, provider, kubernetesEksClusterOutput)
		if err != nil {
			return err
		}
		bearerToken, _ = mayOutput(params, outputs, provider, kubernetesApiTokenOutput)
	case "openshift", "gke", "aks":
		var err error
		bearerToken, err = mustOutput(params, outputs, provider, kubernetesApiTokenOutput)
		if err != nil {
			return err
		}
	}

	configFilename, err := kubeconfigFilename()
	if err != nil {
		util.WarnOnce("Unable to setup Kubeconfig: %v", err)
		return nil
	}

	var configCmd string
	if config.SwitchKubeconfigContext {
		if config.Verbose {
			log.Printf("Changing Kubeconfig context to `%s`", context)
		}
		configCmd = "use-context"
	} else {
		if config.Verbose {
			log.Printf("Checking Kubeconfig context `%s`", context)
		}
		configCmd = "get-contexts"
	}

	outBytes, err := execOutput(kubectl, "config", configCmd, context)
	if err == nil {
		if !overwrite {
			// check CA cert match to
			// catch Kubeconfig leftovers from previous deployment to the same domain name
			if ca, exist := mayOutput(params, outputs, provider, kubernetesApiCaCertOutput); exist && ca != "" {
				warnClusterCaCertMismatch(configFilename, context, ca)
			}
			return nil
		}
	} else {
		out := string(outBytes)
		if !strings.Contains(out, "no context exists") && !strings.Contains(out, "not found") {
			if err := util.MaybeError("kubectl failed: %v", err); err != nil {
				return err
			}
		}
	}

	if config.Verbose {
		if provider != "" {
			log.Printf("Setting up Kubeconfig from `%s` outputs", provider)
			if config.Debug {
				parameters.PrintCapturedOutputsByComponent(outputs, provider)
			}
		} else {
			log.Printf("Setting up Kubeconfig from stack parameters")
		}
	}

	filenameBase := filepath.Join(filepath.Dir(configFilename), strings.ReplaceAll(domain, ".", "-"))
	caCertFile := filenameBase + kubernetesApiKeysFileSuf[kubernetesApiCaCertOutput]
	clientCertFile := filenameBase + kubernetesApiKeysFileSuf[kubernetesApiClientCertOutput]
	clientKeyFile := filenameBase + kubernetesApiKeysFileSuf[kubernetesApiClientKeyOutput]

	var caCert string
	caCertExist := true
	if flavor != "openshift" {
		var err error
		caCert, err = mustOutput(params, outputs, provider, kubernetesApiCaCertOutput)
		if err != nil {
			return err
		}
	} else {
		caCert, caCertExist = mayOutput(params, outputs, provider, kubernetesApiCaCertOutput)
	}
	var pemsWritten []string
	if caCertExist {
		if err := writeFile(caCertFile, caCert); err != nil {
			return err
		}
		pemsWritten = append(pemsWritten, caCertFile)
	}
	if util.Contains([]string{"k8s-aws", "hybrid", "metal"}, flavor) {
		clientCert, err := mustOutput(params, outputs, provider, kubernetesApiClientCertOutput)
		if err != nil {
			return err
		}
		if err := writeFile(clientCertFile, clientCert); err != nil {
			return err
		}
		clientKey, err := mustOutput(params, outputs, provider, kubernetesApiClientKeyOutput)
		if err != nil {
			return err
		}
		if err := writeFile(clientKeyFile, clientKey); err != nil {
			return err
		}
		pemsWritten = append(pemsWritten, clientCertFile, clientKeyFile)
	}

	apiEndpoint := domain
	if endpoint, exist := mayOutput(params, outputs, provider, kubernetesApiEndpointOutput); exist && endpoint != "" {
		apiEndpoint = endpoint
	}

	// the first failing kubectl call stops the rest (runKubectl becomes a no-op); checked below
	var kubectlErr error
	runKubectl := func(args ...string) {
		if kubectlErr == nil {
			kubectlErr = execChecked(kubectl, args...)
		}
	}

	clusterArgs := []string{"config", "set-cluster", domain, "--server=https://" + apiEndpoint}
	if caCertExist {
		clusterArgs = append(clusterArgs, "--embed-certs=true", "--certificate-authority="+caCertFile)
	}
	runKubectl(clusterArgs...)
	user := ""
	switch flavor {
	case "k8s-aws", "hybrid", "metal":
		user = "admin@" + domain
		runKubectl("config", "set-credentials", user,
			"--embed-certs=true",
			"--client-key="+clientKeyFile,
			"--client-certificate="+clientCertFile)

	case "eks":
		user = "eks-" + eksClusterName
		if bearerToken != "" {
			runKubectl("config", "set-credentials", user,
				"--token="+bearerToken)
			runKubectl("config", "unset", fmt.Sprintf("users.%s.exec", user))
		} else {
			runKubectl("config", "set-credentials", user,
				"--exec-api-version=client.authentication.k8s.io/v1beta1",
				"--exec-command=aws-iam-authenticator",
				"--exec-arg=token",
				"--exec-arg=-i",
				"--exec-arg="+eksClusterName)
			runKubectl("config", "unset", fmt.Sprintf("users.%s.token", user))
		}

	case "openshift", "gke", "aks":
		user = fmt.Sprintf("%s-%s", flavor, domain)
		runKubectl("config", "set-credentials", user,
			"--token="+bearerToken)
	}
	runKubectl("config", "set-context", context,
		"--cluster="+domain,
		"--user="+user,
		"--namespace=kube-system")
	if kubectlErr != nil {
		return kubectlErr
	}
	switchContext := config.SwitchKubeconfigContext
	if hubKubeconfig := os.Getenv("HUB_KUBECONFIG"); hubKubeconfig != "" {
		os.Setenv("KUBECONFIG", hubKubeconfig)
	}
	if !switchContext && os.Getenv("KUBECONFIG") != "" {
		// Hub CLI extensions expects a private Kubeconfig with current-context set
		outBytes, err := execOutput(kubectl, "config", "current-context")
		out := string(outBytes)
		if strings.Contains(out, "current-context is not set") {
			switchContext = true
		}
		if !switchContext && err != nil {
			if processErr, ok := err.(*exec.ExitError); ok && processErr.ExitCode() == 1 {
				switchContext = true
			}
		}
	}
	if switchContext {
		runKubectl("config", "use-context", context)
		if kubectlErr != nil {
			return kubectlErr
		}
	}
	if !keepPems {
		for _, filename := range pemsWritten {
			if err := os.Remove(filename); err != nil {
				util.WarnOnce("Unable to remove `%s`: %v", filename, err)
			} else if config.Debug {
				log.Printf("Removed `%s`", filename)
			}
		}
	}
	return nil
}

func mayOutput(params parameters.LockedParameters,
	outputs parameters.CapturedOutputs, component string, candidates ...string) (string, bool) {

	for _, name := range candidates {
		if component != "" {
			qName := parameters.OutputQualifiedName(name, component)
			output, exist := outputs[qName]
			if exist {
				return util.String(output.Value), true
			}
		}
		param, exist := params[name]
		if exist {
			return util.String(param.Value), true
		}
	}
	return "", false
}

func mustOutput(params parameters.LockedParameters,
	outputs parameters.CapturedOutputs, component string, candidates ...string) (string, error) {

	if value, exist := mayOutput(params, outputs, component, candidates...); exist {
		return value, nil
	}
	if component != "" {
		if len(outputs) > 0 {
			log.Print("Outputs:")
			parameters.PrintCapturedOutputs(outputs)
		}
		return "", fmt.Errorf("Component `%s` provides no %v output(s), nor such stack parameters are found", component, candidates)
	}
	return "", fmt.Errorf("No %v stack parameter(s) are found", candidates)
}

func writeFile(filename string, content string) error {
	// keys and certs: owner-only
	file, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("Unable to open `%s` for write: %v", filename, err)
	}
	wrote, err := strings.NewReader(content).WriteTo(file)
	if err != nil || wrote != int64(len(content)) {
		file.Close()
		return fmt.Errorf("Unable to write `%s`: %v", filename, err)
	}
	file.Close()
	if config.Debug {
		log.Printf("Wrote `%s`", filename)
	}
	return nil
}

func execOutput(name string, args ...string) ([]byte, error) {
	if config.Trace {
		log.Printf("Executing %s %v", name, args)
	}
	cmd := exec.Command(name, args...)
	outBytes, err := cmd.CombinedOutput()
	if err != nil || config.Debug {
		log.Printf("%s output:\n%s", name, outBytes)
	}
	return outBytes, err
}

func execChecked(name string, args ...string) error {
	if _, err := execOutput(name, args...); err != nil {
		return fmt.Errorf("%s failed: %v", name, err)
	}
	return nil
}

func warnClusterCaCertMismatch(configFilename, searchContext, ca string) {
	kubeconfig, err := readKubeconfig(configFilename)
	if err != nil {
		return
	}
	for _, context := range kubeconfig.Contexts {
		if context.Name == searchContext {
			clusterName := context.Context["cluster"]
			for _, cluster := range kubeconfig.Clusters {
				if cluster.Name == clusterName {
					configCaBase64, exist := cluster.Cluster["certificate-authority-data"]
					if exist && configCaBase64 != "" {
						title := searchContext
						if searchContext != clusterName {
							title = fmt.Sprintf("%s (%s)", searchContext, clusterName)
						}
						configCa, err := base64.StdEncoding.DecodeString(configCaBase64)
						if err != nil {
							break
						}
						if string(configCa) != ca {
							util.WarnOnce(`Kubeconfig %s CA certificate doesn't match stack Kubernetes CA certificate;
	You may want to 'kubectl config delete-context %s' for Hub CLI to re-create it`,
								title, searchContext)
						} else {
							if config.Trace {
								log.Printf("Kubeconfig %s CA certificate do match stack Kubernetes CA - good", title)
							}
						}
					}
					break
				}
			}
			break
		}
	}
}
