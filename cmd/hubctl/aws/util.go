// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package aws

import (
	"errors"
	"net/http"
	"strings"

	"github.com/aws/smithy-go"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
)

func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code := apiErr.ErrorCode()
		if code == "NotFound" || code == "NoSuchKey" || code == "404" {
			return true
		}
	}
	var respErr interface{ HTTPStatusCode() int }
	if errors.As(err, &respErr) && respErr.HTTPStatusCode() == http.StatusNotFound {
		return true
	}
	str := err.Error()
	return strings.HasPrefix(str, "NotFound:") &&
		strings.Contains(str, "status code: 404,")
}

func IsSlowDown(err error) bool {
	if err == nil {
		return false
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode() == "SlowDown" {
		return true
	}
	return strings.Contains(err.Error(), "SlowDown")
}

func arnRegion(arn string) string {
	region := config.AwsRegion
	parts := strings.Split(arn, ":")
	if len(parts) > 5 && parts[3] != "" { // full ARN
		region = parts[3]
	}
	return region
}
