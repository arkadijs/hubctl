// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"fmt"
	"strings"

	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

// Selection is the set of components a deploy / undeploy run applies to. It is built by
// SelectComponents from `-c` (components, ranges expanded), `-o` (offset) and `-l` (limit).
//
// Semantics:
//   - nothing given: every component is selected;
//   - only `-c`: the listed components;
//   - only `-o` and/or `-l`: the window of the operation order from offset (default: first)
//     to limit (default: last), both inclusive;
//   - `-c` together with `-o`/`-l`: the UNION of the window and the listed components. Because a
//     `-c` component inside the window would be a no-op, it is rejected as a probable mistake:
//     `-c` may only add components that lie OUTSIDE the window.
//
// The order is the operation order (reversed lifecycle order for undeploy).
type Selection struct {
	order     []string
	explicit  map[string]struct{}
	hasWindow bool
	lo, hi    int // window bounds (indexes into order), valid when hasWindow
	all       bool
}

// SelectComponents builds the Selection. `components` must already be expanded with
// ExpandComponentRangeSpecs. Names of `offset` and `limit` must exist in `order` when set
// (see manifest.CheckComponentsExist). A limit before the offset is an error unless the offset
// was guessed (`--guess` from state), in which case the window is simply empty.
//
// It returns an error when `limit` precedes `offset`, or when any `-c` component is already
// inside the `-o`/`-l` window.
func SelectComponents(order, components []string, offset, limit string, offsetGuessed bool) (*Selection, error) {
	s := &Selection{order: order, explicit: make(map[string]struct{}, len(components))}
	for _, name := range components {
		s.explicit[name] = struct{}{}
	}

	offsetIdx := util.Index(order, offset)
	limitIdx := util.Index(order, limit)
	if offset == "" {
		offsetIdx = -1
	}
	if limit == "" {
		limitIdx = -1
	}
	if offsetIdx >= 0 && limitIdx >= 0 && limitIdx < offsetIdx && !offsetGuessed {
		return nil, fmt.Errorf("Specified --limit %s (%d) is before specified --offset %s (%d) in component order",
			limit, limitIdx, offset, offsetIdx)
	}

	s.hasWindow = offsetIdx >= 0 || limitIdx >= 0
	if s.hasWindow {
		s.lo, s.hi = 0, len(order)-1
		if offsetIdx >= 0 {
			s.lo = offsetIdx
		}
		if limitIdx >= 0 {
			s.hi = limitIdx
		}
	}
	s.all = len(components) == 0 && !s.hasWindow

	if s.hasWindow && len(components) > 0 {
		var inside []string
		for _, name := range components {
			if i := util.Index(order, name); i >= 0 && s.inWindow(i) {
				inside = append(inside, name)
			}
		}
		if len(inside) > 0 {
			return nil, windowOverlapError(inside, order, s.lo, s.hi)
		}
	}
	return s, nil
}

func windowOverlapError(inside, order []string, lo, hi int) error {
	if lo > hi {
		lo, hi = hi, lo
	}
	subject, verb := "component", "is"
	if len(inside) > 1 {
		subject, verb = "components", "are"
	}
	return fmt.Errorf("%s `%s` given with -c %s already inside the -o/-l range `%s`..`%s`; "+
		"-c adds components outside the range - drop -c or narrow the range",
		subject, strings.Join(inside, "`, `"), verb, order[lo], order[hi])
}

func (s *Selection) inWindow(i int) bool {
	return s.hasWindow && i >= s.lo && i <= s.hi
}

// Skip reports whether the component at position i of the operation order is not selected.
func (s *Selection) Skip(i int, name string) bool {
	if s.all {
		return false
	}
	if _, explicit := s.explicit[name]; explicit {
		return false
	}
	return !s.inWindow(i)
}

// Names returns the selected components in operation order.
func (s *Selection) Names() []string {
	var selected []string
	for i, name := range s.order {
		if !s.Skip(i, name) {
			selected = append(selected, name)
		}
	}
	return selected
}
