// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

var (
	matchAllCap             = regexp.MustCompile("([a-z0-9])([A-Z])")
	matchNonAlphanumericEnd = regexp.MustCompile("[^a-zA-Z0-9]+$")
	matchNonLetterStart     = regexp.MustCompile("^[^a-zA-Z]+")
	matchNonAnumericOrDash  = regexp.MustCompile("[^a-zA-Z0-9-]+")
	matchTwoOrMoreDashes    = regexp.MustCompile("-{2,}")
)

// formatSubdomain converts a string into a Kubernetes-acceptable DNS label/subdomain
// consisting of lowercase alphanumeric characters separated by dashes (default max 63).
func formatSubdomain(args ...interface{}) (string, error) {
	if len(args) == 0 {
		return "", errors.New("hostname expects at least one argument")
	}
	arg0 := reflect.ValueOf(args[0])
	if arg0.Kind() != reflect.String {
		return "", errors.New("hostname expects string as first argument")
	}
	text := strings.TrimSpace(arg0.String())
	if text == "" {
		return "", nil
	}

	size := 63
	if len(args) > 1 {
		arg1 := reflect.ValueOf(args[1])
		switch arg1.Kind() {
		case reflect.Int:
			size = int(arg1.Int())
		case reflect.String:
			size, _ = strconv.Atoi(arg1.String())
		default:
			return "", fmt.Errorf("argument type %T not yet supported", args[1])
		}
	}

	del := "-"
	if len(args) > 2 {
		del = fmt.Sprintf("%v", args[2])
	}

	text = matchNonLetterStart.ReplaceAllString(text, "")
	text = matchAllCap.ReplaceAllString(text, "${1}-${2}")
	text = matchNonAnumericOrDash.ReplaceAllString(text, "-")
	text = matchTwoOrMoreDashes.ReplaceAllString(text, "-")
	text = strings.ToLower(text)
	if size > 0 && len(text) > size {
		text = text[:size]
	}
	text = matchNonAlphanumericEnd.ReplaceAllString(text, "")
	if del != "-" {
		text = strings.ReplaceAll(text, "-", del)
	}
	return text, nil
}

// unquote removes surrounding single, double, or backtick quotes from a string.
func unquote(str string) (string, error) {
	if len(str) >= 2 && str[0] == '\'' && str[len(str)-1] == '\'' {
		if !strings.Contains(str[1:len(str)-1], "'") && !strings.Contains(str[1:len(str)-1], `"`) {
			return str[1 : len(str)-1], nil
		}
	}
	result, err := strconv.Unquote(str)
	if err != nil {
		return str, err
	}
	return result, nil
}

func bcryptStr(str string) (string, error) {
	bytes, err := bcrypt.GenerateFromPassword([]byte(str), bcrypt.DefaultCost)
	if err != nil {
		return str, err
	}
	return string(bytes), nil
}

var hubGoTemplateFuncMap = map[string]interface{}{
	"bcrypt":          bcryptStr,
	"formatSubdomain": formatSubdomain,
	"unquote":         unquote,
	"uquote":          unquote,
}
