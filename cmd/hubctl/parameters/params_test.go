package parameters

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
)

func TestFindValuePrecedence(t *testing.T) {
	kv := map[string]interface{}{
		"x":        "plain",
		"x|comp":   "qualified",
		"dep:x":    "from-dep",
		"other:x":  "from-other",
		"only.dep": "no",
		"dep:only": "dep-only",
	}
	tests := []struct {
		name, comp string
		depends    []string
		key        string
		want       interface{}
		exist      bool
	}{
		{"component-qualified-parameter-wins", "comp", []string{"dep"}, "x", "qualified", true},
		{"depends-output-before-plain", "nocomp", []string{"dep"}, "x", "from-dep", true},
		{"first-depends-wins", "nocomp", []string{"other", "dep"}, "x", "from-other", true},
		{"plain-fallback", "", nil, "x", "plain", true},
		{"depends-only", "", []string{"dep"}, "only", "dep-only", true},
		{"unknown", "comp", []string{"dep"}, "nope", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := FindValue(tt.key, tt.comp, tt.depends, kv)
			assert.Equal(t, tt.exist, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestStripCurlyAndRegexp(t *testing.T) {
	cases := map[string][]string{
		"a ${x.y} b ${z}":                     {"${x.y}", "${z}"},
		"#{a + b}":                            {"#{a + b}"},
		`#{m == {"k": "v"} ? "y" : "n"} ${v}`: {`#{m == {"k": "v"} ? "y" : "n"}`, "${v}"},
		"no substitutions $ { } #":            nil,
		"${a}${b}":                            {"${a}", "${b}"},
		"literal $${not}":                     {"${not}"},
		"unterminated ${abc":                  nil,
	}
	for in, want := range cases {
		assert.Equal(t, want, CurlyReplacement.FindAllString(in, -1), in)
	}
	expr, isCel := StripCurly("#{a}")
	assert.Equal(t, "a", expr)
	assert.True(t, isCel)
	expr, isCel = StripCurly("${a.b}")
	assert.Equal(t, "a.b", expr)
	assert.False(t, isCel)
	assert.True(t, RequireExpansion("x ${a}"))
	assert.True(t, RequireExpansion("#{1}"))
	assert.False(t, RequireExpansion("plain"))
	assert.False(t, RequireExpansion(42))
}

func TestLockParametersAskExpandAndLinks(t *testing.T) {
	asked := []string{}
	ask := func(p manifest.Parameter) (interface{}, error) {
		asked = append(asked, p.Name)
		if p.Name == "fail" {
			return "(error)", errors.New("boom")
		}
		return "asked-" + p.Name, nil
	}
	in := []manifest.Parameter{
		{Name: "dns.domain", Kind: "user"},                         // asked
		{Name: "have", Kind: "user", Value: "preset"},              // not asked
		{Name: "fail", Kind: "user"},                               // ask error propagates
		{Name: "url", Value: "https://${dns.domain}/${have}"},      // expanded from asked + preset
		{Name: "later", Value: "${defined.after}"},                 // forward reference works
		{Name: "defined.after", Value: "ok"},                       //
		{Name: "extra.ref", Value: "${hub.stackName}"},             // extra values
		{Name: "lnk", Kind: "link", Value: "${must.stay.curly}"},   // links are not expanded
		{Name: "cel", Value: "#{have + '-' + dns.domain}"},         // CEL
		{Name: "comp.p", Component: "c1", Value: "${dns.domain}!"}, // component-scoped key
	}
	locked, errs := LockParameters(in, []manifest.Parameter{{Name: "hub.stackName", Value: "stk"}}, ask)

	assert.Equal(t, []string{"dns.domain", "fail"}, asked)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Error(), "boom")
	assert.Equal(t, "https://asked-dns.domain/preset", locked["url"].Value)
	assert.Equal(t, "ok", locked["later"].Value)
	assert.Equal(t, "stk", locked["extra.ref"].Value)
	assert.Equal(t, "${must.stay.curly}", locked["lnk"].Value)
	assert.Equal(t, "preset-asked-dns.domain", locked["cel"].Value)
	assert.Equal(t, "asked-dns.domain!", locked["comp.p|c1"].Value)
	assert.Contains(t, ParametersWithoutLinks(locked), "url")
	assert.NotContains(t, ParametersWithoutLinks(locked), "lnk", "unexpanded links are filtered out")
}

func TestLockParametersUnknownReferenceAndLoop(t *testing.T) {
	_, errs := LockParameters([]manifest.Parameter{
		{Name: "a", Value: "${missing}"},
		{Name: "l1", Value: "${l2}"},
		{Name: "l2", Value: "${l1}"},
	}, nil, func(manifest.Parameter) (interface{}, error) { return nil, nil })
	require.NotEmpty(t, errs)
	joined := ""
	for _, e := range errs {
		joined += e.Error() + "\n"
	}
	assert.Contains(t, joined, "unknown substitution `missing`")
	assert.Contains(t, joined, "loop")
}

func TestExpandParameterNonStringValue(t *testing.T) {
	p := manifest.Parameter{Name: "n", Value: 5}
	errs := ExpandParameter(&p, nil, map[string]interface{}{})
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Error(), "not a string")
}

func TestExpandParameterNonStringSubstitution(t *testing.T) {
	kv := map[string]interface{}{"port": 8080, "flag": true, "nil": nil}
	p := manifest.Parameter{Name: "p", Value: "${port}-${flag}-[${nil}]"}
	errs := ExpandParameter(&p, nil, kv)
	require.Empty(t, errs)
	assert.Equal(t, "8080-true-[]", p.Value)
}

func TestExpandParametersErrorsAndDefaults(t *testing.T) {
	stack := LockedParameters{"known": {Name: "known", Value: "k"}}
	expanded, errs := ExpandParametersOrdered("c", "", nil, stack, nil, []manifest.Parameter{
		{Name: "known"},
		{Name: "dflt", Default: "d"},
		{Name: "val", Value: "v-${known}"},
		{Name: "missing"},
		{Name: "user.missing", Kind: "user"},
	})
	byName := map[string]interface{}{}
	for _, p := range expanded {
		byName[p.Name] = p.Value
	}
	assert.Equal(t, "c", byName["hub.componentName"])
	assert.Equal(t, "k", byName["known"])
	assert.Equal(t, "d", byName["dflt"])
	assert.Equal(t, "v-k", byName["val"])
	assert.Equal(t, "(unknown)", byName["missing"])
	assert.Len(t, errs, 2, "one error per unresolved parameter")
}

func TestExpandParametersSeesEarlierSiblings(t *testing.T) {
	expanded, errs := ExpandParametersOrdered("c", "", nil, LockedParameters{}, nil, []manifest.Parameter{
		{Name: "first", Value: "1"},
		{Name: "second", Value: "${first}+1"},
	})
	require.Empty(t, errs)
	assert.Equal(t, "1+1", expanded[2].Value)
}

func TestExpandParametersDependsPrefersListedComponent(t *testing.T) {
	outputs := []CapturedOutput{
		{Component: "a", Name: "host", Value: "a.host"},
		{Component: "b", Name: "host", Value: "b.host"},
	}
	// plain `host` is last-wins by order (b); explicit depends re-prioritizes
	kv := ParametersAndOutputsKVWithDependsList(nil, outputs, []string{"a"})
	assert.Equal(t, "a.host", kv["host"])
	assert.Equal(t, "b.host", kv["b:host"])
	kv = ParametersAndOutputsKVWithDependsList(nil, outputs, []string{"a", "b"})
	assert.Equal(t, "a.host", kv["host"], "depends[0] has highest priority")
	kv = ParametersAndOutputsKVWithDependsList(nil, outputs, nil)
	assert.Equal(t, "b.host", kv["host"])
}

func TestSortedOutputsAreDeterministic(t *testing.T) {
	outs := CapturedOutputs{}
	for _, c := range []string{"z", "m", "a", "q"} {
		MergeOutput(outs, CapturedOutput{Component: c, Name: "host", Value: c})
	}
	for i := 0; i < 30; i++ {
		kv := OutputsKV(outs)
		assert.Equal(t, "z", kv["host"], "unqualified name resolves to the last output in sorted order")
	}
	assert.Nil(t, SortedOutputsList(nil))
}

func TestExpandRequestedOutputs(t *testing.T) {
	params := LockedParameters{"stack.p": {Name: "stack.p", Value: "pv"}}
	outs := []CapturedOutput{
		{Component: "db", Name: "host", Value: "db.local", Kind: "secret", Brief: "DB"},
		{Component: "web", Name: "url", Value: "http://x"},
	}
	req := []manifest.Output{
		{Name: "db:host"}, // component output, propagates kind & brief
		{Name: "url"},     // implicit ${url}
		{Name: "combo", Value: "${host}:${stack.p}"},   // output + parameter
		{Name: "literal", Value: "const"},              //
		{Name: "absent", Value: "${nothing}"},          // dropped
		{Name: "web:nothing"},                          // dropped
		{Name: "cel", Value: "#{1 + 1}"},               // CEL unsupported
		{Name: "partial", Value: "${host}-${nothing}"}, // dropped: not every substitution found
	}
	got := ExpandRequestedOutputsFromList(params, outs, req, false)
	byName := map[string]ExpandedOutput{}
	for _, o := range got {
		byName[o.Name] = o
	}
	assert.Equal(t, "db.local", byName["db:host"].Value)
	assert.Equal(t, "secret", byName["db:host"].Kind)
	assert.Equal(t, "DB", byName["db:host"].Brief)
	assert.Equal(t, "http://x", byName["url"].Value)
	assert.Equal(t, "db.local:pv", byName["combo"].Value)
	assert.Equal(t, "const", byName["literal"].Value)
	assert.NotContains(t, byName, "absent")
	assert.NotContains(t, byName, "web:nothing")
	assert.NotContains(t, byName, "partial")
	assert.NotContains(t, byName, "cel", "CEL in stack outputs is unsupported and dropped")
}

func TestMergeParametersDoesNotMutateInput(t *testing.T) {
	base := LockedParameters{"a": {Name: "a", Value: "1"}}
	merged := MergeParameters(base, []LockedParameter{{Name: "a", Value: "2"}, {Name: "b", Component: "c", Value: "3"}})
	assert.Equal(t, "1", base["a"].Value)
	assert.Equal(t, "2", merged["a"].Value)
	assert.Equal(t, "3", merged["b|c"].Value)
	assert.Len(t, ParametersFromList([]LockedParameter{{Name: "x"}}, []LockedParameter{{Name: "x", Value: "v"}}), 1)
}

func TestQualifiedNames(t *testing.T) {
	assert.Equal(t, "p", parameterQualifiedName("p", ""))
	assert.Equal(t, "p|c", parameterQualifiedName("p", "c"))
	assert.Equal(t, "o", OutputQualifiedName("o", ""))
	assert.Equal(t, "c:o", OutputQualifiedName("o", "c"))
	p := LockedParameter{Name: "p", Component: "c"}
	assert.Equal(t, "p|c", p.QName())
}

func TestCelEvalErrors(t *testing.T) {
	got, err := CelEval("1 +", "", nil, nil)
	assert.Error(t, err)
	assert.Equal(t, "(parse error)", got)
	got, err = CelEval("undefined.name", "", nil, map[string]interface{}{})
	assert.Error(t, err)
	assert.Equal(t, "(eval error)", got)
	got, err = CelEval("[1,2].size() == 2", "", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "true", got)
}
