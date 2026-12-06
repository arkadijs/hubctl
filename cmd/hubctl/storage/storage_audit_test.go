package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setFlags(t *testing.T, compressed, encrypted bool) {
	t.Helper()
	oc, oe := config.Compressed, config.Encrypted
	t.Cleanup(func() { config.Compressed, config.Encrypted = oc, oe })
	config.Compressed, config.Encrypted = compressed, encrypted
}

// Regression: once one target failed, later successful targets were not counted as written,
// so a state that landed on the second file was reported as "not written at all".
func TestWriteReportsSuccessAfterEarlierFailure(t *testing.T) {
	setFlags(t, false, false)
	dir := t.TempDir()
	bad := filepath.Join(dir, "no-such-dir", "state")
	good := filepath.Join(dir, "state")
	files := &Files{Kind: "state", Files: []File{
		{Kind: "fs", Path: bad},
		{Kind: "fs", Path: good},
	}}
	written, errs := Write([]byte("hello"), files)
	assert.True(t, written)
	assert.Len(t, errs, 1)
	b, err := os.ReadFile(good)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(b))
}

func TestWriteAllTargetsFail(t *testing.T) {
	setFlags(t, false, false)
	dir := t.TempDir()
	files := &Files{Kind: "state", Files: []File{
		{Kind: "fs", Path: filepath.Join(dir, "x", "a")},
		{Kind: "fs", Path: filepath.Join(dir, "y", "b")},
	}}
	written, errs := Write([]byte("hello"), files)
	assert.False(t, written)
	assert.Len(t, errs, 2)
}

func TestWriteReadRoundTripCompressed(t *testing.T) {
	setFlags(t, true, false)
	path := filepath.Join(t.TempDir(), "hub.yaml.state")
	files, errs := Check([]string{path}, "state")
	require.Empty(t, errs)
	payload := []byte("kind: state\nversion: 2\n")
	written, errs := Write(payload, files)
	require.True(t, written)
	require.Empty(t, errs)

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotEqual(t, payload, raw, "file on disk must be gzip")

	files, errs = Check([]string{path}, "state")
	require.Empty(t, errs)
	got, from, err := Read(files)
	require.NoError(t, err)
	assert.Equal(t, path, from)
	assert.Equal(t, payload, got)
}

func TestReadCorruptGzipFails(t *testing.T) {
	setFlags(t, false, false)
	path := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.WriteFile(path, []byte{0x1f, 0x8b, 0x08, 0x00, 0xde, 0xad, 0xbe, 0xef}, 0600))
	_, _, err := CheckAndRead([]string{path}, "state")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gunzip")
}

func TestCheckLockAndMissingFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	require.NoError(t, os.WriteFile(path, []byte("x"), 0600))
	require.NoError(t, os.WriteFile(path+".lock", nil, 0600))
	missing := filepath.Join(dir, "missing")

	files, errs := Check([]string{path, missing}, "state")
	require.Empty(t, errs)
	require.Len(t, files.Files, 2)
	assert.True(t, files.Files[0].Exist)
	assert.True(t, files.Files[0].Locked)
	assert.False(t, files.Files[1].Exist)
	assert.False(t, files.Files[1].Locked)

	_, err := chooseFile(&Files{Files: []File{files.Files[1]}})
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestCheckUnsupportedScheme(t *testing.T) {
	_, errs := Check([]string{"ftp://host/state"}, "state")
	require.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Error(), "not supported")
}

func TestChooseFilePrefersNewest(t *testing.T) {
	now := time.Now()
	files := &Files{Files: []File{
		{Kind: "fs", Path: "old", Exist: true, ModTime: now.Add(-time.Hour), Size: 1000},
		{Kind: "s3", Path: "s3://b/new", Exist: true, ModTime: now, Size: 10},
		{Kind: "fs", Path: "absent", Exist: false},
	}}
	f, err := chooseFile(files)
	require.NoError(t, err)
	assert.Equal(t, "s3://b/new", f.Path, "an hour-older larger file must lose to the fresh one")
}

func TestChooseFileWithinWindowPrefersLocalOfSameContent(t *testing.T) {
	now := time.Now()
	files := &Files{Files: []File{
		{Kind: "s3", Path: "s3://b/k", Exist: true, ModTime: now, Size: 1000},
		{Kind: "fs", Path: "local", Exist: true, ModTime: now.Add(-2 * time.Second), Size: 1000},
	}}
	f, err := chooseFile(files)
	require.NoError(t, err)
	assert.Equal(t, "local", f.Path)
}

func TestChooseFileWithinWindowLargestWins(t *testing.T) {
	now := time.Now()
	files := &Files{Files: []File{
		{Kind: "s3", Path: "s3://b/k", Exist: true, ModTime: now, Size: 5000},
		{Kind: "fs", Path: "local", Exist: true, ModTime: now.Add(-time.Second), Size: 100},
	}}
	f, err := chooseFile(files)
	require.NoError(t, err)
	assert.Equal(t, "s3://b/k", f.Path)
}
