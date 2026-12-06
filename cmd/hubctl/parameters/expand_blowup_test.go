// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package parameters

import (
	"strings"
	"testing"
	"time"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
)

// A self-referencing parameter repeated k times in one value branches k-fold at every
// level of expansion; depth is bounded (maxExpansionDepth) but work must stay bounded too.
func TestExpandSelfReferenceDoesNotBlowUp(t *testing.T) {
	kv := map[string]interface{}{"loop": strings.Repeat("${loop}", 4)}
	p := manifest.Parameter{Name: "p", Value: strings.Repeat("${loop}", 4)}

	done := make(chan []error, 1)
	go func() { done <- ExpandParameter(&p, nil, kv) }()
	select {
	case errs := <-done:
		if len(errs) == 0 {
			t.Fatal("loop must be reported as an error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("self-referencing expansion did not finish in 5s (exponential blow-up)")
	}
}
