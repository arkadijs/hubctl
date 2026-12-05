// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package aws

import (
	"errors"
	"net/http"
	"testing"

	"github.com/aws/smithy-go"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
)

type fakeHTTPStatusError struct {
	code int
	msg  string
}

func (e fakeHTTPStatusError) Error() string       { return e.msg }
func (e fakeHTTPStatusError) HTTPStatusCode() int { return e.code }

func TestIsNotFound(t *testing.T) {
	if IsNotFound(nil) {
		t.Fatal("IsNotFound(nil) = true, want false")
	}
	if !IsNotFound(&smithy.GenericAPIError{Code: "NotFound", Message: "missing"}) {
		t.Error("expected NotFound smithy.APIError to be detected")
	}
	if !IsNotFound(&smithy.GenericAPIError{Code: "NoSuchKey", Message: "missing"}) {
		t.Error("expected NoSuchKey smithy.APIError to be detected")
	}
	if !IsNotFound(fakeHTTPStatusError{code: http.StatusNotFound, msg: "404"}) {
		t.Error("expected HTTP 404 error to be detected")
	}
	if !IsNotFound(errors.New("NotFound: Not Found\n\tstatus code: 404, request id: abc")) {
		t.Error("expected legacy NotFound string to be detected")
	}
	if IsNotFound(errors.New("AccessDenied: Forbidden")) {
		t.Error("unexpected true for AccessDenied")
	}
}

func TestIsSlowDown(t *testing.T) {
	if IsSlowDown(nil) {
		t.Fatal("IsSlowDown(nil) = true, want false")
	}
	if !IsSlowDown(&smithy.GenericAPIError{Code: "SlowDown", Message: "reduce rate"}) {
		t.Error("expected SlowDown smithy.APIError to be detected")
	}
	if !IsSlowDown(errors.New("SlowDown: Please reduce your request rate.")) {
		t.Error("expected SlowDown message to be detected")
	}
	if IsSlowDown(errors.New("InternalError")) {
		t.Error("unexpected true for InternalError")
	}
}

func TestArnRegion(t *testing.T) {
	orig := config.AwsRegion
	config.AwsRegion = "us-west-2"
	defer func() { config.AwsRegion = orig }()

	if got := arnRegion("arn:aws:kms:eu-central-1:123456789012:key/abcd"); got != "eu-central-1" {
		t.Errorf("arnRegion full ARN = %q, want eu-central-1", got)
	}
	if got := arnRegion("alias/my-key"); got != "us-west-2" {
		t.Errorf("arnRegion alias = %q, want us-west-2", got)
	}
}
