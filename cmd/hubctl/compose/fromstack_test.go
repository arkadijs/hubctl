package compose

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
)

// layout:
//
//	root/base/hub.yaml          (base: net)
//	root/mid/hub.yaml           (fromStack ../base: db)
//	root/child/hub.yaml         (fromStack <fromStack>: app)
func writeChain(t *testing.T, root, childFromStack string) {
	t.Helper()
	writeFile(t, filepath.Join(root, "base", "hub.yaml"), `version: 1
kind: stack
meta:
  name: base
components:
- name: net
  source: {dir: comp/net}
lifecycle:
  order: [net]
parameters:
- name: base.only
  value: b
`)
	writeFile(t, filepath.Join(root, "base", "comp", "net", "hub-component.yaml"), component("net", "aws", "vpc"))

	writeFile(t, filepath.Join(root, "mid", "hub.yaml"), `version: 1
kind: stack
meta:
  name: mid
  fromStack: ../base
components:
- name: db
  source: {dir: comp/db}
lifecycle:
  order: [db]
`)
	writeFile(t, filepath.Join(root, "mid", "comp", "db", "hub-component.yaml"), component("db", "vpc", "postgresql"))

	writeFile(t, filepath.Join(root, "child", "hub.yaml"), `version: 1
kind: stack
meta:
  name: child
  fromStack: `+childFromStack+`
components:
- name: app
  source: {dir: comp/app}
lifecycle:
  order: [app]
`)
	writeFile(t, filepath.Join(root, "child", "comp", "app", "hub-component.yaml"), component("app", "postgresql", ""))
}

func elaborateTo(t *testing.T, manifestPath, out string) []byte {
	t.Helper()
	_ = os.Remove(out)
	require.NoError(t, Elaborate(manifestPath, nil, "", "", nil, false, []string{out}, ""))
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	return data
}

func TestFromStackIsRelativeToManifestDir(t *testing.T) {
	root := t.TempDir()
	writeChain(t, root, "../mid")
	elsewhere := t.TempDir()

	// run from the stack's own directory (the layout that always worked)
	t.Chdir(filepath.Join(root, "child"))
	own := elaborateTo(t, "hub.yaml", filepath.Join(elsewhere, "own.elaborate"))

	// run from an unrelated directory, manifest given by absolute and by relative path
	t.Chdir(elsewhere)
	abs := elaborateTo(t, filepath.Join(root, "child", "hub.yaml"), filepath.Join(elsewhere, "abs.elaborate"))
	rel, err := filepath.Rel(elsewhere, filepath.Join(root, "child", "hub.yaml"))
	require.NoError(t, err)
	relRun := elaborateTo(t, rel, filepath.Join(elsewhere, "rel.elaborate"))

	assert.Equal(t, string(own), string(abs), "result must not depend on the current directory")
	assert.Equal(t, string(own), string(relRun))

	stack, comps := readElaborated(t, filepath.Join(elsewhere, "abs.elaborate"))
	// nested chain: child -> mid -> base, each resolved against its declaring manifest
	assert.Equal(t, []string{"net", "db", "app"}, stack.Lifecycle.Order)
	assert.Len(t, comps, 3)
	assert.Empty(t, stack.Meta.FromStack)
	byName := map[string]manifest.ComponentRef{}
	for _, c := range stack.Components {
		byName[c.Name] = c
	}
	// parent components are rebased onto the parent directory, relative to the child manifest dir
	assert.Equal(t, filepath.Join("..", "mid", "..", "base", "comp", "net"), byName["net"].Source.Dir)
	assert.Equal(t, filepath.Join("..", "mid", "comp", "db"), byName["db"].Source.Dir)
	assert.Equal(t, "comp/app", byName["app"].Source.Dir)
}

func TestFromStackAbsolutePathUnchanged(t *testing.T) {
	root := t.TempDir()
	writeChain(t, root, filepath.Join(root, "mid"))
	t.Chdir(t.TempDir())
	out := filepath.Join(t.TempDir(), "o.elaborate")
	stack, _ := func() (manifest.Manifest, map[string]manifest.Manifest) {
		elaborateTo(t, filepath.Join(root, "child", "hub.yaml"), out)
		return readElaborated(t, out)
	}()
	assert.Equal(t, []string{"net", "db", "app"}, stack.Lifecycle.Order)
}

