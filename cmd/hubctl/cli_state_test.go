// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readMaybeGzip(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		require.NoError(t, err)
		defer gr.Close()
		plain, err := io.ReadAll(gr)
		require.NoError(t, err)
		return string(plain)
	}
	return string(raw)
}

func TestCLIStateConvertUnsetAndElaborate(t *testing.T) {
	workDir := t.TempDir()

	manifestYAML := `version: 1
kind: stack
meta:
  name: cli-e2e-test
components:
  - name: app
    source:
      dir: components/app
parameters:
  - name: env
    value: prod
`
	compDir := filepath.Join(workDir, "components", "app")
	require.NoError(t, os.MkdirAll(compDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(compDir, "hub-component.yaml"), []byte(`version: 1
kind: component
parameters:
  - name: env
`), 0o644))
	manifestPath := filepath.Join(workDir, "hub.yaml")
	require.NoError(t, os.WriteFile(manifestPath, []byte(manifestYAML), 0o644))

	v1StateYAML := `version: 1
kind: state
meta:
  name: cli-e2e-test
lifecycle:
  order:
    - app
stackParameters:
  - name: env
    value: prod
  - name: obsolete.param
    value: stale-value
components:
  app:
    meta:
      name: app
    status: success
    parameters:
      - name: env
        value: prod
    outputs:
      - name: endpoint
        value: https://app.example.com
`
	statePath := filepath.Join(workDir, "hub.state")
	require.NoError(t, os.WriteFile(statePath, []byte(v1StateYAML), 0o644))

	// 1. Convert v1 -> v2
	_, stderr, err := runHubctl(t, workDir, nil, "state", "convert", statePath, "-o", statePath)
	require.NoError(t, err, "state convert failed: %s", stderr)
	assert.Contains(t, readMaybeGzip(t, statePath), "version: 2")

	// 2. Unset obsolete parameter
	_, stderr, err = runHubctl(t, workDir, nil, "state", "param", "unset", "obsolete.param", statePath)
	require.NoError(t, err, "state param unset failed: %s", stderr)
	assert.NotContains(t, readMaybeGzip(t, statePath), "obsolete.param")

	// 3. Elaborate manifest with updated state
	elabPath := filepath.Join(workDir, "hub.yaml.elaborate")
	_, stderr, err = runHubctl(t, workDir, nil, "elaborate", manifestPath, "-s", statePath, "-o", elabPath)
	require.NoError(t, err, "elaborate failed: %s", stderr)

	elabText := readMaybeGzip(t, elabPath)
	assert.Contains(t, elabText, "env")
	assert.NotContains(t, elabText, "obsolete.param")
}
