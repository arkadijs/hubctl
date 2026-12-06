// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package git

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
)

func TestEmptyDirVariants(t *testing.T) {
	base := t.TempDir()

	clone, err := emptyDir(filepath.Join(base, "missing"), true)
	require.NoError(t, err)
	assert.True(t, clone)

	empty := filepath.Join(base, "empty")
	require.NoError(t, os.Mkdir(empty, 0755))
	clone, err = emptyDir(empty, true)
	require.NoError(t, err)
	assert.True(t, clone)

	repo := filepath.Join(base, "repo")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git"), 0755))
	clone, err = emptyDir(repo, true)
	require.NoError(t, err)
	assert.False(t, clone)

	full := filepath.Join(base, "full")
	require.NoError(t, os.Mkdir(full, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(full, "f"), nil, 0644))
	_, err = emptyDir(full, true)
	assert.Error(t, err, "non-empty dir needs --force")
}

// regression: with --force a regular file in the way is removed and the target is then cloned into
// (used to fail trying to open the just-removed path).
func TestEmptyDirForceReplacesFile(t *testing.T) {
	config.Force = true
	defer func() { config.Force = false }()
	f := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.WriteFile(f, []byte("x"), 0644))
	clone, err := emptyDir(f, true)
	require.NoError(t, err)
	assert.True(t, clone)
	assert.NoFileExists(t, f)

	config.Force = false
	require.NoError(t, os.WriteFile(f, []byte("x"), 0644))
	_, err = emptyDir(f, true)
	assert.Error(t, err)
}

func TestDirInRepoListAndFindLocalClone(t *testing.T) {
	repos := []LocalGitRepo{{Remote: "git@h:r.git", Ref: "main", AbsDir: "/a"}}
	assert.True(t, dirInRepoList("/a", repos))
	assert.False(t, dirInRepoList("/b", repos))
	assert.Equal(t, "/a", findLocalClone(repos, "git@h:r.git", "main"))
	assert.Equal(t, "git@h:r.git", findLocalClone(repos, "git@h:r.git", "dev"))
}
