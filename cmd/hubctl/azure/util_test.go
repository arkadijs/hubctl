// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package azure

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
)

func TestSplitPath(t *testing.T) {
	account, container, name, err := splitPath("az://myacct/mycontainer/dir/state.yaml")
	if err != nil {
		t.Fatalf("splitPath returned error: %v", err)
	}
	if account != "myacct" || container != "mycontainer" || name != "dir/state.yaml" {
		t.Errorf("splitPath = (%q, %q, %q), want (myacct, mycontainer, dir/state.yaml)", account, container, name)
	}

	if _, _, _, err := splitPath("az://myacct/onlyone"); err == nil {
		t.Error("expected error for malformed path")
	}
}

func TestKeySplit(t *testing.T) {
	vault, name, ver, err := keySplit("https://myvault.vault.azure.net/keys/mykey/v1")
	if err != nil {
		t.Fatalf("keySplit returned error: %v", err)
	}
	if vault != "https://myvault.vault.azure.net" || name != "mykey" || ver != "v1" {
		t.Errorf("keySplit = (%q, %q, %q)", vault, name, ver)
	}

	if _, _, _, err := keySplit("https://myvault.vault.azure.net/secrets/mykey/v1"); err == nil {
		t.Error("expected error for non-key vault URI")
	}
}

func TestIsNotFound(t *testing.T) {
	if IsNotFound(nil) {
		t.Fatal("IsNotFound(nil) = true, want false")
	}
	if !IsNotFound(&azcore.ResponseError{StatusCode: http.StatusNotFound}) {
		t.Error("expected azcore.ResponseError 404 to be detected")
	}
	if !IsNotFound(&azcore.ResponseError{StatusCode: http.StatusNotFound, ErrorCode: string(bloberror.BlobNotFound)}) {
		t.Error("expected BlobNotFound to be detected")
	}
	if !IsNotFound(errors.New("storage: service returned error: StatusCode=404, ErrorCode=BlobNotFound")) {
		t.Error("expected legacy storage 404 string to be detected")
	}
	if IsNotFound(&azcore.ResponseError{StatusCode: http.StatusForbidden}) {
		t.Error("unexpected true for 403 Forbidden")
	}
}
