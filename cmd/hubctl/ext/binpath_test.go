// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package ext

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An extension can run helpers shipped in <extdir>/bin without setting up PATH itself.
func TestExtensionRunsHelperFromExtensionBinDir(t *testing.T) {
	extDir := t.TempDir()
	t.Setenv("HUBCTL_EXTENSIONS", extDir)
	t.Setenv("HUB_EXTENSIONS", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "/usr/bin:/bin")

	require.NoError(t, os.Mkdir(filepath.Join(extDir, "bin"), 0o755))
	marker := filepath.Join(t.TempDir(), "marker")
	require.NoError(t, os.WriteFile(filepath.Join(extDir, "bin", "hubdir"), []byte("#!/bin/sh\necho helper-ok\n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(extDir, "hubctl-ls"),
		[]byte("#!/bin/sh\nhubdir > '"+marker+"'\n"), 0o755))

	code, err := runExtension([]string{"ls"}, nil)
	require.NoError(t, err)
	assert.Equal(t, 0, code, "helper from bin/ must be found")
	out, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Equal(t, "helper-ok\n", string(out))
}

func TestWithExtensionBinPathNoDuplicates(t *testing.T) {
	extDir := t.TempDir()
	t.Setenv("HUBCTL_EXTENSIONS", extDir)
	t.Setenv("HUB_EXTENSIONS", "")
	t.Setenv("HOME", t.TempDir())
	bin := filepath.Join(extDir, "bin")
	require.NoError(t, os.Mkdir(bin, 0o755))
	script := filepath.Join(extDir, "hubctl-x")

	env := withExtensionBinPath([]string{"A=1", "PATH=/usr/bin"}, script)
	assert.Equal(t, []string{"A=1", "PATH=" + bin + ":/usr/bin"}, env)

	// already present: unchanged, and a second pass adds nothing
	again := withExtensionBinPath(append([]string(nil), env...), script)
	assert.Equal(t, env, again)
	assert.Equal(t, 1, strings.Count(strings.Join(again, "\n"), bin))

	// no PATH at all
	env = withExtensionBinPath([]string{"A=1"}, script)
	assert.Equal(t, []string{"A=1", "PATH=" + bin}, env)

	// no bin dirs: untouched
	empty := t.TempDir()
	t.Setenv("HUBCTL_EXTENSIONS", empty)
	assert.Equal(t, []string{"PATH=/usr/bin"}, withExtensionBinPath([]string{"PATH=/usr/bin"}, filepath.Join(empty, "hubctl-x")))
}
