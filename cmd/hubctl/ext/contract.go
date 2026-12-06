// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package ext

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Masterminds/semver/v3"
	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

// ContractFile is the name of the compatibility contract file located at the root
// of an extensions directory (repository):
//
//	version: 1.2.3      # version of the extensions set
//	minHubctl: 1.0.0    # minimal hubctl version the extensions require
const ContractFile = "hubctl-extensions.yaml"

type Contract struct {
	Version   string `yaml:"version"`
	MinHubctl string `yaml:"minHubctl"`
}

// ReadContract reads the contract file from dir. It returns (nil, nil) if the file does not exist.
func ReadContract(dir string) (*Contract, error) {
	path := filepath.Join(dir, ContractFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if util.NoSuchFile(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("unable to read `%s`: %w", path, err)
	}
	var c Contract
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("unable to parse `%s`: %w", path, err)
	}
	return &c, nil
}

// CompatWarning returns a human readable warning if hubctl (build ref `hubctlRef`) is older than
// the contract `minHubctl` requires, or if the contract itself is malformed. It returns an empty string
// if all is well. Non-semver hubctl refs (development builds: master, main, branch names) are
// silently considered compatible.
func CompatWarning(c *Contract, hubctlRef string) string {
	if c == nil || c.MinHubctl == "" {
		return ""
	}
	min, err := semver.NewVersion(c.MinHubctl)
	if err != nil {
		return fmt.Sprintf("extensions %s: `minHubctl: %s` in %s is not a valid semantic version",
			c.versionOrUnknown(), c.MinHubctl, ContractFile)
	}
	have, err := semver.NewVersion(hubctlRef)
	if err != nil {
		return ""
	}
	if have.LessThan(min) {
		return fmt.Sprintf("extensions %s require Hub CTL >= %s but this is %s; upgrade hubctl or install older extensions",
			c.versionOrUnknown(), min, have)
	}
	return ""
}

func (c *Contract) versionOrUnknown() string {
	if c.Version == "" {
		return "(unknown version)"
	}
	return c.Version
}

// FindContract returns the contract of the first extensions directory (in ExtensionDirs order) having one,
// and that directory.
func FindContract() (*Contract, string, error) {
	for _, dir := range ExtensionDirs() {
		c, err := ReadContract(dir)
		if err != nil {
			return nil, dir, err
		}
		if c != nil {
			return c, dir, nil
		}
	}
	return nil, "", nil
}

// reportContract prints the extensions version and warns on incompatibility. It never fails.
func reportContract(dir string) {
	c, err := ReadContract(dir)
	if err != nil {
		util.Warn("%v", err)
		return
	}
	if c == nil {
		return
	}
	if c.Version != "" {
		fmt.Printf("Hub CTL extensions version %s\n", c.Version)
	}
	if w := CompatWarning(c, util.Ref()); w != "" {
		util.Warn("%s", w)
	}
}
