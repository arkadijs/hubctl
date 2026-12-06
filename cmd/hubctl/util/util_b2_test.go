// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package util

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestWrapNeverSplitsRunes(t *testing.T) {
	// "я" is 2 bytes, "世" is 3 bytes, "😀" is 4 bytes: try every alignment around the 100 byte cut.
	for _, r := range []string{"я", "世", "😀"} {
		for pad := 0; pad < 6; pad++ {
			in := strings.Repeat("a", pad) + strings.Repeat(r, 80)
			out := Wrap(in)
			if !utf8.ValidString(out) {
				t.Fatalf("Wrap(%q x80, pad %d) produced invalid UTF-8: %q", r, pad, out)
			}
			if !strings.HasSuffix(out, "...") {
				t.Fatalf("Wrap() = %q, want truncation marker", out)
			}
			if len(out) > 103 {
				t.Fatalf("Wrap() length %d > 103", len(out))
			}
		}
	}
}

func TestWrapShortAndNewlines(t *testing.T) {
	if got := Wrap("a\nb"); got != `a\nb` {
		t.Errorf("Wrap() = %q", got)
	}
	short := strings.Repeat("x", 102)
	if got := Wrap(short); got != short {
		t.Errorf("Wrap() must keep 102 bytes intact, got %q", got)
	}
	if got := Wrap(strings.Repeat("x", 103)); got != strings.Repeat("x", 100)+"..." {
		t.Errorf("Wrap() = %q", got)
	}
}

func TestIntersectKeepsSecondListOrder(t *testing.T) {
	got := Intersect([]string{"a", "b", "c"}, []string{"c", "z", "a", "c"})
	if strings.Join(got, ",") != "c,a,c" {
		t.Errorf("Intersect() = %v", got)
	}
}
