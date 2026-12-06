package state

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
)

func TestMigrateStateFiles_BackupKeepsExistingBakWhenSourceIsV1Again(t *testing.T) {
	path := writeStateFile(t, v1State())
	first, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path+".v1.bak", first, 0600))

	// an old tool wrote a different v1 state afterwards
	other := v1State()
	other.StackParameters = append(other.StackParameters, parameters.LockedParameter{Name: "late", Value: "1"})
	newer := writeStateFile(t, other)
	raw, err := os.ReadFile(newer)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0600))

	_, err = MigrateStateFiles(nil, []string{path}, nil, MigrateOptions{}, false, true)
	require.NoError(t, err)
	assert.Equal(t, CurrentStateVersion, readStateFile(t, path).Version)
	bak, err := os.ReadFile(path + ".v1.bak")
	require.NoError(t, err)
	assert.Equal(t, first, bak, "existing .v1.bak must never be overwritten")
}
