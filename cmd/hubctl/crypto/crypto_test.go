// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package crypto

import (
	"testing"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func resetCryptoGlobals() {
	encryptionVer = 0
	encryptionBlob = nil
	encryptionKey = nil
}

func TestPasswordEncryptDecryptRoundTrip(t *testing.T) {
	origPass := config.CryptoPassword
	t.Cleanup(func() {
		config.CryptoPassword = origPass
		resetCryptoGlobals()
	})

	resetCryptoGlobals()
	config.CryptoPassword = "correct-horse-battery-staple"
	plaintext := []byte("version: 2\nkind: state\nmeta:\n  name: test\n")

	ciphertext, err := Encrypt(plaintext)
	require.NoError(t, err)
	assert.True(t, IsEncryptedData(ciphertext))
	assert.NotEqual(t, plaintext, ciphertext)

	// Decrypt from fresh process state (re-deriving key from embedded salt)
	resetCryptoGlobals()
	decrypted, err := Decrypt(ciphertext)
	require.NoError(t, err)
	assert.Equal(t, plaintext, decrypted)

	// Wrong password fails authentication
	resetCryptoGlobals()
	config.CryptoPassword = "wrong-password"
	_, err = Decrypt(ciphertext)
	assert.Error(t, err)
}
