// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var versionOutputTemplates = map[string]string{
	"aws":    "aws-cli/%s Python/3.11.6 Linux/6.5",
	"az":     "{\n  \"azure-cli\": \"%s\"\n}",
	"gcloud": "Google Cloud SDK %s\nbq 2.0.98",
	"gsutil": "gsutil version: %s",
	"vault":  "Vault v%s (abcdef)",
	"kubectl": `{
  "clientVersion": {
    "gitVersion": "v%s"
  }
}`,
	"helm":      `version.BuildInfo{Version:"v%s", GitCommit:"abc"}`,
	"terraform": "Terraform v%s\non linux_arm64",
}

func assertBinarySemver(t *testing.T, binary, equalVer, newerVer, olderVer, multiDigitMajorOrMinor string) {
	t.Helper()
	reqVer := binVersion[binary]
	require.NotNil(t, reqVer)

	tpl := versionOutputTemplates[binary]
	require.NoError(t, checkRequiresBinVersion(reqVer, []byte(fmt.Sprintf(tpl, equalVer))))
	require.NoError(t, checkRequiresBinVersion(reqVer, []byte(fmt.Sprintf(tpl, newerVer))))
	assert.Error(t, checkRequiresBinVersion(reqVer, []byte(fmt.Sprintf(tpl, olderVer))))
	require.NoError(t, checkRequiresBinVersion(reqVer, []byte(fmt.Sprintf(tpl, multiDigitMajorOrMinor))))
}

func TestCheckRequiresBinVersion(t *testing.T) {
	assertBinarySemver(t, "aws", "2.0.0", "2.15.0", "1.29.0", "10.1.0")
	assertBinarySemver(t, "az", "2.30.0", "2.55.0", "2.10.0", "10.1.0")
	assertBinarySemver(t, "gcloud", "246.0.0", "450.0.0", "199.0.0", "1010.0.0")
	assertBinarySemver(t, "gsutil", "4.38", "5.27", "4.9", "10.1")
	assertBinarySemver(t, "vault", "1.3.2", "1.15.0", "1.2.0", "1.10.0")
	assertBinarySemver(t, "kubectl", "1.18.15", "1.30.2", "1.17.0", "1.100.0")
	assertBinarySemver(t, "helm", "3.5.1", "3.14.2", "3.4.0", "3.10.2")
	assertBinarySemver(t, "terraform", "0.14.0", "1.7.0", "0.12.29", "10.0.0")

	// Also verify legacy kubectl text output format still parses
	legacyKubectl := []byte(`Client Version: version.Info{Major:"1", Minor:"24", GitVersion:"v1.24.3"}`)
	require.NoError(t, checkRequiresBinVersion(binVersion["kubectl"], legacyKubectl))
}

func TestSelectUpstreamProvider(t *testing.T) {
	order := []string{"vpc", "eks-primary", "app", "eks-secondary"}
	providers := []string{"eks-primary", "eks-secondary"}
	assert.Equal(t, "eks-primary", selectUpstreamProvider(providers, order, "app"))
}
