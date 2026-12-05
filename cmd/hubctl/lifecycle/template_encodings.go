// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package lifecycle

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

func isSecure(u *url.URL) bool {
	return u.Scheme == "https"
}

func toURL(iface interface{}) (*url.URL, error) {
	switch v := iface.(type) {
	case string:
		return parseURL(v)
	case *url.URL:
		return v, nil
	default:
		return nil, fmt.Errorf("invalid type %T", iface)
	}
}

func parseURL(urlStr string) (*url.URL, error) {
	u, err := url.Parse(urlStr)
	if err != nil {
		return nil, err
	}
	if u.Port() == "" {
		if isSecure(u) {
			u.Host = fmt.Sprintf("%s:443", u.Host)
		} else if u.Scheme == "http" {
			u.Host = fmt.Sprintf("%s:80", u.Host)
		}
	}
	return u, nil
}

func tplFunctionBase64(substitution interface{}) (interface{}, error) {
	return base64.StdEncoding.EncodeToString([]byte(util.String(substitution))), nil
}

func tplFunctionUnbase64(substitution interface{}) (interface{}, error) {
	decoded, err := base64.StdEncoding.DecodeString(util.String(substitution))
	if err != nil {
		return nil, err
	}
	return string(decoded), nil
}

func tplFunctionBcrypt(substitution interface{}) (interface{}, error) {
	hashed, err := bcrypt.GenerateFromPassword([]byte(util.String(substitution)), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	return string(hashed), nil
}

func tplFunctionJson(substitution interface{}) (interface{}, error) {
	jsonBytes, err := json.Marshal(substitution)
	if err != nil {
		return nil, err
	}
	return string(jsonBytes), nil
}

func tplFunctionYaml(substitution interface{}) (interface{}, error) {
	yamlBytes, err := yaml.Marshal(substitution)
	if err != nil {
		return nil, err
	}
	return string(yamlBytes), nil
}

func tplFunctionFirst(substitution interface{}) (interface{}, error) {
	str := util.String(substitution)
	if strings.Contains(str, " ") {
		return strings.Split(str, " ")[0], nil
	}
	return str, nil
}

func tplFunctionParseUrl(substitution interface{}) (interface{}, error) {
	return parseURL(util.String(substitution))
}

func tplFunctionIsUrlSecure(substitution interface{}) (interface{}, error) {
	u, err := toURL(substitution)
	if err != nil {
		return nil, err
	}
	return isSecure(u), nil
}

func tplFunctionIsUrlInsecure(substitution interface{}) (interface{}, error) {
	u, err := toURL(substitution)
	if err != nil {
		return nil, err
	}
	return !isSecure(u), nil
}

func tplFunctionGetUrlHostname(substitution interface{}) (interface{}, error) {
	u, err := toURL(substitution)
	if err != nil {
		return nil, err
	}
	return u.Hostname(), nil
}

func tplFunctionGetUrlPort(substitution interface{}) (interface{}, error) {
	u, err := toURL(substitution)
	if err != nil {
		return nil, err
	}
	return u.Port(), nil
}

func tplFunctionGetUrlScheme(substitution interface{}) (interface{}, error) {
	u, err := toURL(substitution)
	if err != nil {
		return nil, err
	}
	return u.Scheme, nil
}

var tplFunctionsMap = map[string]func(interface{}) (interface{}, error){
	"base64":   tplFunctionBase64,
	"unbase64": tplFunctionUnbase64,
	"bcrypt":   tplFunctionBcrypt,
	"json":     tplFunctionJson,
	"yaml":     tplFunctionYaml,
	"first":    tplFunctionFirst,
	"parseURL": tplFunctionParseUrl,
	"isSecure": tplFunctionIsUrlSecure,
	"insecure": tplFunctionIsUrlInsecure,
	"hostname": tplFunctionGetUrlHostname,
	"port":     tplFunctionGetUrlPort,
	"scheme":   tplFunctionGetUrlScheme,
}

func supportedTemplateFunctionNames() []string {
	keys := make([]string, 0, len(tplFunctionsMap))
	for k := range tplFunctionsMap {
		keys = append(keys, k)
	}
	return keys
}

var supportedTplFunctions = supportedTemplateFunctionNames()
