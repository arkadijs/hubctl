// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package manifest

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

//go:embed manifest.schema.json
var manifestSchemaFile []byte
var compiledSchema *jsonschema.Schema

func validateManifest(name string, yamlDocument []byte) {
	err := validate(name, yamlDocument)
	if err != nil {
		util.Warn("Unable to validate `%s`: %v", name, err)
	}
}

func validate(name string, yamlDocument []byte) error {
	schema, err := manifestSchema()
	if err != nil {
		return err
	}

	var manifest interface{}
	err = yaml.Unmarshal(yamlDocument, &manifest)
	if err != nil {
		return err
	}
	converted, err := convertToStringKeysRecursive(manifest, "")
	if err != nil {
		return err
	}

	err = schema.Validate(converted)
	if err == nil {
		if config.Trace {
			log.Printf("`%s` schema is valid", name)
		}
		return nil
	}
	var valErr *jsonschema.ValidationError
	if !errors.As(err, &valErr) {
		return err
	}
	sep := "\n\t- "
	errs := flattenSchemaErrors(valErr)
	util.Warn("`%s` schema is not valid:%s%s", name, sep, strings.Join(errs, sep))
	if config.Trace {
		log.Printf("Document validated:\n%+v", converted)
	}
	return nil
}

func flattenSchemaErrors(err *jsonschema.ValidationError) []string {
	if len(err.Causes) == 0 {
		return []string{err.Error()}
	}
	var out []string
	for _, cause := range err.Causes {
		out = append(out, flattenSchemaErrors(cause)...)
	}
	return out
}

func manifestSchema() (*jsonschema.Schema, error) {
	if compiledSchema == nil {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(manifestSchemaFile))
		if err != nil {
			return nil, err
		}
		compiler := jsonschema.NewCompiler()
		if err := compiler.AddResource("manifest.schema.json", doc); err != nil {
			return nil, err
		}
		compiled, err := compiler.Compile("manifest.schema.json")
		if err != nil {
			return nil, err
		}
		compiledSchema = compiled
	}
	return compiledSchema, nil
}

//lint:ignore U1000 still needed?
func convertForValidator(value interface{}) (interface{}, error) {
	return convertToStringKeysRecursive(value, "")
}

func convertToStringKeysRecursive(value interface{}, keyPrefix string) (interface{}, error) {
	if mapping, ok := value.(map[interface{}]interface{}); ok {
		dict := make(map[string]interface{})
		for key, entry := range mapping {
			str, ok := key.(string)
			if !ok {
				return nil, formatInvalidKeyError(keyPrefix, key)
			}
			var newKeyPrefix string
			if keyPrefix == "" {
				newKeyPrefix = str
			} else {
				newKeyPrefix = fmt.Sprintf("%s.%s", keyPrefix, str)
			}
			convertedEntry, err := convertToStringKeysRecursive(entry, newKeyPrefix)
			if err != nil {
				return nil, err
			}
			dict[str] = convertedEntry
		}
		return dict, nil
	}
	if list, ok := value.([]interface{}); ok {
		var convertedList []interface{}
		for index, entry := range list {
			newKeyPrefix := fmt.Sprintf("%s[%d]", keyPrefix, index)
			convertedEntry, err := convertToStringKeysRecursive(entry, newKeyPrefix)
			if err != nil {
				return nil, err
			}
			convertedList = append(convertedList, convertedEntry)
		}
		return convertedList, nil
	}
	return value, nil
}

func formatInvalidKeyError(keyPrefix string, key interface{}) error {
	var location string
	if keyPrefix == "" {
		location = "at top level"
	} else {
		location = fmt.Sprintf("in %s", keyPrefix)
	}
	return fmt.Errorf("Non-string key %s: %#v", location, key)
}
