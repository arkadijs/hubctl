// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package ext

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

const (
	hubctlDir    = ".hubctl"
	legacyHubDir = ".hub"
)

func ExtensionDirs() []string {
	searchDirs := []string{
		filepath.Join(".", hubctlDir),
		filepath.Join(".", legacyHubDir),
	}

	for _, envName := range []string{"HUBCTL_EXTENSIONS", "HUB_EXTENSIONS"} {
		if customDir := os.Getenv(envName); customDir != "" {
			searchDirs = append(searchDirs, customDir)
		}
	}

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("HOME")
	}
	if home != "" {
		searchDirs = append(searchDirs,
			filepath.Join(home, hubctlDir),
			filepath.Join(home, legacyHubDir),
		)
	} else if config.Verbose {
		util.Warn("Unable to lookup $HOME: no home directory set in OS environment")
	}

	searchDirs = append(searchDirs,
		"/usr/local/share/hubctl",
		"/usr/local/share/hub",
		"/usr/share/hubctl",
		"/usr/share/hub",
	)
	return searchDirs
}

func ExtensionPath(what, args []string) (string, []string, error) {
	searchDirs := ExtensionDirs()

	for i := len(what); i > 0; i-- {
		suffix := strings.Join(what[0:i], "-")
		newArgs := append(what[i:], args...)

		for _, prefix := range []string{"hubctl-", "hub-"} {
			script := prefix + suffix

			if config.Trace {
				log.Printf("Trying %s with args %v", script, newArgs)
			}

			for _, dir := range searchDirs {
				path := filepath.Join(dir, script)
				info, err := os.Stat(path)
				if err != nil {
					if util.NoSuchFile(err) {
						continue
					}
					util.Warn("Unable to stat `%s`: %v", path, err)
					continue
				}
				if !info.IsDir() {
					return path, newArgs, nil
				}
			}

			if path, err := exec.LookPath(script); err == nil {
				return path, newArgs, nil
			}
		}
	}

	customHubDir := os.Getenv("HUBCTL_EXTENSIONS")
	if customHubDir == "" {
		customHubDir = os.Getenv("HUB_EXTENSIONS")
	}
	printCustomHubDir := ""
	if customHubDir != "" {
		printCustomHubDir = fmt.Sprintf(", extensions env=%s", customHubDir)
	}

	maybeInstall := ""
	if customHubDir == "" {
		home, _ := os.UserHomeDir()
		if home != "" {
			verb := "install"
			if _, err := os.Stat(filepath.Join(home, hubctlDir)); err == nil {
				verb = "update"
			} else if _, err := os.Stat(filepath.Join(home, legacyHubDir)); err == nil {
				verb = "update"
			}
			maybeInstall = fmt.Sprintf("\n\t%s Hub CTL extensions with `hubctl extensions %[1]s`?", verb)
		}
	}

	return "", nil, fmt.Errorf("Extension not found in %v%s, nor $PATH%s", searchDirs, printCustomHubDir, maybeInstall)
}

func RunExtension(what, args []string) {
	code, err := runExtension(what, args)
	if err != nil {
		log.Fatalf("Unable to call %v extension: %v", what, err)
	}
	os.Exit(code)
}

func runExtension(what, args []string) (int, error) {
	if config.Debug {
		log.Printf("Searching extension %v with args %v", what, args)
	}
	executable, args, err := ExtensionPath(what, args)
	if err != nil {
		return 0, err
	}
	if config.Debug {
		log.Printf("Found extension %s %v", executable, args)
	}
	cmd := exec.Cmd{
		Path:   executable,
		Args:   append([]string{filepath.Base(executable)}, args...),
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}
	err = cmd.Run()
	if err != nil {
		if exitError, ok := err.(*exec.ExitError); ok {
			return exitError.ExitCode(), nil
		}
		code := 0
		if ps := cmd.ProcessState; ps != nil {
			code = ps.ExitCode()
		}
		return code, err
	}
	return 0, nil
}
