// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package parameters

import (
	"testing"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeterministicExpandParametersOrdered(t *testing.T) {
	stackParams := LockedParameters{
		"env.name":           {Name: "env.name", Value: "prod"},
		"db.port|consumer":   {Name: "db.port", Component: "consumer", Value: "15432"},
		"same.kind.fallback": {Name: "same.kind.fallback", Value: "from-stack"},
	}

	// Ordered slice: pg comes first, pg-preferred (via requires:) comes after
	orderedOutputs := []CapturedOutput{
		{Component: "mysql", ComponentKind: "mysql", Name: "db.host", Value: "mysql.internal"},
		{Component: "mysql", ComponentKind: "mysql", Name: "db.port", Value: "3306"},
		{Component: "pg", ComponentKind: "postgres", Name: "db.host", Value: "pg.internal"},
		{Component: "pg", ComponentKind: "postgres", Name: "db.port", Value: "5432"},
		{Component: "peer-worker", ComponentKind: "worker", Name: "peer.secret", Value: "hidden-from-same-kind"},
	}

	compParams := []manifest.Parameter{
		{Name: "db.host"},
		{Name: "db.port"},
		{Name: "mysql.explicit", Value: "${mysql:db.host}"},
		{Name: "peer.explicit", Value: "${peer-worker:peer.secret}"},
		{Name: "peer.secret", Default: "own-default"},
		{Name: "computed.dsn", Value: "#{env.name + ':' + db.host}"},
		{Name: "optional.empty", Empty: "allow"},
	}

	// Run multiple times to guarantee zero map-order randomness
	for i := 0; i < 20; i++ {
		expanded, errs := ExpandParametersOrdered("consumer", "worker", nil, stackParams, orderedOutputs, compParams)
		require.Empty(t, errs)

		byName := make(map[string]interface{}, len(expanded))
		for _, p := range expanded {
			byName[p.Name] = p.Value
		}

		assert.Equal(t, "pg.internal", byName["db.host"])
		assert.Equal(t, "15432", byName["db.port"], "component-qualified stack parameter must win")
		assert.Equal(t, "mysql.internal", byName["mysql.explicit"], "explicit comp:output QName must resolve")
		assert.Equal(t, "hidden-from-same-kind", byName["peer.explicit"], "explicit QName works even for same component kind")
		assert.Equal(t, "own-default", byName["peer.secret"], "unqualified output of same component kind must stay hidden")
		assert.Equal(t, "prod:pg.internal", byName["computed.dsn"], "CEL expression must resolve variables deterministically")
		assert.Equal(t, "", byName["optional.empty"])
	}
}

func TestLoopDetectionInExpandParameter(t *testing.T) {
	kv := map[string]interface{}{
		"a": "${b}",
		"b": "${a}",
	}
	p := manifest.Parameter{Name: "a", Value: "${b}"}
	errs := ExpandParameter(&p, nil, kv)
	require.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Error(), "loop")
}
