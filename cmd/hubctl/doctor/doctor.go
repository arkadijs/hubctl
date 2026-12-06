// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package doctor implements `hubctl doctor`: offline diagnostics of the local environment.
// It never makes network calls and never prints secret values.
package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/arkadijs/hubctl/cmd/hubctl/ext"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

type Status string

const (
	OK   Status = "OK"
	Warn Status = "WARN"
	Fail Status = "FAIL"
)

type Check struct {
	Group  string `json:"group"`
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type Report struct {
	Checks []Check `json:"checks"`
}

// Failed reports whether any check is FAIL. Only FAIL makes `hubctl doctor` exit with non-zero code.
func (r *Report) Failed() bool {
	for _, c := range r.Checks {
		if c.Status == Fail {
			return true
		}
	}
	return false
}

func (r *Report) add(group, name string, status Status, format string, args ...interface{}) {
	r.Checks = append(r.Checks, Check{group, name, status, fmt.Sprintf(format, args...)})
}

type Options struct {
	// StatePath is the local state file to inspect, "" for ./hub.yaml.state
	StatePath string
}

// requiredTools must be present, optionalTools are only warned about.
var (
	requiredTools = []string{"git", "bash"}
	optionalTools = []string{"kubectl", "helm", "terraform", "aws", "az", "gcloud", "jq", "make", "skaffold", "kustomize"}
)

// envAliases are settings available as both HUBCTL_<name> and legacy HUB_<name>; HUBCTL_ wins.
var envAliases = []string{
	"DEBUG", "TRACE", "TTY", "FORCE", "EXTENSIONS", "AWS_REGION",
	"CRYPTO_PASSWORD", "CRYPTO_AWS_KMS_KEY_ARN", "CRYPTO_AZURE_KEYVAULT_KEY_ID", "CRYPTO_GCP_KMS_KEY_NAME",
}

var cryptoEnvs = []string{
	"CRYPTO_PASSWORD", "CRYPTO_AWS_KMS_KEY_ARN", "CRYPTO_AZURE_KEYVAULT_KEY_ID", "CRYPTO_GCP_KMS_KEY_NAME",
}

func Run(opts Options) *Report {
	r := &Report{}
	checkVersion(r)
	checkTools(r)
	checkExtensions(r)
	checkClouds(r)
	checkEncryption(r)
	checkEnvAliases(r)
	checkState(r, opts.StatePath)
	return r
}

func checkVersion(r *Report) {
	r.add("hubctl", "version", OK, "%s (%s, %s/%s)", util.Version(), runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

func checkTools(r *Report) {
	for _, tool := range requiredTools {
		if path, err := exec.LookPath(tool); err == nil {
			r.add("tools", tool, OK, "%s", path)
		} else {
			r.add("tools", tool, Fail, "not found in PATH (required)")
		}
	}
	for _, tool := range optionalTools {
		if path, err := exec.LookPath(tool); err == nil {
			r.add("tools", tool, OK, "%s", path)
		} else {
			r.add("tools", tool, Warn, "not found in PATH (needed only by some components and extensions)")
		}
	}
	checkYq(r)
}

const yqHint = "install mikefarah yq v4.16+ (extensions need `yq e` and `-o=json`)"

var yqVersionRe = regexp.MustCompile(`v?(\d+)\.(\d+)`)

// checkYq: OK only for mikefarah yq v4.16+; a missing, older or different-flavor yq
// (e.g. the Python jq wrapper) is a single WARN.
func checkYq(r *Report) {
	path, err := exec.LookPath("yq")
	if err != nil {
		r.add("tools", "yq", Warn, "not found in PATH; %s", yqHint)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	vs := string(out)
	if idx := strings.Index(strings.ToLower(vs), "mikefarah"); idx >= 0 {
		if m := yqVersionRe.FindStringSubmatch(vs[idx:]); m != nil {
			major, _ := strconv.Atoi(m[1])
			minor, _ := strconv.Atoi(m[2])
			if major > 4 || (major == 4 && minor >= 16) {
				r.add("tools", "yq", OK, "%s (mikefarah yq %s.%s)", path, m[1], m[2])
				return
			}
		}
	}
	r.add("tools", "yq", Warn, "%s: %q is not mikefarah yq v4.16+; %s", path, strings.TrimSpace(vs), yqHint)
}

// ExtensionStats describes extensions found in a directory.
type ExtensionStats struct {
	Hubctl int // hubctl-* scripts
	Legacy int // hub-* scripts
}

func (s ExtensionStats) Total() int { return s.Hubctl + s.Legacy }

func scanExtensions(dir string) ExtensionStats {
	var s ExtensionStats
	entries, err := os.ReadDir(dir)
	if err != nil {
		return s
	}
	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 && isDir(filepath.Join(dir, e.Name())) {
			continue
		}
		name := e.Name()
		switch {
		case strings.HasPrefix(name, "hubctl-") && !strings.HasSuffix(name, ".yaml"):
			s.Hubctl++
		case strings.HasPrefix(name, "hub-") && !strings.HasSuffix(name, ".md") && !strings.HasSuffix(name, ".js"):
			s.Legacy++
		}
	}
	return s
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func checkExtensions(r *Report) {
	dirs := ext.ExtensionDirs()
	winner := ""
	for _, dir := range dirs {
		if !isDir(dir) {
			continue
		}
		s := scanExtensions(dir)
		role := ""
		if winner == "" && s.Total() > 0 {
			winner = dir
			role = " (used first)"
		}
		r.add("extensions", dir, OK, "exists%s: %d hubctl-* and %d hub-* scripts", role, s.Hubctl, s.Legacy)
	}
	if winner == "" {
		r.add("extensions", "discovery", Warn,
			"no extensions found in: %s; run `hubctl extensions install`", strings.Join(dirs, ", "))
		return
	}
	stats := scanExtensions(winner)
	if stats.Legacy > 0 && stats.Hubctl == 0 {
		r.add("extensions", "naming", OK, "%s uses legacy hub-* script names (supported)", winner)
	} else {
		r.add("extensions", "naming", OK, "%d hubctl-* and %d hub-* scripts in %s", stats.Hubctl, stats.Legacy, winner)
	}

	c, dir, err := ext.FindContract()
	switch {
	case err != nil:
		r.add("extensions", "compatibility", Warn, "%v", err)
	case c == nil:
		r.add("extensions", "compatibility", OK, "no %s found, compatibility is not checked", ext.ContractFile)
	default:
		if w := ext.CompatWarning(c, util.Ref()); w != "" {
			r.add("extensions", "compatibility", Warn, "%s (%s)", w, dir)
		} else {
			r.add("extensions", "compatibility", OK, "extensions %s in %s, minHubctl %s", orDash(c.Version), dir, orDash(c.MinHubctl))
		}
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func firstEnvName(names ...string) string {
	for _, n := range names {
		if os.Getenv(n) != "" {
			return n
		}
	}
	return ""
}

func checkClouds(r *Report) {
	home, _ := os.UserHomeDir()
	found := 0

	// AWS
	switch {
	case firstEnvName("AWS_ACCESS_KEY_ID") != "":
		r.add("cloud credentials", "aws", OK, "AWS_ACCESS_KEY_ID is set")
		found++
	case firstEnvName("AWS_PROFILE", "HUBCTL_AWS_PROFILE") != "":
		r.add("cloud credentials", "aws", OK, "profile selected via %s", firstEnvName("AWS_PROFILE", "HUBCTL_AWS_PROFILE"))
		found++
	case home != "" && fileExists(filepath.Join(home, ".aws", "credentials")):
		r.add("cloud credentials", "aws", OK, "~/.aws/credentials exists")
		found++
	default:
		r.add("cloud credentials", "aws", OK, "not configured")
	}

	// Azure
	switch {
	case fileExists(os.Getenv("AZURE_AUTH_LOCATION")):
		r.add("cloud credentials", "azure", OK, "AZURE_AUTH_LOCATION file exists")
		found++
	case os.Getenv("AZURE_CLIENT_ID") != "" && os.Getenv("AZURE_TENANT_ID") != "":
		r.add("cloud credentials", "azure", OK, "AZURE_CLIENT_ID and AZURE_TENANT_ID are set")
		found++
	case os.Getenv("AZURE_AUTH_LOCATION") != "":
		r.add("cloud credentials", "azure", Warn, "AZURE_AUTH_LOCATION points to a missing file")
	default:
		r.add("cloud credentials", "azure", OK, "not configured")
	}

	// GCP
	switch {
	case fileExists(os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")):
		r.add("cloud credentials", "gcp", OK, "GOOGLE_APPLICATION_CREDENTIALS file exists")
		found++
	case os.Getenv("GOOGLE_APPLICATION_CREDENTIALS") != "":
		r.add("cloud credentials", "gcp", Warn, "GOOGLE_APPLICATION_CREDENTIALS points to a missing file")
	case home != "" && fileExists(filepath.Join(home, ".config", "gcloud", "application_default_credentials.json")):
		r.add("cloud credentials", "gcp", OK, "gcloud application default credentials exist")
		found++
	default:
		r.add("cloud credentials", "gcp", OK, "not configured")
	}

	if found == 0 {
		r.add("cloud credentials", "summary", Warn, "no cloud credentials detected; deployments to AWS, Azure or GCP will fail")
	}
}

func checkEncryption(r *Report) {
	var set []string
	for _, name := range cryptoEnvs {
		if n := firstEnvName("HUBCTL_"+name, "HUB_"+name); n != "" {
			set = append(set, n)
		}
	}
	if len(set) == 0 {
		r.add("state encryption", "keys", OK,
			"no HUBCTL_CRYPTO_* / HUB_CRYPTO_* variable set: state files (local and s3://, gs://, az://) are written unencrypted (gzip only)")
		return
	}
	r.add("state encryption", "keys", OK, "set: %s (values not shown); local and remote state files are encrypted unless --encrypted=false", strings.Join(set, ", "))
}

func checkEnvAliases(r *Report) {
	conflicts := 0
	for _, name := range envAliases {
		a, b := os.Getenv("HUBCTL_"+name), os.Getenv("HUB_"+name)
		if a != "" && b != "" && a != b {
			conflicts++
			// values may be secrets: never print them
			r.add("environment", name, Warn, "HUBCTL_%[1]s and HUB_%[1]s are both set to different values; HUBCTL_%[1]s wins", name)
		}
	}
	if conflicts == 0 {
		r.add("environment", "aliases", OK, "no conflicting HUBCTL_* / HUB_* variables")
	}
}

func checkState(r *Report, path string) {
	explicit := path != ""
	if path == "" {
		path = "hub.yaml.state"
	}
	if strings.Contains(path, "://") {
		r.add("state", path, OK, "remote state file is not inspected by doctor (no network calls)")
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		if explicit {
			r.add("state", path, Warn, "%v", err)
		} else {
			r.add("state", path, OK, "no state file in the current directory")
		}
		return
	}
	if info.IsDir() {
		r.add("state", path, Warn, "is a directory")
		return
	}
	files, errs := storage.Check([]string{path}, "state")
	if len(errs) > 0 {
		r.add("state", path, Warn, "%s", util.Errors2(errs...))
		return
	}
	st, _, err := state.ParseStateRaw(files)
	if err != nil {
		r.add("state", path, Warn, "unable to read (encrypted? set HUBCTL_CRYPTO_PASSWORD): %v", err)
		return
	}
	switch st.Version {
	case state.StateVersionV1:
		r.add("state", path, Warn, "version 1 (legacy); migrate with `hubctl state migrate %s`", path)
	default:
		r.add("state", path, OK, "version %d, %d component(s)", st.Version, len(st.Components))
	}
}

// Print renders the report as text; `[OK]`, `[WARN]` or `[FAIL]` per line, grouped.
func (r *Report) Print(w io.Writer) {
	group := ""
	for _, c := range r.Checks {
		if c.Group != group {
			group = c.Group
			fmt.Fprintf(w, "\n%s\n", group)
		}
		fmt.Fprintf(w, "  [%-4s] %s: %s\n", c.Status, c.Name, c.Detail)
	}
	warns, fails := 0, 0
	for _, c := range r.Checks {
		switch c.Status {
		case Warn:
			warns++
		case Fail:
			fails++
		}
	}
	fmt.Fprintf(w, "\n%d check(s), %d warning(s), %d failure(s)\n", len(r.Checks), warns, fails)
}

func (r *Report) PrintJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}
