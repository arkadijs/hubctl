package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/crypto"
)

func withCryptoPassword(t *testing.T, pw string) {
	t.Helper()
	orig := config.CryptoPassword
	t.Cleanup(func() {
		config.CryptoPassword = orig
		crypto.ResetKeyCache()
	})
	crypto.ResetKeyCache()
	config.CryptoPassword = pw
}

func checkOne(t *testing.T, kind string, paths ...string) *Files {
	t.Helper()
	files, errs := Check(paths, kind)
	require.Empty(t, errs)
	return files
}

func TestLocalStateWrittenEncryptedAndReadBack(t *testing.T) {
	setFlags(t, true, true)
	withCryptoPassword(t, "s3cret")
	path := filepath.Join(t.TempDir(), "hub.yaml.state")
	payload := []byte("kind: state\nversion: 2\nstackParameters: []\n")

	written, errs := Write(payload, checkOne(t, "state", path))
	require.True(t, written)
	require.Empty(t, errs)

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.True(t, crypto.IsEncryptedData(raw), "local state must carry the encryption marker")
	assert.NotContains(t, string(raw), "stackParameters")

	got, _, err := Read(checkOne(t, "state", path))
	require.NoError(t, err)
	assert.Equal(t, payload, got)
}

func TestLocalStateEncryptedWithoutCompression(t *testing.T) {
	setFlags(t, false, true)
	withCryptoPassword(t, "s3cret")
	path := filepath.Join(t.TempDir(), "hub.yaml.state")
	payload := []byte("kind: state\nversion: 2\n")
	written, errs := Write(payload, checkOne(t, "state", path))
	require.True(t, written)
	require.Empty(t, errs)
	raw, _ := os.ReadFile(path)
	assert.True(t, crypto.IsEncryptedData(raw))
	got, _, err := Read(checkOne(t, "state", path))
	require.NoError(t, err)
	assert.Equal(t, payload, got)
}

func TestLocalStateEncryptionOffWritesPlain(t *testing.T) {
	setFlags(t, false, false) // --encrypted=false (or if-key-set without a key)
	withCryptoPassword(t, "s3cret")
	path := filepath.Join(t.TempDir(), "hub.yaml.state")
	payload := []byte("kind: state\nversion: 2\n")
	written, _ := Write(payload, checkOne(t, "state", path))
	require.True(t, written)
	raw, _ := os.ReadFile(path)
	assert.Equal(t, payload, raw)
}

func TestLegacyPlainAndGzipLocalStateStillReadable(t *testing.T) {
	withCryptoPassword(t, "s3cret")
	dir := t.TempDir()
	payload := []byte("kind: state\nversion: 2\n")

	plain := filepath.Join(dir, "plain.state")
	setFlags(t, false, false)
	_, _ = Write(payload, checkOne(t, "state", plain))
	gz := filepath.Join(dir, "gz.state")
	setFlags(t, true, false)
	_, _ = Write(payload, checkOne(t, "state", gz))

	// Encryption is configured now, yet old plain/gzip files read fine.
	setFlags(t, true, true)
	for _, p := range []string{plain, gz} {
		got, _, err := Read(checkOne(t, "state", p))
		require.NoError(t, err, p)
		assert.Equal(t, payload, got, p)
	}
}

func TestEncryptedLocalStateWrongPasswordFails(t *testing.T) {
	setFlags(t, true, true)
	withCryptoPassword(t, "right")
	path := filepath.Join(t.TempDir(), "hub.yaml.state")
	written, _ := Write([]byte("kind: state\nversion: 2\n"), checkOne(t, "state", path))
	require.True(t, written)

	config.CryptoPassword = "wrong"
	crypto.ResetKeyCache()
	_, _, err := Read(checkOne(t, "state", path))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decrypt")

	// no key at all
	config.CryptoPassword = ""
	crypto.ResetKeyCache()
	_, _, err = Read(checkOne(t, "state", path))
	require.Error(t, err)
}

func TestEncryptedWithoutKeyFailsLoudly(t *testing.T) {
	setFlags(t, true, true) // --encrypted=true but nothing to encrypt with
	withCryptoPassword(t, "")
	path := filepath.Join(t.TempDir(), "hub.yaml.state")
	written, errs := Write([]byte("kind: state\n"), checkOne(t, "state", path))
	assert.False(t, written)
	require.NotEmpty(t, errs)
	_, err := os.Stat(path)
	assert.True(t, os.IsNotExist(err), "must not leave a plaintext file behind")
}

func TestNonStateLocalArtifactsStayPlain(t *testing.T) {
	setFlags(t, false, true)
	withCryptoPassword(t, "s3cret")
	path := filepath.Join(t.TempDir(), "hub.yaml.elaborate")
	payload := []byte("version: 1\nkind: stack\n")
	written, _ := Write(payload, checkOne(t, "elaborate", path))
	require.True(t, written)
	raw, _ := os.ReadFile(path)
	assert.Equal(t, payload, raw, "elaborate output is consumed by external tools")
}

func TestTwoLocalStateTargetsBothEncryptedSameContent(t *testing.T) {
	setFlags(t, true, true)
	withCryptoPassword(t, "s3cret")
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.state"), filepath.Join(dir, "b.state")
	payload := []byte("kind: state\nversion: 2\n")
	written, errs := Write(payload, checkOne(t, "state", a, b))
	require.True(t, written)
	require.Empty(t, errs)
	ra, _ := os.ReadFile(a)
	rb, _ := os.ReadFile(b)
	assert.Equal(t, ra, rb, "one ciphertext is shared by all targets")
	assert.True(t, crypto.IsEncryptedData(ra))
	got, _, err := Read(checkOne(t, "state", a, b))
	require.NoError(t, err)
	assert.Equal(t, payload, got)
}

// A local encrypted state and a remote copy have identical size, so the local one is preferred
// (same preference as before for local-plain vs remote-encrypted).
func TestChooseFileLocalEncryptedEqualsRemoteSize(t *testing.T) {
	files := &Files{Kind: "state", Files: []File{
		{Kind: "s3", Path: "b/k", Exist: true, Size: 500, ModTime: time.Now()},
		{Kind: "fs", Path: "/x", Exist: true, Size: 500, ModTime: time.Now()},
	}}
	f, err := chooseFile(files)
	require.NoError(t, err)
	assert.Equal(t, "fs", f.Kind)
}
