// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package azure

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"

	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

var (
	blobClients    = make(map[string]*azblob.Client)
	storageTimeout = 11 * time.Second
)

func storageClient(account string) (*azblob.Client, error) {
	if client, exist := blobClients[account]; exist {
		return client, nil
	}
	serviceURL := fmt.Sprintf("https://%s.blob.%s/", account, storageEndpointSuffix())
	opts := &azblob.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Transport: util.RobustHttpClient(storageTimeout, false),
		},
	}

	var client *azblob.Client
	if key, err := storageKey(account); err == nil && key != "" {
		cred, err := azblob.NewSharedKeyCredential(account, key)
		if err != nil {
			return nil, err
		}
		client, err = azblob.NewClientWithSharedKeyCredential(serviceURL, cred, opts)
		if err != nil {
			return nil, err
		}
	} else {
		cred, credErr := tokenCredential()
		if credErr != nil {
			if err != nil {
				return nil, err
			}
			return nil, credErr
		}
		client, err = azblob.NewClient(serviceURL, cred, opts)
		if err != nil {
			return nil, err
		}
	}

	blobClients[account] = client
	return client, nil
}

func splitPath(path string) (string, string, string, error) {
	location, err := url.Parse(path)
	if err != nil {
		return "", "", "", err
	}
	parts := strings.SplitN(location.Path, "/", 3)
	if len(parts) != 3 {
		return "", "", "", errors.New("Bad path format")
	}
	return location.Host, parts[1], parts[2], nil
}

func StatStorageBlob(path string) (int64, time.Time, error) {
	account, container, name, err := splitPath(path)
	if err != nil {
		return 0, time.Time{}, err
	}
	client, err := storageClient(account)
	if err != nil {
		return 0, time.Time{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), storageTimeout)
	defer cancel()
	blobClient := client.ServiceClient().NewContainerClient(container).NewBlobClient(name)
	props, err := blobClient.GetProperties(ctx, nil)
	if err != nil {
		if IsNotFound(err) {
			return 0, time.Time{}, os.ErrNotExist
		}
		return 0, time.Time{}, err
	}
	var size int64
	if props.ContentLength != nil {
		size = *props.ContentLength
	}
	var modTime time.Time
	if props.LastModified != nil {
		modTime = *props.LastModified
	}
	return size, modTime, nil
}

func ReadStorageBlob(path string) ([]byte, error) {
	account, container, name, err := splitPath(path)
	if err != nil {
		return nil, err
	}
	client, err := storageClient(account)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), storageTimeout)
	defer cancel()
	resp, err := client.DownloadStream(ctx, container, name, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("Failed to read Azure storage blob `%s`: %v", path, err)
	}
	return data, nil
}

func WriteStorageBlob(path string, body []byte) error {
	account, container, name, err := splitPath(path)
	if err != nil {
		return err
	}
	client, err := storageClient(account)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), storageTimeout)
	defer cancel()
	_, err = client.UploadBuffer(ctx, container, name, body, nil)
	if err != nil {
		return fmt.Errorf("Failed to write Azure storage blob `%s`: %v", path, err)
	}
	return nil
}
