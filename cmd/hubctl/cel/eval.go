// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package cel

import (
	"fmt"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/interpreter"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

func Eval(expression, vars string, autoVars, yamlValue bool) error {
	bindings, err := util.ParseKvList(vars)
	if err != nil {
		return fmt.Errorf("Unable to parse variable bindings: %v", err)
	}
	activation := &verboseActivation{bindings, autoVars}
	env, err := cel.NewEnv()
	if err != nil {
		return fmt.Errorf("Unable to init CEL runtime: %v", err)
	}
	var out interface{}
	if yamlValue {
		out, err = yamlExpression(expression, env, activation)
	} else {
		out, err = plainExpression(expression, env, activation)
	}
	if err != nil {
		return err
	}
	fmt.Printf("%+v\n", out)
	return nil
}

func plainExpression(expression string, env *cel.Env, activation interpreter.Activation) (interface{}, error) {
	ast, issues := env.Parse(expression)
	if issues != nil && issues.Err() != nil {
		return nil, fmt.Errorf("CEL parse error: %s", issues.Err())
	}
	program, err := env.Program(ast)
	if err != nil {
		return nil, fmt.Errorf("CEL program construction error: %s", err)
	}
	out, _, err := program.Eval(activation)
	if err != nil {
		return nil, fmt.Errorf("CEL evaluation error: %v", err)
	}
	return out, nil
}

func yamlExpression(yamlExpression string, env *cel.Env, activation interpreter.Activation) (string, error) {
	var firstErr error
	expanded := parameters.CurlyReplacement.ReplaceAllStringFunc(yamlExpression,
		func(match string) string {
			expression, isCel := parameters.StripCurly(match)
			if !isCel {
				util.Warn("`%s` is not a CEL substitution", match)
			}
			result, err := plainExpression(expression, env, activation)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return match
			}
			return fmt.Sprintf("%+v", result)
		})
	return expanded, firstErr
}

type verboseActivation struct {
	bindings map[string]string
	autoVars bool
}

func (a *verboseActivation) ResolveName(name string) (interface{}, bool) {
	value, exist := a.bindings[name]
	if !exist && a.autoVars {
		value = fmt.Sprintf("<%s>", name)
		exist = true
	}
	if config.Debug {
		print := "(undefined)"
		if exist {
			print = fmt.Sprintf("`%s`", value)
		}
		fmt.Printf("CEL resolving: %s => %s\n", name, print)

	}
	if !exist {
		return nil, false
	}
	return value, true
}

func (*verboseActivation) Parent() interpreter.Activation {
	return nil
}
