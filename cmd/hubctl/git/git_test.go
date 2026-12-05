// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, string(out))
}

func TestNativeGitCloneAndPullWithReset(t *testing.T) {
	originDir := t.TempDir()
	runGit(t, originDir, "init", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(originDir, "hub-component.yaml"), []byte("version: 1\nkind: component\nmeta:\n  name: comp1\n"), 0644))
	runGit(t, originDir, "add", ".")
	runGit(t, originDir, "commit", "-m", "v1")

	workDir := t.TempDir()
	manifestPath := filepath.Join(workDir, "hub.yaml")
	manifestYAML := "version: 1\nkind: stack\nmeta:\n  name: test\ncomponents:\n  - name: comp1\n    source:\n      dir: components/comp1\n      git:\n        remote: " + originDir + "\n        ref: main\n"
	require.NoError(t, os.WriteFile(manifestPath, []byte(manifestYAML), 0644))

	// 1. Clone into nested non-existent directory `components/comp1` (verifies Dir: cloneParent fix)
	Pull(manifestPath, workDir, false, false, false, false)
	clonedFile := filepath.Join(workDir, "components/comp1/hub-component.yaml")
	assert.FileExists(t, clonedFile)

	// 2. Make local dirty modification in clone and advance origin, then PullManifest with reset=true
	require.NoError(t, os.WriteFile(clonedFile, []byte("dirty local edit\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(originDir, "newfile.txt"), []byte("from-origin-v2\n"), 0644))
	runGit(t, originDir, "add", ".")
	runGit(t, originDir, "commit", "-m", "v2")

	Pull(manifestPath, workDir, true, false, false, false)
	assert.FileExists(t, filepath.Join(workDir, "components/comp1/newfile.txt"))
	restoredBytes, err := os.ReadFile(clonedFile)
	require.NoError(t, err)
	assert.Contains(t, string(restoredBytes), "meta:")

}
