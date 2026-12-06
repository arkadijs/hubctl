// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package initialize

import (
	_ "embed"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

//go:embed hub.yaml.template
var stackManifestTemplate string

//go:embed hub-component.yaml.template
var componentManifestTemplate string

func InitStack(manifestDir string) error {
	return initManifest(manifestDir, "hub.yaml", stackManifestTemplate)
}

func InitComponent(manifestDir string) error {
	return initManifest(manifestDir, "hub-component.yaml", componentManifestTemplate)
}

func initManifest(dir string, templateName string, template string) error {
	file, manifest, project, err := initFile(dir, templateName)
	if err != nil {
		return err
	}
	yaml := strings.ReplaceAll(template, "${project}", project)

	wrote, err := strings.NewReader(yaml).WriteTo(file)
	if err != nil || wrote != int64(len(yaml)) {
		file.Close()
		return fmt.Errorf("Unable to save `%s`; wrote %d bytes: %v", manifest, wrote, err)
	}
	file.Close()
	log.Printf("Wrote `%s` for project %s", manifest, project)
	return nil
}

func initFile(dir string, template string) (*os.File, string, string, error) {
	const defaultModeDir = 0775
	const defaultModeFile = 0664

	info, err := os.Stat(dir)
	if err != nil {
		if !util.NoSuchFile(err) {
			return nil, "", "", fmt.Errorf("Unable to init in `%s` directory: %v", dir, err)
		}
		err = os.Mkdir(dir, defaultModeDir)
		if err != nil {
			return nil, "", "", fmt.Errorf("Unable to init in `%s` directory: mkdir failed: %v", dir, err)
		}
	} else {
		if !info.IsDir() {
			return nil, "", "", fmt.Errorf("Unable to init in `%s`: not a directory", dir)
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", "", fmt.Errorf("Unable to determine absolute path to `%s`: %v", dir, err)
	}
	project := filepath.Base(abs)

	manifest := filepath.Join(dir, template)
	info, err = os.Stat(manifest)
	if err != nil {
		if !util.NoSuchFile(err) {
			return nil, "", "", fmt.Errorf("Unable to init `%s`: %v", manifest, err)
		}
	} else {
		if info.IsDir() {
			return nil, "", "", fmt.Errorf("Unable to init `%s`: is a directory", manifest)
		}
		if !config.Force {
			return nil, "", "", fmt.Errorf("`%s` exist, add --force to override", manifest)
		}
	}
	file, err := os.OpenFile(manifest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, defaultModeFile)
	if err != nil {
		return nil, "", "", fmt.Errorf("Unable to init `%s`: %v", manifest, err)
	}

	return file, manifest, project, nil
}