// pre-v2 hubctl resolved fromStack against the current directory; such stacks keep working (with a warning).
func TestFromStackLegacyCwdRelativeFallback(t *testing.T) {
	root := t.TempDir()
	// the manifest lives in work/stacks/child, `fromStack: stacks/mid` is relative to work/ (cwd)
	writeFile(t, filepath.Join(root, "work", "stacks", "base", "hub.yaml"), `version: 1
kind: stack
meta:
  name: base
components:
- name: net
  source: {dir: comp/net}
lifecycle:
  order: [net]
`)
	writeFile(t, filepath.Join(root, "work", "stacks", "base", "comp", "net", "hub-component.yaml"), component("net", "", "vpc"))
	writeFile(t, filepath.Join(root, "work", "stacks", "child", "hub.yaml"), `version: 1
kind: stack
meta:
  name: child
  fromStack: stacks/base
components:
- name: app
  source: {dir: comp/app}
lifecycle:
  order: [app]
`)
	writeFile(t, filepath.Join(root, "work", "stacks", "child", "comp", "app", "hub-component.yaml"), component("app", "vpc", ""))

	t.Chdir(filepath.Join(root, "work"))
	out := filepath.Join(root, "legacy.elaborate")
	elaborateTo(t, filepath.Join("stacks", "child", "hub.yaml"), out)
	stack, comps := readElaborated(t, out)
	assert.Equal(t, []string{"net", "app"}, stack.Lifecycle.Order)
	assert.Len(t, comps, 2)
	for _, c := range stack.Components {
		if c.Name == "net" {
			// rebased relative to the child manifest directory, so deploy finds it
			assert.Equal(t, filepath.Join("..", "base", "comp", "net"), c.Source.Dir)
		}
	}
}

func TestResolveFromStackDir(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a", "parent", "hub.yaml"), "kind: stack\n")
	writeFile(t, filepath.Join(root, "cwdparent", "hub.yaml"), "kind: stack\n")
	t.Chdir(root)

	// manifest-dir relative
	dir, declared, legacy := manifest.ResolveFromStackDir(filepath.Join("a", "child", "hub.yaml"), "../parent")
	assert.Equal(t, filepath.Join("a", "parent"), dir)
	assert.Equal(t, "../parent", declared)
	assert.False(t, legacy)

	// manifest in cwd: identical to the historic behaviour
	dir, declared, legacy = manifest.ResolveFromStackDir("hub.yaml", "cwdparent")
	assert.Equal(t, "cwdparent", dir)
	assert.Equal(t, "cwdparent", declared)
	assert.False(t, legacy)

	// only resolves against the cwd - legacy fallback
	dir, declared, legacy = manifest.ResolveFromStackDir(filepath.Join("a", "child", "hub.yaml"), "cwdparent")
	assert.Equal(t, "cwdparent", dir)
	assert.Equal(t, filepath.Join("..", "..", "cwdparent"), declared)
	assert.True(t, legacy)

	// absolute
	abs := filepath.Join(root, "cwdparent")
	dir, declared, legacy = manifest.ResolveFromStackDir(filepath.Join("a", "child", "hub.yaml"), abs)
	assert.Equal(t, abs, dir)
	assert.Equal(t, abs, declared)
	assert.False(t, legacy)

	// nowhere: manifest-relative path is reported
	dir, _, legacy = manifest.ResolveFromStackDir(filepath.Join("a", "child", "hub.yaml"), "missing")
	assert.Equal(t, filepath.Join("a", "child", "missing"), dir)
	assert.False(t, legacy)
}

// ---- paths that used to terminate the process via log.Fatal now return errors

func elaborateErr(t *testing.T, dir string) error {
	t.Helper()
	return Elaborate(filepath.Join(dir, "hub.yaml"), nil, "", "", nil, false, []string{filepath.Join(dir, "out")}, "")
}

