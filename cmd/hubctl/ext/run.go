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
		newArgs := make([]string, 0, len(what[i:])+len(args))
		newArgs = append(newArgs, what[i:]...)
		newArgs = append(newArgs, args...)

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

// RunExtension runs the extension; a non-zero exit status of the extension is returned
// as *util.ExitError so the process exits with the same code without an extra message.
func RunExtension(what, args []string) error {
	code, err := runExtension(what, args)
	if err != nil {
		return fmt.Errorf("Unable to call %v extension: %v", what, err)
	}
	if code != 0 {
		return &util.ExitError{Code: code}
	}
	return nil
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
		Env:    extensionEnv(os.Environ(), executable),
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

// extensionEnv makes sure extension scripts can call back into hubctl via $HUBCTL / $HUB
// (both spellings kept for compatibility) no matter how the extension was started.
// Values already present in the environment are never overridden.
func extensionEnv(environ []string, executable string) []string {
	has := func(name string) bool {
		for _, kv := range environ {
			if strings.HasPrefix(kv, name+"=") && len(kv) > len(name)+1 {
				return true
			}
		}
		return false
	}
	env := append([]string(nil), environ...)
	set := func(name, value string) {
		if value != "" && !has(name) {
			env = append(env, name+"="+value)
		}
	}
	if bin, err := os.Executable(); err == nil {
		set("HUBCTL", bin)
		set("HUB", bin)
	}
	set("HUB_AWS_REGION", config.AwsRegion)
	set("HUBCTL_AWS_REGION", config.AwsRegion)
	return withExtensionBinPath(env, executable)
}

// withExtensionBinPath prepends `<dir>/bin` of the directory the extension was found in, followed
// by `bin/` of every other existing extension directory, to $PATH so extensions can call their
// helpers (e.g. `hubdir`) without setting up PATH themselves. Entries already in PATH are not duplicated.
func withExtensionBinPath(env []string, executable string) []string {
	dirs := []string{filepath.Dir(executable)}
	dirs = append(dirs, ExtensionDirs()...)
	var add []string
	seen := map[string]bool{}
	pathIdx, current := -1, ""
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			pathIdx, current = i, kv[len("PATH="):]
		}
	}
	for _, p := range filepath.SplitList(current) {
		seen[p] = true
	}
	for _, dir := range dirs {
		bin := filepath.Join(dir, "bin")
		if abs, err := filepath.Abs(bin); err == nil {
			bin = abs
		}
		if seen[bin] || !isDir(bin) {
			continue
		}
		seen[bin] = true
		add = append(add, bin)
	}
	if len(add) == 0 {
		return env
	}
	value := strings.Join(add, string(os.PathListSeparator))
	if current != "" {
		value += string(os.PathListSeparator) + current
	}
	if pathIdx >= 0 {
		env[pathIdx] = "PATH=" + value
	} else {
		env = append(env, "PATH="+value)
	}
	return env
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
