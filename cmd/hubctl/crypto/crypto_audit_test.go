package crypto

import (
	"testing"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func withPassword(t *testing.T, password string) {
	t.Helper()
	orig := config.CryptoPassword
	t.Cleanup(func() {
		config.CryptoPassword = orig
		resetCryptoGlobals()
	})
	resetCryptoGlobals()
	config.CryptoPassword = password
}

// Regression: Decrypt used to demand `overhead+aes.BlockSize` bytes, so ciphertext of
// plaintext shorter than 16 bytes (which Encrypt happily produces) could never be decrypted.
func TestShortPlaintextRoundTrip(t *testing.T) {
	withPassword(t, "pw")
	for _, plain := range []string{"a", "ab", "0123456789abcde", "0123456789abcdef"} {
		ct, err := Encrypt([]byte(plain))
		require.NoError(t, err)
		require.True(t, IsEncryptedData(ct), plain)
		resetCryptoGlobals()
		got, err := Decrypt(ct)
		require.NoError(t, err, plain)
		assert.Equal(t, plain, string(got))
	}
}

func TestEmptyPassthrough(t *testing.T) {
	withPassword(t, "pw")
	ct, err := Encrypt(nil)
	require.NoError(t, err)
	assert.Empty(t, ct)
	pt, err := Decrypt(nil)
	require.NoError(t, err)
	assert.Empty(t, pt)
}

func TestDecryptRejectsTamperedAndTruncated(t *testing.T) {
	withPassword(t, "pw")
	ct, err := Encrypt([]byte("some state document that is long enough"))
	require.NoError(t, err)

	t.Run("flipped payload bit", func(t *testing.T) {
		bad := append([]byte(nil), ct...)
		bad[len(bad)-1] ^= 0x01
		_, err := Decrypt(bad)
		assert.Error(t, err)
	})
	t.Run("flipped salt bit changes key", func(t *testing.T) {
		bad := append([]byte(nil), ct...)
		bad[2] ^= 0x01
		_, err := Decrypt(bad)
		assert.Error(t, err)
	})
	t.Run("flipped version marker to aws kms without config", func(t *testing.T) {
		bad := append([]byte(nil), ct...)
		bad[1] = encryptionV2MarkerByte1
		_, err := Decrypt(bad)
		assert.Error(t, err)
	})
	t.Run("truncated to overhead", func(t *testing.T) {
		_, err := Decrypt(ct[:EncryptionV1Overhead])
		assert.Error(t, err)
	})
	t.Run("not encrypted", func(t *testing.T) {
		_, err := Decrypt([]byte("plain: yaml document that is long enough to pass length checks"))
		assert.Error(t, err)
	})
}

func TestDecryptWithoutPasswordGivesActionableError(t *testing.T) {
	withPassword(t, "pw")
	ct, err := Encrypt([]byte("payload payload payload"))
	require.NoError(t, err)
	resetCryptoGlobals()
	config.CryptoPassword = ""
	_, err = Decrypt(ct)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HUB_CRYPTO_PASSWORD")
}

func TestIsEncryptedDataMarkers(t *testing.T) {
	long := make([]byte, 200)
	cases := []struct {
		name   string
		b0, b1 byte
		want   bool
	}{
		{"v1", 0x26, 1, true},
		{"v2", 0x26, 2, true},
		{"v3", 0x26, 3, true},
		{"v4", 0x26, 4, true},
		{"unknown version", 0x26, 5, false},
		{"yaml anchor lookalike", '&', 'a', false},
		{"wrong first byte", 'x', 1, false},
	}
	for _, c := range cases {
		d := append([]byte(nil), long...)
		d[0], d[1] = c.b0, c.b1
		assert.Equal(t, c.want, IsEncryptedData(d), c.name)
	}
	assert.False(t, IsEncryptedData(nil))
	assert.False(t, IsEncryptedData([]byte{0x26, 1}))
}

func TestEncryptReusesSaltButNeverNonce(t *testing.T) {
	withPassword(t, "pw")
	a, err := Encrypt([]byte("same plaintext"))
	require.NoError(t, err)
	b, err := Encrypt([]byte("same plaintext"))
	require.NoError(t, err)
	assert.NotEqual(t, a, b, "random nonce must make ciphertexts differ")
	assert.Equal(t, a[2:2+encryptionV1SaltLen], b[2:2+encryptionV1SaltLen])
}
