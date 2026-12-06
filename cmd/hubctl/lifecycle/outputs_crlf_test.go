// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseTextOutputCRLF(t *testing.T) {
	lf := "noise\nOutputs:\na = 1\nb = \"two\"\n\ntrailing = ignored\n"
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")

	want := parseTextOutput([]byte(lf))
	got := parseTextOutput([]byte(crlf))
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("CRLF output parsed differently:\nLF   %v\nCRLF %v", want, got)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 outputs (a, b), got %v", got)
	}
	for name, value := range got {
		if strings.ContainsAny(value, "\r\n") {
			t.Errorf("output %s value %q still contains a line break", name, value)
		}
	}
}

func TestParseTextOutputMarkerMidLineIgnored(t *testing.T) {
	got := parseTextOutput([]byte("echo Outputs:\nx = 1\n"))
	if len(got) != 0 {
		t.Fatalf("marker not at line start must be ignored, got %v", got)
	}
}

func FuzzParseTextOutput(f *testing.F) {
	for _, seed := range []string{
		"",
		"Outputs:\n",
		"Outputs:\r\na = 1\r\n\r\n",
		"x\nOutputs:\na=b\n\nOutputs:\nc=\"d\\\"e\"\n",
		"Outputs:\n=\n#c\n\n\n",
		"Outputs:Outputs:\nOutputs:\n",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		out := parseTextOutput(data) // must never panic
		for name := range out {
			if strings.ContainsAny(name, "\n") {
				t.Fatalf("output name %q contains newline", name)
			}
		}
	})
}
