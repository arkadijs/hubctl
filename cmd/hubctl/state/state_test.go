// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package state

import (
	"testing"
	"time"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveComponentOutputs_LifecycleRequiresAndDependsPriority(t *testing.T) {
	st := &StateManifest{
		Version:   CurrentStateVersion,
		Lifecycle: Lifecycle{Order: []string{"vpc", "postgres", "mysql", "redis", "app"}},
		Provides: map[string][]string{
			"db-postgres": {"postgres"},
			"db-mysql":    {"mysql"},
		},
		Components: map[string]*StateStep{
			"vpc": {
				Status: "deployed",
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "vpc", Name: "net.id", Value: "vpc-123"},
				},
			},
			"postgres": {
				Status: "deployed",
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "postgres", Name: "db.host", Value: "pg.internal"},
					{Component: "postgres", Name: "db.port", Value: "5432"},
				},
			},
			"mysql": {
				Status: "deployed",
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "mysql", Name: "db.host", Value: "mysql.internal"},
					{Component: "mysql", Name: "db.port", Value: "3306"},
				},
			},
			"redis": {
				Status: "undeployed",
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "redis", Name: "db.host", Value: "undeployed-redis"},
				},
			},
			"app": {
				Status: "deployed",
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "app", Name: "app.url", Value: "https://app.internal"},
				},
			},
		},
	}

	// 1. Without requires or depends: later active upstream component (`mysql`) wins over `postgres`;
	// `redis` is ignored because it is `undeployed`; `app` is excluded during deploy (isDeploy=true).
	replayedPlain := ResolveComponentOutputs(st, st.Lifecycle.Order, "app", nil, nil, true, nil, nil)
	kvPlain := parameters.OutputsKVFromList(replayedPlain)
	assert.Equal(t, "mysql.internal", kvPlain["db.host"])
	assert.Nil(t, kvPlain["app.url"], "target component own outputs must not leak into its own deploy inputs")

	// 2. With `requires: [db-postgres]`: `postgres` wins over later unrelated `mysql`!
	replayedReq := ResolveComponentOutputs(st, st.Lifecycle.Order, "app", []string{"db-postgres"}, nil, true, nil, nil)
	kvReq := parameters.OutputsKVFromList(replayedReq)
	assert.Equal(t, "pg.internal", kvReq["db.host"])
	assert.Equal(t, "5432", kvReq["db.port"])
	assert.Equal(t, "mysql.internal", kvReq["mysql:db.host"], "qualified mysql:db.host remains accessible")

	// 3. Explicit `depends: [mysql]` overrides even `requires: [db-postgres]`
	replayedDep := ResolveComponentOutputs(st, st.Lifecycle.Order, "app", []string{"db-postgres"}, []string{"mysql"}, true, nil, nil)
	kvDep := parameters.OutputsKVFromList(replayedDep)
	assert.Equal(t, "mysql.internal", kvDep["db.host"])
}

