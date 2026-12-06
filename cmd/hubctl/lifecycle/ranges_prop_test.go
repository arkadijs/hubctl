// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"fmt"
	"math/rand"
	"reflect"
	"testing"
)

func TestExpandComponentRangeSpecsTable(t *testing.T) {
	order := []string{"a", "b", "c", "d", "e"}
	tests := []struct {
		name    string
		specs   []string
		reverse bool
		want    []string
		wantErr bool
	}{
		{"none", nil, false, nil, false},
		{"single", []string{"c"}, false, []string{"c"}, false},
		{"list keeps spec order", []string{"d", "a"}, false, []string{"d", "a"}, false},
		{"range", []string{"b...d"}, false, []string{"b", "c", "d"}, false},
		{"two dots", []string{"b..c"}, false, []string{"b", "c"}, false},
		{"open start", []string{"...c"}, false, []string{"a", "b", "c"}, false},
		{"open end", []string{"c..."}, false, []string{"c", "d", "e"}, false},
		{"overlap is a union without duplicates", []string{"a...c", "b...d"}, false, []string{"a", "b", "c", "d"}, false},
		{"single inside range", []string{"b...d", "c"}, false, []string{"b", "c", "d"}, false},
		{"reverse rejected", []string{"d...b"}, false, nil, true},
		{"reverse allowed (undeploy)", []string{"d...b"}, true, []string{"b", "c", "d"}, false},
		{"unknown", []string{"zz"}, false, nil, true},
		{"unknown in range", []string{"a...zz"}, false, nil, true},
		{"empty range", []string{"..."}, false, nil, true},
		{"blank specs skipped", []string{" ", "a"}, false, []string{"a"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ExpandComponentRangeSpecs(tt.specs, order, tt.reverse)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// Randomized properties: result is duplicate-free, a subset of order, and equals the set union of
// the individually expanded specs; an `x...y` range equals the order slice [x..y].
func TestExpandComponentRangeSpecsProperties(t *testing.T) {
	r := rand.New(rand.NewSource(99))
	for iter := 0; iter < 300; iter++ {
		n := 1 + r.Intn(10)
		order := make([]string, n)
		for i := range order {
			order[i] = fmt.Sprintf("n%d", i)
		}
		var specs []string
		want := map[string]bool{}
		for k := 0; k < 1+r.Intn(4); k++ {
			i, j := r.Intn(n), r.Intn(n)
			if i > j {
				i, j = j, i
			}
			switch r.Intn(4) {
			case 0:
				specs = append(specs, order[i])
				want[order[i]] = true
			case 1:
				specs = append(specs, order[i]+"..."+order[j])
				for x := i; x <= j; x++ {
					want[order[x]] = true
				}
			case 2:
				specs = append(specs, "..."+order[j])
				for x := 0; x <= j; x++ {
					want[order[x]] = true
				}
			default:
				specs = append(specs, order[i]+"...")
				for x := i; x < n; x++ {
					want[order[x]] = true
				}
			}
		}
		got, err := ExpandComponentRangeSpecs(specs, order, false)
		if err != nil {
			t.Fatalf("iteration %d: specs %v on %v: %v", iter, specs, order, err)
		}
		seen := map[string]bool{}
		for _, name := range got {
			if seen[name] {
				t.Fatalf("iteration %d: duplicate %s in %v", iter, name, got)
			}
			seen[name] = true
		}
		if !reflect.DeepEqual(seen, want) {
			t.Fatalf("iteration %d: specs %v on %v: got %v, want set %v", iter, specs, order, got, want)
		}
	}
}
