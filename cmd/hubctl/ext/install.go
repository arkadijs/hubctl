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
	"regexp"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/git"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

const (
	ExtensionsGitRemote = "https://github.com/arkadijs/hubctl-extensions.git"
	ExtensionsRef       = "main"
)

type gitStep struct {
	args []string
	dir  string
}

var commitRef = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// cloneSteps returns the git commands that fetch `ref` into `dir`. A branch or tag name is cloned
// directly (`git clone -b`); a commit hash cannot be, so it is cloned and checked out (detached).
func cloneSteps(repo, ref, dir string) []gitStep {
	if commitRef.MatchString(ref) {
		return []gitStep{
			{args: []string{"git", "clone", repo, dir}},
			{args: []string{"git", "checkout", "-q", ref}, dir: dir},
		}
	}
	return []gitStep{{args: []string{"git", "clone", "-b", ref, repo, dir}}}
}

func defaultExtensionsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.Getenv("HOME")
	}
	hubctlPath := filepath.Join(home, hubctlDir)
	legacyPath := filepath.Join(home, legacyHubDir)
	if _, err := os.Stat(hubctlPath); err == nil {
		return hubctlPath
	}
	if _, err := os.Stat(legacyPath); err == nil {
		return legacyPath
	}
	return hubctlPath // fresh install
}

func Install(repo, ref, dir string) error {
	if repo == "" {
		repo = ExtensionsGitRemote
	}
	if ref == "" {
		ref = ExtensionsRef
	}
	if dir == "" {
		dir = defaultExtensionsDir()
	}

	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		util.Warn("`%s` already exist; try `hubctl extensions update`?", dir)
		return nil
	}

	for _, step := range cloneSteps(repo, ref, dir) {
		cmd := exec.Cmd{
			Path:   git.GitBinPath(),
			Args:   step.args,
			Dir:    step.dir,
			Stdin:  os.Stdin,
			Stdout: os.Stdout,
			Stderr: os.Stderr,
		}
		if config.Debug {
			log.Printf("Cloning extensions repository: %v", cmd.Args)
		}
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("unable to install extensions from %s (%s) into `%s`: %w", repo, ref, dir, err)
		}
	}

	if err := runHookInDir(dir, "post-install", false); err != nil {
		util.Warn("Unable to run post-install hook in %s: %v", dir, err)
	}

	if config.Verbose {
		log.Printf("Hub CTL extensions installed into %s", dir)
	}
	reportContract(dir)
	return nil
}

func Update(dir string) error {
	if dir == "" {
		dir = defaultExtensionsDir()
	}

	updateHook := filepath.Join(dir, "update")
	if _, err := os.Stat(updateHook); err == nil {
		if err := runHookInDir(dir, "update", true); err != nil {
			util.Warn("Unable to run update in %s: %v", dir, err)
		}
	} else {
		cmd := exec.Cmd{
			Path:   git.GitBinPath(),
			Args:   []string{"git", "pull"},
			Dir:    dir,
			Stdin:  os.Stdin,
			Stdout: os.Stdout,
			Stderr: os.Stderr,
		}
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("unable to update extensions in `%s`: %w", dir, err)
		}
		if err := runHookInDir(dir, "post-install", false); err != nil {
			util.Warn("Unable to run post-install hook in %s: %v", dir, err)
		}
	}

	if config.Verbose {
		log.Printf("Hub CTL extensions updated in %s", dir)
	}
	reportContract(dir)
	return nil
}

func runHookInDir(dir, hookName string, returnErr bool) error {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = dir
	}
	hook := filepath.Join(absDir, hookName)
	if _, err := os.Stat(hook); err != nil {
		if !returnErr {
			util.Warn("No %s hook %s: %v", hookName, hook, err)
			return nil
		}
		return err
	}
	cmd := exec.Cmd{
		Path:   hook,
		Args:   []string{hook},
		Dir:    absDir,
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}
	if err := cmd.Run(); err != nil {
		if returnErr {
			return err
		}
		util.Warn("Unable to run %s hook in %s: %v", hookName, dir, err)
	}
	return nil
}
