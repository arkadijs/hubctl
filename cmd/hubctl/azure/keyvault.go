// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package azure

import (
	"context"
	"crypto/rand"
	"fmt"
	"regexp"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
)

const aes256KeySize = 32

var (
	keyvaultTimeout = 10 * time.Second
	keyvaultKeyRe   = regexp.MustCompile("^(https://[^/]+)/keys/([^/]+)/([^/]+)$")
)

func KeyvaultKey(id string, blob []byte) ([]byte, []byte, error) {
	vault, keyName, keyVersion, err := keySplit(id)
	if err != nil {
		return nil, nil, err
	}

	cred, err := tokenCredential()
	if err != nil {
		return nil, nil, err
	}
	client, err := azkeys.NewClient(vault, cred, nil)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), keyvaultTimeout)
	defer cancel()

	algo := azkeys.EncryptionAlgorithmRSAOAEP256

	if len(blob) == 0 {
		// new data key for encryption
		key := make([]byte, aes256KeySize)
		if _, err := rand.Read(key); err != nil {
			return nil, nil, err
		}
		resp, err := client.Encrypt(ctx, keyName, keyVersion,
			azkeys.KeyOperationParameters{Algorithm: &algo, Value: key}, nil)
		if err != nil {
			return nil, nil, err
		}
		return key, resp.Result, nil
	}

	// decrypt data key
	resp, err := client.Decrypt(ctx, keyName, keyVersion,
		azkeys.KeyOperationParameters{Algorithm: &algo, Value: blob}, nil)
	if err != nil {
		return nil, nil, err
	}
	return resp.Result, blob, nil
}

func keySplit(id string) (string, string, string, error) {
	p := keyvaultKeyRe.FindStringSubmatch(id)
	if len(p) != 4 {
		return "", "", "", fmt.Errorf("Unable to parse Azure Key Vault key id `%s`; the correct format is https://<vault name>.vault.azure.net/keys/<key name>/<key version>", id)
	}
	return p[1], p[2], p[3], nil
}
