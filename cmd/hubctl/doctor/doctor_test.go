// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package doctor

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hermetic sets up an empty HOME, empty PATH dir with the given fake tools, a clean cwd and a clean environment.
func hermetic(t *testing.T, tools ...string) (home, bin, cwd string) {
	t.Helper()
	home, bin, cwd = t.TempDir(), t.TempDir(), t.TempDir()
	for _, tool := range tools {
		if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	for _, name := range envAliases {
		t.Setenv("HUBCTL_"+name, "")
		t.Setenv("HUB_"+name, "")
	}
	for _, name := range []string{"AWS_ACCESS_KEY_ID", "AWS_PROFILE", "HUBCTL_AWS_PROFILE", "AZURE_AUTH_LOCATION",
		"AZURE_CLIENT_ID", "AZURE_TENANT_ID", "GOOGLE_APPLICATION_CREDENTIALS"} {
		t.Setenv(name, "")
	}
	t.Chdir(cwd)
	return home, bin, cwd
}

func find(t *testing.T, r *Report, group, name string) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.Group == group && c.Name == name {
			return c
		}
	}
	t.Fatalf("check %s/%s not found in %+v", group, name, r.Checks)
	return Check{}
}

func TestMissingRequiredToolFails(t *testing.T) {
	hermetic(t, "git") // no bash
	r := Run(Options{})
	if !r.Failed() {
		t.Fatal("missing bash must FAIL the report")
	}
	if c := find(t, r, "tools", "bash"); c.Status != Fail {
		t.Errorf("bash = %v", c.Status)
	}
	if c := find(t, r, "tools", "git"); c.Status != OK {
		t.Errorf("git = %v", c.Status)
	}
	// optional tool: warn only
	if c := find(t, r, "tools", "kubectl"); c.Status != Warn {
		t.Errorf("kubectl = %v, want WARN", c.Status)
	}
}

func TestWarningsDoNotFail(t *testing.T) {
	hermetic(t, "git", "bash") // everything optional missing, no extensions, no clouds
	r := Run(Options{})
	if r.Failed() {
		t.Fatalf("only warnings expected, got failures: %+v", r.Checks)
	}
	if c := find(t, r, "extensions", "discovery"); c.Status != Warn {
		t.Errorf("extensions discovery = %v, want WARN", c.Status)
	}
	if c := find(t, r, "cloud credentials", "summary"); c.Status != Warn {
		t.Errorf("cloud summary = %v, want WARN", c.Status)
	}
}

func TestExtensionDiscoveryAndNaming(t *testing.T) {
	home, _, _ := hermetic(t, "git", "bash")
	dir := filepath.Join(home, ".hubctl")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"hubctl-foo", "hub-bar", "hub-baz", "hub-pull.md", "README.md"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r := Run(Options{})
	c := find(t, r, "extensions", dir)
	if !strings.Contains(c.Detail, "1 hubctl-*") || !strings.Contains(c.Detail, "2 hub-*") || !strings.Contains(c.Detail, "used first") {
		t.Errorf("unexpected detail %q", c.Detail)
	}
	if c := find(t, r, "extensions", "naming"); c.Status != OK {
		t.Errorf("naming = %+v", c)
	}
}

