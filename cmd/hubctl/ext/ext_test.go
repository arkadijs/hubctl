// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package ext

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtensionPathPrefersHubctlPrefixWithHubFallback(t *testing.T) {
	extDir := t.TempDir()
	t.Setenv("HUBCTL_EXTENSIONS", extDir)

	legacyScript := filepath.Join(extDir, "hub-show")
	require.NoError(t, os.WriteFile(legacyScript, []byte("#!/bin/sh\n"), 0755))

	gotPath, gotArgs, err := ExtensionPath([]string{"show", "app"}, []string{"--json"})
	require.NoError(t, err)
	assert.Equal(t, legacyScript, gotPath)
	assert.Equal(t, []string{"app", "--json"}, gotArgs)

	// Now install hubctl-show alongside hub-show; hubctl-show must take precedence
	newScript := filepath.Join(extDir, "hubctl-show")
	require.NoError(t, os.WriteFile(newScript, []byte("#!/bin/sh\n"), 0755))

	gotPath, gotArgs, err = ExtensionPath([]string{"show", "app"}, []string{"--json"})
	require.NoError(t, err)
	assert.Equal(t, newScript, gotPath)
	assert.Equal(t, []string{"app", "--json"}, gotArgs)
}

func TestRunExtensionExportsHubctlEnvAndKeepsArgs(t *testing.T) {
	extDir := t.TempDir()
	t.Setenv("HUBCTL_EXTENSIONS", extDir)
	t.Setenv("HUBCTL", "")
	t.Setenv("HUB", "")
	script := "#!/bin/sh\necho \"HUBCTL=$HUBCTL HUB=$HUB ARGS=$*\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(extDir, "hubctl-envprobe"), []byte(script), 0755))

	r, w, err := os.Pipe()
	require.NoError(t, err)
	orig := os.Stdout
	os.Stdout = w
	code, runErr := runExtension([]string{"envprobe", "sub"}, []string{"--x"})
	os.Stdout = orig
	w.Close()
	out, _ := io.ReadAll(r)

	require.NoError(t, runErr)
	assert.Equal(t, 0, code)
	bin, _ := os.Executable()
	assert.Contains(t, string(out), "HUBCTL="+bin)
	assert.Contains(t, string(out), "HUB="+bin)
	assert.Contains(t, string(out), "ARGS=sub --x")
}

func TestExtensionEnvDoesNotOverride(t *testing.T) {
	env := extensionEnv([]string{"HUBCTL=/custom/hubctl"}, "/nonexistent/hubctl-x")
	n := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, "HUBCTL=") {
			assert.Equal(t, "HUBCTL=/custom/hubctl", kv)
			n++
		}
	}
	assert.Equal(t, 1, n)
}

func TestExtensionPathDoesNotClobberCallerArgs(t *testing.T) {
	extDir := t.TempDir()
	t.Setenv("HUBCTL_EXTENSIONS", extDir)
	require.NoError(t, os.WriteFile(filepath.Join(extDir, "hubctl-a"), []byte("#!/bin/sh\n"), 0755))
	backing := []string{"a", "b", "c", "d", "e"}
	what, args := backing[:2], backing[2:]
	_, got, err := ExtensionPath(what, args)
	require.NoError(t, err)
	assert.Equal(t, []string{"b", "c", "d", "e"}, got)
	assert.Equal(t, []string{"a", "b", "c", "d", "e"}, backing)
}
