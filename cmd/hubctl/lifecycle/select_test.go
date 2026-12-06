// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var selOrder = []string{"a", "b", "c", "d", "e"}

func TestSelectComponents(t *testing.T) {
	cases := []struct {
		name          string
		comps         []string
		offset, limit string
		guessed       bool
		want          []string
		errContains   string
	}{
		{name: "nothing selects all", want: selOrder},
		{name: "only -c", comps: []string{"d", "b"}, want: []string{"b", "d"}},
		{name: "offset..end", offset: "c", want: []string{"c", "d", "e"}},
		{name: "start..limit", limit: "b", want: []string{"a", "b"}},
		{name: "offset and limit", offset: "b", limit: "c", want: []string{"b", "c"}},
		{name: "single point window", offset: "c", limit: "c", want: []string{"c"}},
		{name: "union outside window", comps: []string{"a", "e"}, offset: "b", limit: "d", want: []string{"a", "b", "c", "d", "e"}},
		{name: "union with open end window", comps: []string{"a"}, offset: "c", want: []string{"a", "c", "d", "e"}},
		{name: "union with open start window", comps: []string{"e"}, limit: "b", want: []string{"a", "b", "e"}},
		{name: "-c inside window", comps: []string{"c"}, offset: "b", limit: "d",
			errContains: "component `c` given with -c is already inside the -o/-l range `b`..`d`; -c adds components outside the range - drop -c or narrow the range"},
		{name: "-c at window edge", comps: []string{"b"}, offset: "b", limit: "d", errContains: "`b`"},
		{name: "-c inside open end window", comps: []string{"e"}, offset: "c", errContains: "range `c`..`e`"},
		{name: "-c inside open start window", comps: []string{"a"}, limit: "c", errContains: "range `a`..`c`"},
		{name: "several inside", comps: []string{"b", "c"}, offset: "a", limit: "d", errContains: "components `b`, `c` given with -c are already inside"},
		{name: "limit before offset", offset: "d", limit: "b", errContains: "is before specified --offset"},
		{name: "guessed offset past limit: empty window", offset: "d", limit: "b", guessed: true, want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sel, err := SelectComponents(selOrder, tc.comps, tc.offset, tc.limit, tc.guessed)
			if tc.errContains != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errContains)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, sel.Names())
		})
	}
}

// Property: for random order / -c / window, the result is the duplicate-free union in operation
// order, and an error is returned exactly when a -c component lies inside the window.
func TestSelectComponentsProperties(t *testing.T) {
	rnd := rand.New(rand.NewSource(42))
	for iter := 0; iter < 2000; iter++ {
		n := 1 + rnd.Intn(8)
		order := make([]string, n)
		for i := range order {
			order[i] = fmt.Sprintf("c%d", i)
		}
		var comps []string
		for _, i := range rnd.Perm(n)[:rnd.Intn(n+1)] {
			comps = append(comps, order[i])
		}
		offset, limit := "", ""
		lo, hi := 0, n-1
		hasWindow := false
		if rnd.Intn(2) == 0 {
			lo = rnd.Intn(n)
			offset, hasWindow = order[lo], true
		}
		if rnd.Intn(2) == 0 {
			hi = rnd.Intn(n)
			limit, hasWindow = order[hi], true
		}
		sel, err := SelectComponents(order, comps, offset, limit, false)
		if offset != "" && limit != "" && hi < lo {
			require.Error(t, err)
			continue
		}
		inWin := func(i int) bool { return hasWindow && i >= lo && i <= hi }
		overlap := false
		for _, c := range comps {
			for i, o := range order {
				if o == c && inWin(i) {
					overlap = true
				}
			}
		}
		if overlap {
			require.Error(t, err, "order=%v comps=%v %s..%s", order, comps, offset, limit)
			continue
		}
		require.NoError(t, err, "order=%v comps=%v %s..%s", order, comps, offset, limit)
		var want []string
		for i, o := range order {
			inC := false
			for _, c := range comps {
				inC = inC || c == o
			}
			if (!hasWindow && len(comps) == 0) || inC || inWin(i) {
				want = append(want, o)
			}
		}
		assert.Equal(t, want, sel.Names())
	}
}
