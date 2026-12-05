// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package gcp

import (
	"errors"
	"fmt"
	"testing"

	"cloud.google.com/go/storage"
)

func TestIsNotFound(t *testing.T) {
	if IsNotFound(nil) {
		t.Fatal("IsNotFound(nil) = true, want false")
	}
	if !IsNotFound(storage.ErrObjectNotExist) {
		t.Error("expected storage.ErrObjectNotExist to be detected")
	}
	if !IsNotFound(fmt.Errorf("wrapped: %w", storage.ErrObjectNotExist)) {
		t.Error("expected wrapped storage.ErrObjectNotExist to be detected")
	}
	if IsNotFound(errors.New("permission denied")) {
		t.Error("unexpected true for non-404 error")
	}
}
