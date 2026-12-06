// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func exitCode(t *testing.T, err error) int {
	t.Helper()
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	return exitErr.ExitCode()
}

// -c together with -o/-l is a union, but a -c component inside the window is rejected up front:
// exit 1, message printed once, state file untouched.
func TestIntegration_ComponentsWithWindowUnionAndRedundancyError(t *testing.T) {
	dir := t.TempDir()
	writeSimpleStack(t, dir, "", []string{"c1", "c2", "c3", "c4"}, nil)
	mustRunHubctl(t, dir, nil, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")

	_, stderr, err := runHubctl(t, dir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state",
		"--git-outputs=false", "-c", "c2", "-o", "c2", "-l", "c3")
	assert.Equal(t, 1, exitCode(t, err))
	assert.Equal(t, 1, strings.Count(stderr, "already inside the -o/-l range"), stderr)
	assert.Contains(t, stderr, "Error: component `c2` given with -c is already inside the -o/-l range `c2`..`c3`; "+
		"-c adds components outside the range - drop -c or narrow the range")
	assert.NoFileExists(t, filepath.Join(dir, "hub.yaml.state"))
	for _, n := range []string{"c1", "c2", "c3", "c4"} {
		assert.NoFileExists(t, filepath.Join(dir, n, "deployed.marker"))
	}

	// union: window c2..c3 plus c1 outside of it (-o needs an existing state file)
	mustRunHubctl(t, dir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state", "--git-outputs=false")
	for _, n := range []string{"c1", "c2", "c3", "c4"} {
		require.NoError(t, os.Remove(filepath.Join(dir, n, "deployed.marker")))
	}
	mustRunHubctl(t, dir, nil, "deploy", "hub.yaml.elaborate", "-s", "hub.yaml.state",
		"--git-outputs=false", "-c", "c1", "-o", "c2", "-l", "c3")
	assert.FileExists(t, filepath.Join(dir, "c1/deployed.marker"))
	assert.FileExists(t, filepath.Join(dir, "c2/deployed.marker"))
	assert.FileExists(t, filepath.Join(dir, "c3/deployed.marker"))
	assert.NoFileExists(t, filepath.Join(dir, "c4/deployed.marker"))

	// undeploy shares the rule (operation order is reversed: c4 is first)
	_, stderr, err = runHubctl(t, dir, nil, "undeploy", "hub.yaml.elaborate", "-s", "hub.yaml.state",
		"-c", "c3", "-o", "c4")
	assert.Equal(t, 1, exitCode(t, err))
	assert.Contains(t, stderr, "already inside the -o/-l range")
}

// Previously fatal paths now bubble up as a single `Error:` line with exit code 1.
func TestIntegration_FormerlyFatalPathsReturnErrors(t *testing.T) {
	dir := t.TempDir()
	writeSimpleStack(t, dir, "", []string{"a"}, nil)
	mustRunHubctl(t, dir, nil, "elaborate", "hub.yaml", "-o", "hub.yaml.elaborate")

	for _, args := range [][]string{
		{"render", "hub.yaml.elaborate", "-c", "nope"},
		{"invoke", "nope", "deploy", "-m", "hub.yaml.elaborate"},
		{"deploy", "no-such-file.elaborate", "-s", "x.state"},
	} {
		_, stderr, err := runHubctl(t, dir, nil, args...)
		assert.Equal(t, 1, exitCode(t, err), "%v: %s", args, stderr)
		assert.Equal(t, 1, strings.Count(stderr, "Error: "), "%v: %s", args, stderr)
	}
}
