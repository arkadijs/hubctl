// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package parameters

import (
	"testing"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
)

// FuzzExpandParameter checks that arbitrary `${...}` / `#{...}` values never panic or hang
// (self references and loops are bounded by maxExpansionDepth).
func FuzzExpandParameter(f *testing.F) {
	for _, seed := range []string{
		"",
		"plain",
		"${a}",
		"${a}-${b}",
		"${missing}",
		"${loop}",
		"${comp:x}",
		"${a|comp}",
		"#{1+1}",
		"#{a}",
		"${",
		"${}",
		"}${a",
		"${${a}}",
		"$${a}",
	} {
		f.Add(seed)
	}
	kv := map[string]interface{}{
		"a":      "1",
		"b":      "two",
		"loop":   "${loop}",
		"x":      nil,
		"comp:x": "qualified",
	}
	f.Fuzz(func(t *testing.T, value string) {
		p := manifest.Parameter{Name: "p", Value: value}
		_ = ExpandParameter(&p, []string{"dep"}, kv)
	})
}
