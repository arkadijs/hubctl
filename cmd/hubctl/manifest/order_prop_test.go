// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package manifest

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// randomDAG builds n components c0..c{n-1}; ci may depend only on cj with j < i (so it is acyclic),
// then shuffles the declaration order so dependencies may be declared after dependents.
func randomDAG(r *rand.Rand, n int) *Manifest {
	refs := make([]ComponentRef, n)
	for i := range refs {
		refs[i].Name = fmt.Sprintf("c%d", i)
		for j := 0; j < i; j++ {
			if r.Intn(4) == 0 {
				refs[i].Depends = append(refs[i].Depends, fmt.Sprintf("c%d", j))
			}
		}
	}
	r.Shuffle(len(refs), func(i, j int) { refs[i], refs[j] = refs[j], refs[i] })
	return &Manifest{Components: refs}
}

func TestGenerateLifecycleOrderRandomDAGs(t *testing.T) {
	r := rand.New(rand.NewSource(20261206))
	for iter := 0; iter < 300; iter++ {
		m := randomDAG(r, 1+r.Intn(12))
		order, err := GenerateLifecycleOrder(m)
		if err != nil {
			t.Fatalf("iteration %d: acyclic graph rejected: %v", iter, err)
		}
		// each component exactly once
		if len(order) != len(m.Components) {
			t.Fatalf("iteration %d: order %v does not cover %d components", iter, order, len(m.Components))
		}
		pos := map[string]int{}
		for i, name := range order {
			if _, dup := pos[name]; dup {
				t.Fatalf("iteration %d: %s appears twice in %v", iter, name, order)
			}
			pos[name] = i
		}
		// topological validity: every dependency precedes its dependent
		for _, ref := range m.Components {
			p, ok := pos[ref.Name]
			if !ok {
				t.Fatalf("iteration %d: %s missing from %v", iter, ref.Name, order)
			}
			for _, dep := range ref.Depends {
				if pos[dep] >= p {
					t.Fatalf("iteration %d: dependency %s after %s in %v", iter, dep, ref.Name, order)
				}
			}
		}
		// determinism
		for k := 0; k < 3; k++ {
			again, err := GenerateLifecycleOrder(m)
			if err != nil || !reflect.DeepEqual(order, again) {
				t.Fatalf("iteration %d: non-deterministic order %v vs %v (%v)", iter, order, again, err)
			}
		}
	}
}

func TestGenerateLifecycleOrderDetectsRandomCycles(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for iter := 0; iter < 200; iter++ {
		n := 2 + r.Intn(8)
		m := randomDAG(r, n)
		// pick a dependency edge chain and close it into a cycle: make c0 depend on a descendant chain
		// by adding a back edge from the lowest component to the highest which (transitively) depends on it.
		// Construct explicitly: c0 -> c(n-1) -> ... -> c0 via a ring over a random subset.
		k := 2 + r.Intn(n-1)
		ring := r.Perm(n)[:k]
		byName := map[string]*ComponentRef{}
		for i := range m.Components {
			byName[m.Components[i].Name] = &m.Components[i]
		}
		for i, idx := range ring {
			next := ring[(i+1)%k]
			from := byName[fmt.Sprintf("c%d", idx)]
			from.Depends = append(from.Depends, fmt.Sprintf("c%d", next))
		}
		_, err := GenerateLifecycleOrder(m)
		if err == nil {
			t.Fatalf("iteration %d: ring %v not detected as cycle", iter, ring)
		}
		if !strings.Contains(err.Error(), "cycle") {
			t.Fatalf("iteration %d: unexpected error %v", iter, err)
		}
	}
}

func TestGenerateLifecycleOrderSelfDependency(t *testing.T) {
	m := &Manifest{Components: []ComponentRef{{Name: "a", Depends: []string{"a"}}}}
	if _, err := GenerateLifecycleOrder(m); err == nil {
		t.Fatal("self dependency must be a cycle")
	}
}
