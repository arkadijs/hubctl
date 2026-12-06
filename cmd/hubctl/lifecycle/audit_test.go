// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
)

func TestParseTextOutputMarkers(t *testing.T) {
	// two chunks, the second one after log noise; later duplicates accumulate
	raw := parseTextOutput([]byte("log\nOutputs:\na = 1\nb = \"two\"\n\nnoise = x\nOutputs:\na = 3\n"))
	assert.Equal(t, "1,3", raw["a"])
	assert.Equal(t, "two", raw["b"])
	assert.NotContains(t, raw, "noise")

	// marker not at line start is not a marker
	assert.Empty(t, parseTextOutput([]byte("echo Outputs:\nx = y\n")))

	// regression: an empty chunk followed by a blank line must not swallow unrelated trailing text
	raw = parseTextOutput([]byte("Outputs:\n\n\nnoise = x\n"))
	assert.NotContains(t, raw, "noise")

	// comments and lines without '=' are skipped, values keep inner '='
	raw = parseTextOutput([]byte("Outputs:\n# c = 1\njunk\nurl = http://h?a=b\n"))
	assert.Equal(t, map[string]string{"url": "http://h?a=b"}, map[string]string(raw))
}

func TestSleepCtxReturnsEarlyOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	err := sleepCtx(ctx, 30*time.Second)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(start), time.Second)
	assert.NoError(t, sleepCtx(context.Background(), time.Millisecond))
}

func TestWaitForUrlHonoursCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := waitForUrl(ctx, "http://127.0.0.1:1/", 600)
	require.Error(t, err)
	assert.Less(t, time.Since(start), 5*time.Second, "cancel must not wait for the 10s poll interval")
	assert.Error(t, waitForUrl(context.Background(), "ftp://x", 1))
}

func TestCalculateStackStatusIncompleteListsMandatoryComponents(t *testing.T) {
	stack := &manifest.Manifest{Lifecycle: manifest.Lifecycle{
		Order:     []string{"a", "b", "opt"},
		Mandatory: []string{"a", "b"},
	}}
	st := &state.StateManifest{Components: map[string]*state.StateStep{
		"a":   {Status: "deployed"},
		"b":   {Status: "error"},
		"opt": {Status: "deployed"}, // last in order: used to hijack the message
	}}
	status, msg := calculateStackStatus(stack, st, "deploy")
	assert.Equal(t, "incomplete", status)
	assert.Contains(t, msg, "error")
	assert.Contains(t, msg, "b")
	assert.NotContains(t, msg, "opt")

	st.Components["b"].Status = "deployed"
	status, _ = calculateStackStatus(stack, st, "deploy")
	assert.Equal(t, "deployed", status)
}

func writeTpl(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0644))
}

func TestProcessTemplateInPlaceFailureKeepsSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "conf.txt")
	writeTpl(t, src, "name = {{ .missing.deep | fail }}")
	errs := processTemplate(src, goKind, "c", func(content, filename, kind string) (string, []error) {
		return processGoWithErr(content, filename)
	})
	require.NotEmpty(t, errs)
	got, err := os.ReadFile(src)
	require.NoError(t, err)
	assert.Equal(t, "name = {{ .missing.deep | fail }}", string(got), "failed render must not clobber in-place template")

	// .template suffix: output is a sibling, source untouched, mode preserved
	tpl := filepath.Join(dir, "app.conf.template")
	require.NoError(t, os.WriteFile(tpl, []byte("v = ${x}"), 0600))
	errs = processTemplate(tpl, curlyKind, "c", func(content, filename, kind string) (string, []error) {
		return processReplacement(content, filename, "c", nil, map[string]interface{}{"x": "42"}, curlyReplacement, stripCurly)
	})
	require.Empty(t, errs)
	out, err := os.ReadFile(filepath.Join(dir, "app.conf"))
	require.NoError(t, err)
	assert.Equal(t, "v = 42", string(out))
	info, err := os.Stat(filepath.Join(dir, "app.conf"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
}

func processGoWithErr(content, filename string) (string, []error) {
	out, err := processGo(content, filename, "c", map[string]interface{}{})
	if err != nil {
		return out, []error{err}
	}
	return out, nil
}

func TestGoTemplateBindingsDeterministicOnConflict(t *testing.T) {
	kv := map[string]interface{}{"a": "leaf", "a.b": "nested", "x.y.z": "1", "x.y": "2"}
	first := goTemplateBindings(kv)
	for i := 0; i < 50; i++ {
		assert.Equal(t, first, goTemplateBindings(kv))
	}
	assert.Equal(t, "leaf", first["a"])

	mk := mustacheCompatibleBindings(map[string]interface{}{"a.b": 1, "a_b": 2})
	for i := 0; i < 50; i++ {
		assert.Equal(t, mk, mustacheCompatibleBindings(map[string]interface{}{"a.b": 1, "a_b": 2}))
	}
}

func TestMaybeOmitCloudRequiresDoesNotMutateInput(t *testing.T) {
	enabled := make([]string, 1, 4)
	enabled[0] = "gcp"
	got := maybeOmitCloudRequires([]string{"gcs", "aws", "helm"}, enabled)
	assert.Equal(t, []string{"gcs", "helm"}, got)
	assert.Equal(t, []string{"gcp"}, enabled)
	assert.Equal(t, "", enabled[:2][1], "caller's backing array must stay untouched")
}
