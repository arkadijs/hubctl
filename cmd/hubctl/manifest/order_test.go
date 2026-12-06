package manifest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func refs(spec map[string][]string, names ...string) []ComponentRef {
	out := make([]ComponentRef, 0, len(names))
	for _, n := range names {
		out = append(out, ComponentRef{Name: n, Depends: spec[n]})
	}
	return out
}

func TestGenerateLifecycleOrderDepends(t *testing.T) {
	tests := []struct {
		name    string
		deps    map[string][]string
		list    []string
		want    []string
		wantErr string
	}{
		{name: "no-deps-keeps-declaration-order", list: []string{"c", "a", "b"}, want: []string{"c", "a", "b"}},
		{name: "dependency-first", deps: map[string][]string{"app": {"db"}}, list: []string{"app", "db"}, want: []string{"db", "app"}},
		{name: "transitive", deps: map[string][]string{"a": {"b"}, "b": {"c"}}, list: []string{"a", "b", "c"}, want: []string{"c", "b", "a"}},
		{name: "diamond", deps: map[string][]string{"top": {"l", "r"}, "l": {"base"}, "r": {"base"}},
			list: []string{"top", "l", "r", "base"}, want: []string{"base", "l", "r", "top"}},
		{name: "self-cycle", deps: map[string][]string{"a": {"a"}}, list: []string{"a"}, wantErr: "cycle"},
		{name: "two-cycle", deps: map[string][]string{"a": {"b"}, "b": {"a"}}, list: []string{"a", "b"}, wantErr: "cycle"},
		// regression: cycles longer than two used to recurse until stack overflow
		{name: "three-cycle", deps: map[string][]string{"a": {"b"}, "b": {"c"}, "c": {"a"}}, list: []string{"a", "b", "c"}, wantErr: "cycle"},
		{name: "four-cycle-behind-entry", deps: map[string][]string{"x": {"a"}, "a": {"b"}, "b": {"c"}, "c": {"d"}, "d": {"b"}},
			list: []string{"x", "a", "b", "c", "d"}, wantErr: "cycle"},
		{name: "undefined", deps: map[string][]string{"a": {"ghost"}}, list: []string{"a"}, wantErr: "ghost"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &Manifest{Components: refs(tt.deps, tt.list...)}
			order, err := GenerateLifecycleOrder(m)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				assert.Nil(t, order)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, order)
		})
	}
}

func TestGenerateLifecycleOrderExplicitIsKept(t *testing.T) {
	m := &Manifest{
		Components: refs(map[string][]string{"a": {"b"}}, "a", "b"),
		Lifecycle:  Lifecycle{Order: []string{"a", "b"}},
	}
	order, err := GenerateLifecycleOrder(m)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, order, "explicit lifecycle.order wins over depends")
}

func TestFlattenParameters(t *testing.T) {
	in := []Parameter{
		{Name: "dns", Kind: "user", Empty: "allow", Parameters: []Parameter{
			{Name: "domain", Value: "x.io"},
			{Name: "name", Kind: "tech", Parameters: []Parameter{{Name: "leaf", Component: "c1"}}},
		}},
		{Name: "plain", Value: 1},
	}
	got := FlattenParameters(in, "test")
	require.Len(t, got, 3)
	assert.Equal(t, "dns.domain", got[0].Name)
	assert.Equal(t, "user", got[0].Kind, "kind is inherited from group")
	assert.Equal(t, "allow", got[0].Empty)
	assert.Equal(t, "dns.name.leaf", got[1].Name)
	assert.Equal(t, "tech", got[1].Kind, "inner kind wins")
	assert.Equal(t, "c1", got[1].Component)
	assert.Equal(t, "plain", got[2].Name)
	assert.Equal(t, "", got[2].Kind)
	assert.Equal(t, "dns.domain|c", ParameterQualifiedName("dns.domain", "c"))
}

func TestComponentSourceDirFromRef(t *testing.T) {
	ref := ComponentRef{Name: "c", Source: SourceLocation{Dir: "comp/c"}}
	dir := func(ref *ComponentRef) string {
		d, err := ComponentSourceDirFromRef(ref, "/stack", "/base")
		require.NoError(t, err)
		return d
	}
	assert.Equal(t, "/stack/comp/c", dir(&ref))
	ref.Source.Dir = "/abs/c"
	assert.Equal(t, "/abs/c", dir(&ref))
	ref = ComponentRef{Name: "g", Source: SourceLocation{Git: Git{Remote: "https://x/y.git", SubDir: "sub"}}}
	assert.Equal(t, "/base/g/sub", dir(&ref))
	ref = ComponentRef{Name: "g", Source: SourceLocation{Git: Git{Remote: "https://x/y.git", LocalDir: "loc", SubDir: "sub"}}}
	assert.Equal(t, "/base/loc/sub", dir(&ref))

	// previously log.Fatal: now an error
	_, err := ComponentSourceDirFromRef(&ComponentRef{Name: "nowhere"}, "/stack", "/base")
	assert.ErrorContains(t, err, "No source directory set for component `nowhere`")
}

func TestValidateAcceptsNumbersAndEmptyLists(t *testing.T) {
	doc := []byte("version: 1\nkind: stack\nmeta:\n  name: s\ncomponents: []\nparameters:\n- name: n\n  value: 5\n")
	assert.NoError(t, validate("t", doc))
}
