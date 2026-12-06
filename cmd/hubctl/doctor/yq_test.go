// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeYq(t *testing.T, bin, version, help string) {
	t.Helper()
	script := "#!/bin/sh\ncase \"$1\" in\n--version) echo '" + version + "';;\n--help) echo '" + help + "';;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "yq"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestYqFlavorAndVersion(t *testing.T) {
	cases := []struct {
		name, version, help string
		missing             bool
		want                Status
		msg                 string
	}{
		{name: "mikefarah 4.40", version: "yq (https://example.org/mikefarah/yq/) version v4.40.5", want: OK},
		{name: "mikefarah 4.16", version: "yq (https://example.org/mikefarah/yq/) version v4.16.1", want: OK},
		{name: "mikefarah 4.10 too old", version: "yq (https://example.org/mikefarah/yq/) version 4.10.0", want: Warn, msg: "not mikefarah yq v4.16+"},
		{name: "missing", missing: true, want: Warn, msg: "not found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, bin, _ := hermetic(t, "git", "bash")
			if !tc.missing {
				fakeYq(t, bin, tc.version, tc.help)
			}
			r := Run(Options{})
			if r.Failed() {
				t.Fatalf("yq problems must only WARN: %+v", r.Checks)
			}
			c := find(t, r, "tools", "yq")
			if c.Status != tc.want {
				t.Fatalf("yq = %v (%+v), want %v", c.Status, c, tc.want)
			}
			if tc.want == Warn && (!strings.Contains(c.Detail, tc.msg) || !strings.Contains(c.Detail, "mikefarah yq v4.16+")) {
				t.Errorf("detail %q lacks %q / hint", c.Detail, tc.msg)
			}
		})
	}
}
