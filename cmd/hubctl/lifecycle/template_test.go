// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestFormatSubdomain(t *testing.T) {
	result, err := formatSubdomain("")
	require.NoError(t, err)
	assert.Equal(t, "", result)

	result, err = formatSubdomain("a")
	require.NoError(t, err)
	assert.Equal(t, "a", result)

	result, err = formatSubdomain("a b")
	require.NoError(t, err)
	assert.Equal(t, "a-b", result)

	result, err = formatSubdomain("A B  c")
	require.NoError(t, err)
	assert.Equal(t, "a-b-c", result)

	result, err = formatSubdomain("--a b c--")
	require.NoError(t, err)
	assert.Equal(t, "a-b-c", result)

	result, err = formatSubdomain("12a3 b c4")
	require.NoError(t, err)
	assert.Equal(t, "a3-b-c4", result)

	result, err = formatSubdomain("a b c", 3)
	require.NoError(t, err)
	assert.Equal(t, "a-b", result)

	result, err = formatSubdomain("a b c", "3")
	require.NoError(t, err)
	assert.Equal(t, "a-b", result)

	result, err = formatSubdomain("a b c", 3, "_")
	require.NoError(t, err)
	assert.Equal(t, "a_b", result)
}

func TestUnquote(t *testing.T) {
	result, err := unquote(`"test"`)
	require.NoError(t, err)
	assert.Equal(t, "test", result)

	result, err = unquote(`'test'`)
	require.NoError(t, err)
	assert.Equal(t, "test", result)

	result, err = unquote(`"a'b"`)
	require.NoError(t, err)
	assert.Equal(t, "a'b", result)

	_, err = unquote("unterminated")
	assert.Error(t, err)
}

func TestProcessGo(t *testing.T) {
	tests := []struct {
		name    string
		content string
		kv      map[string]interface{}
		want    string
	}{
		{"split", `{{range (.a | split " ")}}{{.}}{{end}}`, map[string]interface{}{"a": "a b c d"}, `abcd`},
		{"join", `{{.a | join ","}}`, map[string]interface{}{"a": []string{"a", "b", "c", "d"}}, `a,b,c,d`},
		{"compact", `{{.a | compact | join ""}}`, map[string]interface{}{"a": []string{"a", "", "b", "", "c", "d", ""}}, `abcd`},
		{"first", `{{.a | first}}`, map[string]interface{}{"a": []string{"a", "b", "c", "d"}}, `a`},
		{"formatSubdomain", `{{.a | formatSubdomain}}`, map[string]interface{}{"a": "1a.b_c_d+2--3?"}, `a-b-c-d-2-3`},
		{"unquote", `{{.a | unquote}}`, map[string]interface{}{"a": `"test"`}, `test`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := processGo(tt.content, "test.gotemplate", "test-component", tt.kv)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestProcessReplacement(t *testing.T) {
	tests := []struct {
		name    string
		content string
		kv      map[string]interface{}
		want    string
	}{
		{"pipe base64", `${a|base64}`, map[string]interface{}{"a": "hubctl"}, `aHViY3Rs`},
		{"slash base64", `${a/base64}`, map[string]interface{}{"a": "hubctl"}, `aHViY3Rs`},
		{"unbase64", `${a|unbase64}`, map[string]interface{}{"a": "aHViY3Rs"}, `hubctl`},
		{"json", `${a|json}`, map[string]interface{}{"a": map[string]string{"a": "1", "b": "2"}}, `{"a":"1","b":"2"}`},
		{"yaml", `${a|yaml}`, map[string]interface{}{"a": map[string]string{"a": "1"}}, "a: \"1\""},
		{"first", `${a|first}`, map[string]interface{}{"a": "a b c"}, `a`},
		{"parseURL", `${a|parseURL}`, map[string]interface{}{"a": "https://example.com"}, `https://example.com:443`},
		{"isSecure", `${a|isSecure}`, map[string]interface{}{"a": "https://example.com"}, `true`},
		{"insecure", `${a|insecure}`, map[string]interface{}{"a": "https://example.com"}, `false`},
		{"hostname", `${a|hostname}`, map[string]interface{}{"a": "https://example.com:8443/path"}, `example.com`},
		{"port", `${a|port}`, map[string]interface{}{"a": "https://example.com"}, `443`},
		{"scheme", `${a|scheme}`, map[string]interface{}{"a": "https://example.com"}, `https`},
		{"qualified param preserved", `${a|comp1}`, map[string]interface{}{"a|comp1": "scoped-val"}, `scoped-val`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, errs := processReplacement(tt.content, "test.template", "test-component", nil, tt.kv, curlyReplacement, stripCurly)
			require.Empty(t, errs)
			assert.Equal(t, tt.want, got)
		})
	}

	got, errs := processReplacement(`${pw/bcrypt}`, "test.template", "test-component", nil, map[string]interface{}{"pw": "s3cr3t"}, curlyReplacement, stripCurly)
	require.Empty(t, errs)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(got), []byte("s3cr3t")))
}
