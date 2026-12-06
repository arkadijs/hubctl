package initialize

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInitStackAndComponentWriteTemplates(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my-project") // created by init
	require.NoError(t, InitStack(dir))
	require.NoError(t, InitComponent(dir))
	for _, f := range []string{"hub.yaml", "hub-component.yaml"} {
		data, err := os.ReadFile(filepath.Join(dir, f))
		require.NoError(t, err)
		assert.NotContains(t, string(data), "${project}", f)
		assert.True(t, strings.Contains(string(data), "my-project"), "%s mentions project name", f)
	}
}
