// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package kube

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
)

func TestWriteFileIsOwnerOnly(t *testing.T) {
	f := filepath.Join(t.TempDir(), "client-key.pem")
	writeFile(f, "SECRET")
	info, err := os.Stat(f)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
	// overwrite keeps working and truncates
	writeFile(f, "S")
	b, _ := os.ReadFile(f)
	assert.Equal(t, "S", string(b))
}

func TestMayOutputPrefersComponentOutputThenParameter(t *testing.T) {
	outputs := parameters.CapturedOutputs{}
	o := parameters.CapturedOutput{Component: "k8s", Name: "kubernetes.api.endpoint", Value: "api.example"}
	outputs[o.QName()] = o
	params := parameters.LockedParameters{"kubernetes.api.endpoint": {Name: "kubernetes.api.endpoint", Value: "param.example"}}

	v, ok := mayOutput(params, outputs, "k8s", "kubernetes.api.endpoint")
	assert.True(t, ok)
	assert.Equal(t, "api.example", v)
	v, ok = mayOutput(params, outputs, "", "kubernetes.api.endpoint")
	assert.True(t, ok)
	assert.Equal(t, "param.example", v)
	_, ok = mayOutput(params, outputs, "k8s", "nope")
	assert.False(t, ok)
}
