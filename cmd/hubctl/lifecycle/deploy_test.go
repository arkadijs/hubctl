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

func TestHooksFilterByTrigger(t *testing.T) {
	hooks := []manifest.Hook{
		{File: "/etc/hook1", Triggers: []string{"pre-*"}},
		{File: "/etc/hook2", Triggers: []string{"pre-undeploy", "*-deploy"}},
		{File: "/etc/hook3", Triggers: []string{"post-deploy"}},
	}
	res := findHooksByTrigger("pre-deploy", hooks)
	assert.Len(t, res, 2)

	hooks = []manifest.Hook{
		{File: "/etc/hook1", Triggers: []string{"*"}},
		{File: "/etc/hook2", Triggers: []string{"pre-undeploy", "*-deploy"}},
		{File: "/etc/hook3", Triggers: []string{"post-deploy"}},
	}
	res = findHooksByTrigger("pre-backup", hooks)
	require.Len(t, res, 1)
	assert.Equal(t, "/etc/hook1", res[0].File)
}

func TestFindScript(t *testing.T) {
	temp := t.TempDir()
	result, err := findScript(filepath.Join(temp, "foo"), temp)
	assert.Empty(t, result)
	assert.Error(t, err)

	helloWorld := []byte("#!/bin/sh -e\necho 'Hello, World'\n")
	require.NoError(t, os.WriteFile(filepath.Join(temp, "bar"), helloWorld, 0755))

	result, err = findScript(filepath.Join(temp, "bar"), temp)
	require.NoError(t, err)
	assert.FileExists(t, result)

	result, err = findScript("bar", temp)
	require.NoError(t, err)
	assert.FileExists(t, result)

	require.NoError(t, os.WriteFile(filepath.Join(temp, "baz.sh"), helloWorld, 0755))
	result, err = findScript("baz", temp)
	require.NoError(t, err)
	assert.FileExists(t, result)
}

func TestExpandComponentRangeSpecs(t *testing.T) {
	order := []string{"vpc", "rds", "redis", "eks", "ingress", "app"}

	got, err := ExpandComponentRangeSpecs([]string{"rds...eks"}, order, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"rds", "redis", "eks"}, got)

	got, err = ExpandComponentRangeSpecs([]string{"...redis"}, order, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"vpc", "rds", "redis"}, got)

	got, err = ExpandComponentRangeSpecs([]string{"eks..."}, order, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"eks", "ingress", "app"}, got)

	got, err = ExpandComponentRangeSpecs([]string{"vpc", "eks..app"}, order, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"vpc", "eks", "ingress", "app"}, got)

	_, err = ExpandComponentRangeSpecs([]string{"app...vpc"}, order, false)
	assert.Error(t, err)

	// Undeploy allows reverse specification gracefully
	revOrder := []string{"app", "ingress", "eks", "redis", "rds", "vpc"}
	got, err = ExpandComponentRangeSpecs([]string{"rds...eks"}, revOrder, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"eks", "redis", "rds"}, got)
}
