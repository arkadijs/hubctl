// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package ext

import (
	"os"
	"path/filepath"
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