func TestExtensionCompatibilityWarning(t *testing.T) {
	home, _, _ := hermetic(t, "git", "bash")
	dir := filepath.Join(home, ".hubctl")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hubctl-x"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// dev builds (non-semver ref) are always compatible
	if err := os.WriteFile(filepath.Join(dir, "hubctl-extensions.yaml"), []byte("version: 3.0.0\nminHubctl: 99.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := Run(Options{})
	if c := find(t, r, "extensions", "compatibility"); c.Status != OK || !strings.Contains(c.Detail, "3.0.0") {
		t.Errorf("compatibility = %+v", c)
	}
	// malformed contract: warn, never fail
	if err := os.WriteFile(filepath.Join(dir, "hubctl-extensions.yaml"), []byte("minHubctl: nope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = Run(Options{})
	if c := find(t, r, "extensions", "compatibility"); c.Status != Warn {
		t.Errorf("malformed minHubctl must WARN, got %+v", c)
	}
	if r.Failed() {
		t.Error("compatibility problems must not fail the report")
	}
}

func TestCloudCredentialsPresenceOnly(t *testing.T) {
	home, _, cwd := hermetic(t, "git", "bash")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIASECRETSECRET")
	gcp := filepath.Join(cwd, "gcp.json")
	if err := os.WriteFile(gcp, []byte(`{"private_key":"TOPSECRET"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", gcp)
	t.Setenv("AZURE_AUTH_LOCATION", filepath.Join(home, "missing.json"))

	r := Run(Options{})
	if find(t, r, "cloud credentials", "aws").Status != OK || find(t, r, "cloud credentials", "gcp").Status != OK {
		t.Errorf("aws and gcp must be detected: %+v", r.Checks)
	}
	if find(t, r, "cloud credentials", "azure").Status != Warn {
		t.Error("dangling AZURE_AUTH_LOCATION must WARN")
	}
	var out bytes.Buffer
	r.Print(&out)
	for _, secret := range []string{"AKIASECRETSECRET", "TOPSECRET"} {
		if strings.Contains(out.String(), secret) {
			t.Errorf("report leaks %q", secret)
		}
	}
}

func TestEncryptionAndAliasesNeverPrintValues(t *testing.T) {
	hermetic(t, "git", "bash")
	t.Setenv("HUBCTL_CRYPTO_PASSWORD", "s3cr3t-one")
	t.Setenv("HUB_CRYPTO_AWS_KMS_KEY_ARN", "arn:aws:kms:secret")
	t.Setenv("HUBCTL_EXTENSIONS", "/nonexistent-a")
	t.Setenv("HUB_EXTENSIONS", "/nonexistent-b")
	t.Setenv("HUBCTL_CRYPTO_PASSWORD", "s3cr3t-one")
	t.Setenv("HUB_CRYPTO_PASSWORD", "s3cr3t-two")

	r := Run(Options{})
	if c := find(t, r, "state encryption", "keys"); !strings.Contains(c.Detail, "HUBCTL_CRYPTO_PASSWORD") ||
		!strings.Contains(c.Detail, "HUB_CRYPTO_AWS_KMS_KEY_ARN") {
		t.Errorf("encryption detail = %q", c.Detail)
	}
	if c := find(t, r, "environment", "CRYPTO_PASSWORD"); c.Status != Warn {
		t.Errorf("conflicting aliases must WARN, got %+v", c)
	}
	if c := find(t, r, "environment", "EXTENSIONS"); c.Status != Warn {
		t.Errorf("conflicting EXTENSIONS aliases must WARN, got %+v", c)
	}
	var out bytes.Buffer
	r.Print(&out)
	for _, secret := range []string{"s3cr3t", "arn:aws:kms:secret"} {
		if strings.Contains(out.String(), secret) {
			t.Errorf("report leaks %q", secret)
		}
	}
}

func TestStateFileVersions(t *testing.T) {
	_, _, cwd := hermetic(t, "git", "bash")

	r := Run(Options{})
	if c := find(t, r, "state", "hub.yaml.state"); c.Status != OK || !strings.Contains(c.Detail, "no state file") {
		t.Errorf("absent default state = %+v", c)
	}
	if c := find(t, Run(Options{StatePath: "missing.state"}), "state", "missing.state"); c.Status != Warn {
		t.Errorf("explicit missing state must WARN, got %+v", c)
	}

	v1 := filepath.Join(cwd, "hub.yaml.state")
	if err := os.WriteFile(v1, []byte("version: 1\nkind: state\nmeta:\n  name: s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := find(t, Run(Options{}), "state", "hub.yaml.state")
	if c.Status != Warn || !strings.Contains(c.Detail, "hubctl state migrate") {
		t.Errorf("v1 state = %+v", c)
	}

	v2 := filepath.Join(cwd, "v2.state")
	if err := os.WriteFile(v2, []byte("version: 2\nkind: state\nmeta:\n  name: s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c = find(t, Run(Options{StatePath: v2}), "state", v2)
	if c.Status != OK || !strings.Contains(c.Detail, "version 2") {
		t.Errorf("v2 state = %+v", c)
	}

	bad := filepath.Join(cwd, "bad.state")
	if err := os.WriteFile(bad, []byte("not: [valid"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := find(t, Run(Options{StatePath: bad}), "state", bad); c.Status != Warn {
		t.Errorf("unparseable state must WARN, got %+v", c)
	}

	remote := find(t, Run(Options{StatePath: "s3://bucket/hub.yaml.state"}), "state", "s3://bucket/hub.yaml.state")
	if remote.Status != OK || !strings.Contains(remote.Detail, "no network") {
		t.Errorf("remote state = %+v", remote)
	}
}

func TestJSONOutput(t *testing.T) {
	hermetic(t, "git", "bash")
	r := Run(Options{})
	var buf bytes.Buffer
	if err := r.PrintJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var back Report
	if err := json.Unmarshal(buf.Bytes(), &back); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, buf.String())
	}
	if len(back.Checks) != len(r.Checks) || len(back.Checks) == 0 {
		t.Errorf("round trip lost checks: %d vs %d", len(back.Checks), len(r.Checks))
	}
	if back.Checks[0].Group != "hubctl" || back.Checks[0].Status != OK {
		t.Errorf("first check = %+v", back.Checks[0])
	}
}
