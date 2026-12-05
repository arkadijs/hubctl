// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupARMExtensionDir(t *testing.T) {
	t.Helper()
	extensions := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(extensions, "hub-component-arm"), []byte("#!/bin/sh\n"), 0755))
	t.Setenv("HUB_EXTENSIONS", extensions)
}

func TestProbeARM(t *testing.T) {
	setupARMExtensionDir(t)

	requiresFoo := manifest.Manifest{Requires: []string{"foo"}}
	found, err := probeImplementation("./foo", "deploy", &requiresFoo)
	assert.Error(t, err)
	assert.False(t, found)

	requiresARM := manifest.Manifest{Requires: []string{"arm"}}
	found, err = probeImplementation("./foo", "deploy", &requiresARM)
	require.NoError(t, err)
	assert.True(t, found)
}

func TestFindARMImplementation(t *testing.T) {
	setupARMExtensionDir(t)

	requiresARM := manifest.Manifest{Requires: []string{"arm"}}
	extension, err := findImplementation("./foo", "deploy", &requiresARM)
	require.NoError(t, err)
	require.NotNil(t, extension)
	assert.Contains(t, extension.Path, "hub-component-arm")
	assert.FileExists(t, extension.Path)
}
