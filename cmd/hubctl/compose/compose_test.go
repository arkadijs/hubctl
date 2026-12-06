package compose

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
)

func TestMergeOrder(t *testing.T) {
	tests := []struct {
		name          string
		parent, child []string
		want          []string
	}{
		{"disjoint", []string{"a", "b"}, []string{"x", "y"}, []string{"a", "b", "x", "y"}},
		{"child-empty", []string{"a", "b"}, nil, []string{"a", "b"}},
		{"parent-empty", nil, []string{"x"}, []string{"x"}},
		{"child-anchors-on-parent", []string{"a", "b", "c"}, []string{"x", "b", "y"}, []string{"a", "x", "b", "c", "y"}},
		{"anchor-last", []string{"a", "b"}, []string{"x", "b"}, []string{"a", "x", "b"}},
		{"anchor-first", []string{"a", "b"}, []string{"a", "x"}, []string{"a", "b", "x"}}, // parent remainder precedes child remainder
		{"two-anchors", []string{"a", "b", "c", "d"}, []string{"b", "x", "d", "y"}, []string{"a", "b", "c", "x", "d", "y"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := append([]string(nil), tt.parent...)
			child := append([]string(nil), tt.child...)
			got, err := mergeOrder(parent, child)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMergeRequiresTuning(t *testing.T) {
	opt := func(s ...string) manifest.RequiresTuning { return manifest.RequiresTuning{Optional: s} }
	tests := []struct {
		name          string
		parent, child manifest.RequiresTuning
		want          []string
	}{
		{"union", opt("a"), opt("b"), []string{"a", "b"}},
		{"dedupe", opt("a"), opt("a"), []string{"a"}},
		{"erase-everything-older", opt("a", "b"), opt(":", "c"), []string{"c"}},
		{"erase-requirement", opt("vault:one", "vault:two"), opt("vault:", "vault:three"), []string{"vault:three"}},
		{"plain-superseded-by-fine-grained", opt("vault"), opt("vault:x"), []string{"vault:x"}},
		// regression: `:component` used to store ":component" and compare against "component", never matching
		{"erase-component", opt("vault:app", "helm:app", "helm:other"), opt(":app"), []string{"helm:other"}},
		{"erase-component-keeps-newer", opt("vault:app"), opt(":app", "helm:app"), []string{"helm:app"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeRequiresTuning(tt.parent, tt.child)
			assert.ElementsMatch(t, tt.want, got.Optional)
		})
	}
}

func TestMergeOutputsAndAnnotations(t *testing.T) {
	parent := []manifest.Output{{Name: "a", Value: "1", Brief: "pa"}, {Name: "b", Value: "2"}}
	child := []manifest.Output{{Name: "a", Brief: "ca"}, {Name: "c", Value: "3"}}
	got := mergeOutputs(parent, child)
	require.Len(t, got, 3)
	assert.Equal(t, "1", got[0].Value, "empty child value keeps parent")
	assert.Equal(t, "ca", got[0].Brief)
	assert.Equal(t, "c", got[2].Name)
	assert.Len(t, parent, 2, "parent must not be mutated")

	assert.Nil(t, mergeAnnotations(nil, nil))
	assert.Equal(t, map[string]string{"k": "c", "p": "p"},
		mergeAnnotations(map[string]string{"k": "p", "p": "p"}, map[string]string{"k": "c"}))
}

func TestMergeComponentsRefsChildOverridesParent(t *testing.T) {
	parent := []manifest.ComponentRef{
		{Name: "a", Source: manifest.SourceLocation{Dir: "comp/a"}},
		{Name: "b", Source: manifest.SourceLocation{Dir: "comp/b"}},
	}
	child := []manifest.ComponentRef{{Name: "b", Source: manifest.SourceLocation{Dir: "my/b"}}, {Name: "c"}}
	got := mergeComponentsRefs("/parent", "/parent", parent, child)
	require.Len(t, got, 3)
	assert.Equal(t, "/parent/comp/a", got[0].Source.Dir, "parent dirs are rebased")
	assert.Equal(t, "my/b", got[1].Source.Dir, "child wins and keeps its own dir")
	assert.Equal(t, "c", got[2].Name)
}

func TestConnectRequires(t *testing.T) {
	comps := []manifest.Manifest{
		{Meta: manifest.Metadata{Name: "net"}, Provides: []string{"vpc"}, Requires: []string{"aws"}},
		{Meta: manifest.Metadata{Name: "k8s"}, Provides: []string{"kubernetes"}, Requires: []string{"vpc"}},
		{Meta: manifest.Metadata{Name: "app"}, Requires: []string{"kubectl", "postgresql", "vpc"}},
		{Meta: manifest.Metadata{Name: "early"}, Requires: []string{"later"}},
		{Meta: manifest.Metadata{Name: "late"}, Provides: []string{"later"}},
	}
	order := []string{"net", "k8s", "app", "early", "late"}
	got := connectRequires("parent", []string{"dns"}, []string{"dns", "stackreq"}, comps, order)
	// vpc and kubectl are provided upstream; `kubernetes` implies `kubectl`;
	// a requirement provided only by a *later* component stays unsatisfied
	assert.Equal(t, []string{"aws", "later", "postgresql", "stackreq"}, got)
}

func TestConnectProvidesHelpers(t *testing.T) {
	assert.Equal(t, []string{"kubernetes", "x"},
		connectExplicitProvides([]string{"kubernetes", "x", "y"}, []string{"kubernetes", "y"}),
		"environment-provided requirements are never satisfied by explicit platform provides")
	assert.Equal(t, []string{"aws", "z", "w"},
		connectStateProvides([]string{"aws", "y", "z", "w"},
			map[string][]string{"aws": {"x"}, "y": {"comp"}, "w": {"*environment*"}}),
		"state providers satisfy a requirement unless provided by `*environment*`")
}

func TestMergeProvides(t *testing.T) {
	got := mergeProvides("parent", []string{"p2", "p1"}, []string{"s"},
		[]manifest.Manifest{{Meta: manifest.Metadata{Name: "c"}, Provides: []string{"p1", "c1"}}})
	assert.Equal(t, []string{"c1", "p1", "p2", "s"}, got, "sorted and unique")
}

func TestMergeParametersPrecedenceAndFanOut(t *testing.T) {
	compParams := []manifest.Parameter{
		{Name: "user.p", Component: "c1", Kind: "user", Brief: "from component"},
		{Name: "tech.p", Component: "c1", Kind: "tech", Value: "ignored"}, // not propagated to stack level
	}
	stackParams := []manifest.Parameter{
		{Name: "user.p", Value: "stack"},
		{Name: "extra", Value: "e"},
	}
	paramsFile := []manifest.Parameter{
		{Name: "user.p", Component: "c1", Value: "specific"},
		{Name: "extra", Value: "e2"},
	}
	got, err := mergeParameters([][]manifest.Parameter{compParams, stackParams, paramsFile}, nil,
		[]string{"c1"}, 1, false)
	require.NoError(t, err)
	byQ := map[string]manifest.Parameter{}
	for _, p := range got {
		byQ[p.QName()] = p
	}
	assert.NotContains(t, byQ, "tech.p|c1")
	assert.Equal(t, "specific", byQ["user.p|c1"].Value, "later file wins for component-qualified")
	assert.Equal(t, "from component", byQ["user.p|c1"].Brief, "metadata is merged")
	assert.Equal(t, "stack", byQ["user.p"].Value)
	assert.Equal(t, "e2", byQ["extra"].Value)
	// output must be sorted for reproducible elaborate files
	for i := 1; i < len(got); i++ {
		assert.Less(t, got[i-1].QName(), got[i].QName())
	}
}

func TestMergeParameterFromEnvOverrideAndEmpty(t *testing.T) {
	base := manifest.Parameter{Name: "p", Kind: "user", FromEnv: "PE", Empty: "allow"}
	over := manifest.Parameter{Name: "p"}
	got, err := mergeParameter(base, over, map[string]string{"PE": "from-override"})
	require.NoError(t, err)
	assert.Equal(t, "from-override", got.Value)
	assert.Equal(t, "", got.Empty, "value present -> empty:allow dropped")
	got, err = mergeParameter(base, over, nil)
	require.NoError(t, err)
	assert.Equal(t, "allow", got.Empty)
	assert.Equal(t, "user", got.Kind)
}

func TestApplicationBecomesComponent(t *testing.T) {
	stack := &manifest.Manifest{
		Kind: "application",
		Meta: manifest.Metadata{Name: "myapp:1.0"},
		Lifecycle: manifest.Lifecycle{
			Order: []string{"infra"},
		},
		Outputs: []manifest.Output{
			{Name: "url", Value: "https://${dns.domain}"},
			{Name: "ref", Value: "${other:out}"},
		},
		Parameters: []manifest.Parameter{{Name: "dns.domain", Env: "DOM"}, {Name: "other", Component: "infra"}},
	}
	comps := transformApplicationIntoComponent(stack, nil)
	require.Len(t, comps, 1)
	assert.Equal(t, "myapp", comps[0].Meta.Name, "version is stripped")
	assert.Equal(t, []string{"infra", "myapp"}, stack.Lifecycle.Order)
	assert.Equal(t, "${myapp:url}", stack.Outputs[0].Value)
	require.Len(t, comps[0].Parameters, 1, "only parameters not bound to other components")
	assert.Equal(t, "DOM", comps[0].Parameters[0].Env)
	assert.Equal(t, "", stack.Parameters[0].Env, "env moves to the component")
}

func TestPrepareComponentRenames(t *testing.T) {
	// regression: map was returned empty, so `--rename` never renamed anything
	got, err := prepareComponentRenames([]string{"a:b", "c:d"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "b", "c": "d"}, got)
}

func TestUnbundleTransformIsDeterministic(t *testing.T) {
	backups := map[string]state.ComponentBackup{
		"zeta":  {Status: "success", Outputs: []parameters.CapturedOutput{{Name: "o", Value: "1"}}},
		"alpha": {Status: "success", Outputs: []parameters.CapturedOutput{{Name: "o", Value: "2"}, {Name: "p", Value: "3"}}},
	}
	for i := 0; i < 20; i++ {
		got := transformBackupsToParameters(backups)
		require.Len(t, got.Parameters, 3)
		assert.Equal(t, "alpha", got.Parameters[0].Component)
		assert.Equal(t, "zeta", got.Parameters[2].Component)
	}
}

func TestSelectBackupsPrefersLastSuccessful(t *testing.T) {
	all := map[string][]state.ComponentBackup{
		"a": {{Status: "success", Source: "s1"}, {Status: "success", Source: "s2"}, {Status: "error", Source: "s3"}},
		"b": {{Status: "error"}},
	}
	got := selectBackups(all)
	assert.Equal(t, "s2", got["a"].Source)
	assert.NotContains(t, got, "b")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func readElaborated(t *testing.T, path string) (manifest.Manifest, map[string]manifest.Manifest) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	docs := splitDocs(string(data))
	require.NotEmpty(t, docs)
	var stack manifest.Manifest
	require.NoError(t, yaml.Unmarshal([]byte(docs[0]), &stack))
	comps := map[string]manifest.Manifest{}
	for _, d := range docs[1:] {
		var c manifest.Manifest
		require.NoError(t, yaml.Unmarshal([]byte(d), &c))
		comps[c.Meta.Name] = c
	}
	return stack, comps
}

func splitDocs(s string) []string {
	var out []string
	cur := ""
	for _, line := range splitLines(s) {
		if line == "---" {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		cur += line + "\n"
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

func component(name, requires, provides string) string {
	return "version: 1\nkind: component\nmeta:\n  name: " + name + "\nrequires: [" + requires + "]\nprovides: [" + provides +
		"]\nparameters:\n- name: size\n  value: small\n- name: dns.domain\n  kind: user\noutputs:\n- name: " + name + ".password\n"
}

func TestElaborateFromStackEndToEnd(t *testing.T) {
	dir := t.TempDir()
	// parent stack: net -> db ; child adds app and overrides parameter + output
	writeFile(t, filepath.Join(dir, "parent", "hub.yaml"), `version: 1
kind: stack
meta:
  name: parent
components:
- name: net
  source: {dir: comp/net}
- name: db
  source: {dir: comp/db}
lifecycle:
  order: [net, db]
parameters:
- name: dns.domain
  value: parent.example.com
- name: parent.only
  value: p
outputs:
- name: db.host
`)
	writeFile(t, filepath.Join(dir, "parent", "comp", "net", "hub-component.yaml"), component("net", "aws", "vpc"))
	writeFile(t, filepath.Join(dir, "parent", "comp", "db", "hub-component.yaml"), component("db", "vpc", "postgresql"))
	writeFile(t, filepath.Join(dir, "parent", "params.yaml"), "parameters:\n- name: size\n  component: db\n  value: large\n")

	writeFile(t, filepath.Join(dir, "child", "hub.yaml"), `version: 1
kind: stack
meta:
  name: child
  fromStack: `+filepath.Join(dir, "parent")+`
components:
- name: app
  source: {dir: comp/app}
lifecycle:
  order: [app]
parameters:
- name: dns.domain
  value: child.example.com
outputs:
- name: app.password
`)
	writeFile(t, filepath.Join(dir, "child", "comp", "app", "hub-component.yaml"), component("app", "postgresql, kubectl", ""))

	out := filepath.Join(dir, "child", "hub.yaml.elaborate")
	require.NoError(t, Elaborate(filepath.Join(dir, "child", "hub.yaml"), nil, "", "", nil, false, []string{out}, ""))

	stack, comps := readElaborated(t, out)
	assert.Equal(t, "child", stack.Meta.Name)
	assert.Empty(t, stack.Meta.FromStack, "fromStack is resolved away")
	assert.Equal(t, []string{"net", "db", "app"}, stack.Lifecycle.Order)
	assert.Equal(t, []string{"net", "db", "app"}, manifest.ComponentsNamesFromRefs(stack.Components))
	assert.Len(t, comps, 3)
	// `postgresql` and `vpc` are satisfied inside the stack; `aws` and `kubectl` need an environment
	assert.ElementsMatch(t, []string{"aws", "kubectl"}, stack.Requires)
	assert.ElementsMatch(t, []string{"postgresql", "vpc"}, stack.Provides)

	byQ := map[string]manifest.Parameter{}
	for _, p := range stack.Parameters {
		byQ[p.QName()] = p
	}
	assert.Equal(t, "child.example.com", byQ["dns.domain"].Value, "child overrides parent")
	assert.Equal(t, "p", byQ["parent.only"].Value, "parent parameters are inherited")
	assert.Equal(t, "large", byQ["size|db"].Value, "parent params.yaml is applied to parent components")
	assert.NotContains(t, byQ, "size", "tech parameters stay on component level")

	outs := map[string]bool{}
	for _, o := range stack.Outputs {
		outs[o.Name] = true
	}
	assert.True(t, outs["db.host"] && outs["app.password"], "outputs are merged")
	for _, o := range stack.Outputs {
		if o.Name == "app.password" {
			assert.Equal(t, "secret", o.Kind, "secret-looking outputs are marked")
		}
	}
	for _, c := range comps {
		assert.Equal(t, []string{"deploy", "undeploy"}, c.Lifecycle.Verbs, "default verbs")
	}
}

func TestElaborateIsReproducible(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "hub.yaml"), `version: 1
kind: stack
meta:
  name: s
components:
- name: a
  source: {dir: a}
- name: b
  source: {dir: b}
  depends: [a]
parameters:
- name: z
  value: 1
- name: y
  value: 2
`)
	writeFile(t, filepath.Join(dir, "a", "hub-component.yaml"), component("a", "", "x"))
	writeFile(t, filepath.Join(dir, "b", "hub-component.yaml"), component("b", "x", ""))
	var first []byte
	for i := 0; i < 5; i++ {
		out := filepath.Join(dir, "hub.yaml.elaborate")
		_ = os.Remove(out)
		require.NoError(t, Elaborate(filepath.Join(dir, "hub.yaml"), nil, "", "", nil, false, []string{out}, ""))
		data, err := os.ReadFile(out)
		require.NoError(t, err)
		if first == nil {
			first = data
		} else {
			assert.Equal(t, string(first), string(data))
		}
	}
	stack, _ := readElaborated(t, filepath.Join(dir, "hub.yaml.elaborate"))
	assert.Equal(t, []string{"a", "b"}, stack.Lifecycle.Order, "depends drives generated order")
	assert.Empty(t, stack.Requires)
}
