// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package ext

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeContract(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ContractFile), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadContract(t *testing.T) {
	dir := t.TempDir()
	if c, err := ReadContract(dir); c != nil || err != nil {
		t.Fatalf("missing file must be (nil, nil), got %v, %v", c, err)
	}
	writeContract(t, dir, "version: 1.2.3\nminHubctl: 1.0.0\n")
	c, err := ReadContract(dir)
	if err != nil || c == nil || c.Version != "1.2.3" || c.MinHubctl != "1.0.0" {
		t.Fatalf("ReadContract() = %+v, %v", c, err)
	}
	writeContract(t, dir, "version: [unclosed")
	if _, err := ReadContract(dir); err == nil {
		t.Fatal("malformed contract must be an error")
	}
}

func TestCompatWarning(t *testing.T) {
	tests := []struct {
		name     string
		c        *Contract
		ref      string
		wantWarn string // substring, "" for no warning
	}{
		{"nil contract", nil, "v1.0.0", ""},
		{"no min", &Contract{Version: "1"}, "v0.1.0", ""},
		{"equal", &Contract{MinHubctl: "1.2.0"}, "v1.2.0", ""},
		{"newer hubctl", &Contract{MinHubctl: "1.2.0"}, "v1.10.0", ""},
		{"no v prefix", &Contract{MinHubctl: "1.2.0"}, "1.3.0", ""},
		{"older hubctl", &Contract{Version: "2.0.0", MinHubctl: "1.2.0"}, "v1.1.9", "require Hub CTL >= 1.2.0"},
		{"prerelease is older", &Contract{MinHubctl: "1.2.0"}, "v1.2.0-rc1", "require Hub CTL"},
		{"dev build master", &Contract{MinHubctl: "9.9.9"}, "master", ""},
		{"dev build main", &Contract{MinHubctl: "9.9.9"}, "main", ""},
		{"empty ref", &Contract{MinHubctl: "9.9.9"}, "", ""},
		{"bad minHubctl", &Contract{MinHubctl: "soon"}, "v1.0.0", "not a valid semantic version"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CompatWarning(tt.c, tt.ref)
			if tt.wantWarn == "" && got != "" {
				t.Errorf("unexpected warning %q", got)
			}
			if tt.wantWarn != "" && !strings.Contains(got, tt.wantWarn) {
				t.Errorf("warning %q does not contain %q", got, tt.wantWarn)
			}
		})
	}
}

func TestFindContractFollowsSearchOrder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("HUBCTL_EXTENSIONS", "")
	t.Setenv("HUB_EXTENSIONS", "")
	t.Chdir(t.TempDir())

	if c, _, err := FindContract(); c != nil || err != nil {
		t.Fatalf("no contract anywhere: got %v, %v", c, err)
	}

	legacy := filepath.Join(home, legacyHubDir)
	primary := filepath.Join(home, hubctlDir)
	for _, d := range []string{legacy, primary} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeContract(t, legacy, "version: 0.9.0\n")
	c, dir, err := FindContract()
	if err != nil || c == nil || c.Version != "0.9.0" || dir != legacy {
		t.Fatalf("expected legacy contract, got %+v in %s (%v)", c, dir, err)
	}
	writeContract(t, primary, "version: 1.0.0\n")
	c, dir, err = FindContract()
	if err != nil || c == nil || c.Version != "1.0.0" || dir != primary {
		t.Fatalf("~/.hubctl must win over ~/.hub, got %+v in %s (%v)", c, dir, err)
	}
}
