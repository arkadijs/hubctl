// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package parameters

import (
	"fmt"
	"log"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/interpreter"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

var (
	CEL *cel.Env
)

var celInitErr error

func init() {
	CEL, celInitErr = cel.NewEnv()
}

func CelEval(expr string, component string, depends []string, kv map[string]interface{}) (string, error) {
	if celInitErr != nil {
		return "(init error)", fmt.Errorf("Unable to init CEL runtime: %v", celInitErr)
	}
	ast, issues := CEL.Parse(expr)
	if issues != nil && issues.Err() != nil {
		return "(parse error)", fmt.Errorf("CEL parse error: %v", issues.Err())
	}
	program, err := CEL.Program(ast)
	if err != nil {
		return "(program error)", fmt.Errorf("CEL program construction error `%s`: %v", expr, err)
	}
	activation := newCelActivation(component, depends, kv)
	out, _, err := program.Eval(activation)
	if err != nil {
		return "(eval error)", fmt.Errorf("CEL evaluation error `%s`: %v", expr, err)
	}
	return fmt.Sprintf("%+v", out), nil
}

type celActivation struct {
	component string
	depends   []string
	kv        map[string]interface{}
}

func (a *celActivation) ResolveName(name string) (interface{}, bool) {
	value, exist := FindValue(name, a.component, a.depends, a.kv)
	if config.Trace {
		print := "(unknown)"
		if exist {
			print = fmt.Sprintf("`%s`", util.Wrap(util.String(value)))
		}
		log.Printf("CEL resolving: %s => %s", name, print)
	}
	if !exist {
		return nil, false
	}
	return value, true
}

func (*celActivation) Parent() interpreter.Activation {
	return nil
}

func newCelActivation(component string, depends []string, kv map[string]interface{}) interpreter.Activation {
	return &celActivation{component, depends, kv}
}
