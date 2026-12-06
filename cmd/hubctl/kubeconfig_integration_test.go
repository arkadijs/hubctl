// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// kube.Kubeconfig errors must reach the exit code (regression: the error was dropped and the
// command exited 0 on a missing state file).
func TestIntegration_KubeconfigErrorSetsExitCode(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	_, stderr, err := runHubctl(t, dir, map[string]string{"HOME": home}, "kubeconfig", "does-not-exist.state")
	assert.Equal(t, 1, exitCode(t, err), stderr)
	assert.Contains(t, stderr, "Error:")
}