func TestConvertV1ToV2_ExactAndFuzzyOutputPruning(t *testing.T) {
	t1 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC) // vpc redeployed later!

	v1 := &StateManifest{
		Version:   StateVersionV1,
		Kind:      "state",
		Timestamp: t1,
		Lifecycle: Lifecycle{Order: []string{"vpc", "eks", "old-cache", "app"}},
		Provides: map[string][]string{
			"kubernetes": {"eks"},
		},
		Components: map[string]*StateStep{
			"vpc": {
				Timestamp: t2,
				Status:    "deployed",
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "vpc", Name: "vpc.id", Value: "vpc-v2-fresh"},
				},
			},
			"eks": {
				Timestamp: t1,
				Status:    "deployed",
				RawOutputs: []parameters.RawOutput{
					{Name: "cluster_endpoint", Value: "https://k8s.example.com"},
				},
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "vpc", Name: "vpc.id", Value: "vpc-v1-stale"},
					// Unattributed legacy output: should be fuzzy-matched to `eks`
					{Component: "", Name: "kubernetes.api.endpoint", Value: "https://k8s.example.com"},
				},
			},
			"old-cache": {
				Timestamp: t1,
				Status:    "undeployed",
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "old-cache", Name: "redis.host", Value: "dead-redis"},
				},
			},
			"app": {
				Timestamp: t1,
				Status:    "deployed",
				CapturedOutputs: []parameters.CapturedOutput{
					{Component: "vpc", Name: "vpc.id", Value: "vpc-v1-stale"},
					{Component: "deleted-comp", Name: "ghost.out", Value: "should-be-pruned"},
					{Component: "old-cache", Name: "redis.host", Value: "dead-redis"},
					{Component: "app", Name: "app.url", Value: "https://app.example.com"},
					{Component: "app", Name: "app.removedInV2Manifest", Value: "obsolete"},
					{Component: "", Name: "totally.unknown.zombie", Value: "orphan"},
				},
			},
		},
	}

	stackManifest := &manifest.Manifest{
		Lifecycle: manifest.Lifecycle{Order: []string{"vpc", "eks", "old-cache", "app"}},
		Components: []manifest.ComponentRef{
			{Name: "vpc"},
			{Name: "eks"},
			{Name: "old-cache"},
			{Name: "app"},
		},
		Outputs: []manifest.Output{
			{Name: "vpcId", Value: "${vpc:vpc.id}"},
			{Name: "k8sEndpoint", Value: "${eks:kubernetes.api.endpoint}"},
		},
	}
	componentManifests := []manifest.Manifest{
		{Meta: manifest.Metadata{Name: "vpc"}, Outputs: []manifest.Output{{Name: "vpc.id"}}},
		{Meta: manifest.Metadata{Name: "eks"}, Provides: []string{"kubernetes"}, Outputs: []manifest.Output{{Name: "kubernetes.api.endpoint", FromTfVar: "cluster_endpoint"}}},
		{Meta: manifest.Metadata{Name: "old-cache"}, Outputs: []manifest.Output{{Name: "redis.host"}}},
		{Meta: manifest.Metadata{Name: "app"}, Outputs: []manifest.Output{{Name: "app.url"}}},
	}

	v2, report, err := ConvertV1ToV2(v1, stackManifest, componentManifests, MigrateOptions{})
	require.NoError(t, err)
	assert.Equal(t, CurrentStateVersion, v2.Version)
	assert.Nil(t, v2.CapturedOutputs)

	// vpc has only its fresh output
	require.Len(t, v2.Components["vpc"].CapturedOutputs, 1)
	assert.Equal(t, "vpc-v2-fresh", v2.Components["vpc"].CapturedOutputs[0].Value)

	// eks received the fuzzy-attributed kubernetes.api.endpoint and NO vpc copy
	require.Len(t, v2.Components["eks"].CapturedOutputs, 1)
	assert.Equal(t, "kubernetes.api.endpoint", v2.Components["eks"].CapturedOutputs[0].Name)
	assert.Equal(t, "eks", v2.Components["eks"].CapturedOutputs[0].Component)

	// undeployed component has 0 outputs
	assert.Empty(t, v2.Components["old-cache"].CapturedOutputs)

	// app has ONLY app.url (vpc copy, deleted-comp, old-cache, removedInV2Manifest, and zombie were pruned!)
	require.Len(t, v2.Components["app"].CapturedOutputs, 1)
	assert.Equal(t, "app.url", v2.Components["app"].CapturedOutputs[0].Name)

	// StackOutputs recomputed with fresh vpc-v2-fresh!
	stackOutMap := make(map[string]interface{})
	for _, so := range v2.StackOutputs {
		stackOutMap[so.Name] = so.Value
	}
	assert.Equal(t, "vpc-v2-fresh", stackOutMap["vpcId"])
	assert.Equal(t, "https://k8s.example.com", stackOutMap["k8sEndpoint"])
	assert.NotEmpty(t, report.PrunedOutputs)
	assert.NotEmpty(t, report.FuzzyAttributions)
}