func TestElaborateReturnsErrors(t *testing.T) {
	stack := func(extra string) string {
		return "version: 1\nkind: stack\nmeta:\n  name: s\n" + extra
	}
	tests := []struct {
		name    string
		files   map[string]string
		wantErr string
	}{
		{"missing manifest", nil, "Unable to elaborate"},
		{"missing component dir", map[string]string{
			"hub.yaml": stack("components:\n- name: a\n  source: {dir: nope}\n"),
		}, "Unable to load component manifest"},
		{"duplicate component", map[string]string{
			"hub.yaml":             stack("components:\n- name: a\n  source: {dir: a}\n- name: a\n  source: {dir: a}\n"),
			"a/hub-component.yaml": component("a", "", ""),
		}, "Duplicate component name `a`"},
		{"lifecycle order mismatch", map[string]string{
			"hub.yaml":             stack("components:\n- name: a\n  source: {dir: a}\nlifecycle:\n  order: [b]\n"),
			"a/hub-component.yaml": component("a", "", ""),
		}, "does not match deployment order"},
		{"undefined dependency", map[string]string{
			"hub.yaml":             stack("components:\n- name: a\n  source: {dir: a}\n  depends: [ghost]\n"),
			"a/hub-component.yaml": component("a", "", ""),
		}, "ghost"},
		{"missing fromStack", map[string]string{
			"hub.yaml": "version: 1\nkind: stack\nmeta:\n  name: s\n  fromStack: ./nowhere\n",
		}, "Unable to elaborate"},
		{"application cannot use fromStack", map[string]string{
			"hub.yaml": "version: 1\nkind: application\nmeta:\n  name: s\n  fromStack: ./p\n",
		}, "cannot use `fromStack`"},
		{"application name clashes with component", map[string]string{
			"hub.yaml":             "version: 1\nkind: application\nmeta:\n  name: a\ncomponents:\n- name: a\n  source: {dir: a}\n",
			"a/hub-component.yaml": component("a", "", ""),
		}, "cannot clash with component name"},
		{"child order contradicts parent", map[string]string{
			"p/hub.yaml":             stack("components:\n- name: a\n  source: {dir: a}\n- name: b\n  source: {dir: b}\nlifecycle:\n  order: [a, b]\n"),
			"p/a/hub-component.yaml": component("a", "", ""),
			"p/b/hub-component.yaml": component("b", "", ""),
			"hub.yaml":               "version: 1\nkind: stack\nmeta:\n  name: c\n  fromStack: p\ncomponents:\n- name: a\n  source: {dir: ca}\n- name: b\n  source: {dir: cb}\nlifecycle:\n  order: [b, a]\n",
			"ca/hub-component.yaml":  component("a", "", ""),
			"cb/hub-component.yaml":  component("b", "", ""),
		}, "must come after"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tt.files {
				writeFile(t, filepath.Join(dir, name), content)
			}
			err := elaborateErr(t, dir)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestElaborateBadEnvironmentOverrides(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "hub.yaml"), "version: 1\nkind: stack\nmeta:\n  name: s\n")
	err := Elaborate(filepath.Join(dir, "hub.yaml"), nil, "not-a-kv-pair", "", nil, false, []string{filepath.Join(dir, "out")}, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Unable to parse environment settings")
}

func TestElaborateBadParametersFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "hub.yaml"), "version: 1\nkind: stack\nmeta:\n  name: s\n")
	err := Elaborate(filepath.Join(dir, "hub.yaml"), []string{filepath.Join(dir, "missing-params.yaml")}, "", "", nil, false,
		[]string{filepath.Join(dir, "out")}, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Unable to load parameters")
}

func TestMergeParameterNameMismatch(t *testing.T) {
	_, err := mergeParameter(manifest.Parameter{Name: "a"}, manifest.Parameter{Name: "b"}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "`name` doesn't match")
}

func TestMergeOrderConflict(t *testing.T) {
	// child puts `a` after `b`, parent says the opposite
	_, err := mergeOrder([]string{"a", "b"}, []string{"b", "a"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must come after")
}

func TestPrepareComponentRenamesErrors(t *testing.T) {
	for _, spec := range [][]string{{"a"}, {"a:b:c"}, {":b"}, {"a:"}, {"a:b", "a:c"}} {
		_, err := prepareComponentRenames(spec)
		assert.Error(t, err, "%v", spec)
	}
}

func TestBackupUnbundleBadRename(t *testing.T) {
	assert.Error(t, BackupUnbundle(nil, nil, []string{"bad"}, nil, nil))
}
