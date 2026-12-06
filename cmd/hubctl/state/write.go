// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package state

import (
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/manifest"
	"github.com/arkadijs/hubctl/cmd/hubctl/parameters"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

const (
	stateUpdateSettleInterval = 2 * time.Second
)

func InitWriter(stateFiles *storage.Files) func(interface{}) {
	ch := make(chan interface{}, 4)
	done := make(chan struct{})
	ticker := time.NewTicker(1 * time.Second)
	var stopOnce sync.Once
	stopTicker := func() { stopOnce.Do(ticker.Stop) }

	go writer(ch, done, ticker.C, stateFiles)
	update := func(v interface{}) {
		if st, ok := v.(*StateManifest); ok {
			// The caller keeps mutating `st` after the call; snapshot it here, on the caller's
			// goroutine, so the writer goroutine never marshals a manifest that is being modified.
			yamlBytes, err := marshalState(st)
			if err != nil {
				util.Warn("State write error: %v", err)
				return
			}
			v = yamlBytes
		}
		ch <- v
		if cmd, ok := v.(string); ok && cmd == "done" {
			stopTicker()
		}
	}
	util.AtDone(func() <-chan struct{} {
		update("done")
		return done
	})
	return update
}

func writer(ch <-chan interface{}, done chan<- struct{}, ticker <-chan time.Time,
	files *storage.Files) {

	pending := false
	var updated time.Time
	var st []byte

	maybeWrite := func() {
		if pending && st != nil {
			if err := writeStateBytes(st, files); err != nil {
				// keep `pending` so the next tick (or the final "done") retries
				util.Warn("State write error: %v", err)
				return
			}
			pending = false
		}
	}

	defer func() {
		done <- struct{}{}
	}()

	for {
		select {
		case m := <-ch:
			switch v := m.(type) {
			case string:
				switch v {
				case "sync":
					maybeWrite()
				case "done":
					maybeWrite()
					return
				default:
					log.Printf("Unknown command `%s` received by state writer", v)
				}

			case []byte:
				st = v
				pending = true
				updated = time.Now()

			default:
				log.Printf("Unknown type received by state writer: %+v", m)
			}

		case now := <-ticker:
			if updated.Add(stateUpdateSettleInterval).Before(now) {
				maybeWrite()
			}
		}
	}
}

// UpdateState updates component-scoped state in v2 format:
// `componentOutputs` contains ONLY outputs emitted by `componentName` (or nil before execution starts),
// and `StackOutputs` is recomputed across all active components in `Lifecycle.Order`.
func UpdateState(st *StateManifest, componentName string,
	stackParameters parameters.LockedParameters, componentParameters []parameters.LockedParameter,
	rawOutputs parameters.RawOutputs, componentOutputs parameters.CapturedOutputs,
	requestedOutputs []manifest.Output,
	provides map[string][]string,
	final bool) *StateManifest {

	now := time.Now()

	st = maybeInitState(st)
	componentState := maybeInitComponentState(st, componentName)
	componentState.Timestamp = now
	componentState.Parameters = componentParameters
	if componentOutputs != nil {
		normalized := make(parameters.CapturedOutputs, len(componentOutputs))
		for _, o := range componentOutputs {
			o.Component = componentName
			normalized[o.QName()] = o
		}
		componentState.CapturedOutputs = parameters.CapturedOutputsToList(normalized)
	}
	if len(rawOutputs) > 0 {
		componentState.RawOutputs = parameters.RawOutputsToList(rawOutputs)
	}

	st.Version = CurrentStateVersion
	st.CapturedOutputs = nil
	st.Timestamp = now
	st.StackParameters = parameters.LockedParametersToList(stackParameters)
	allOrdered := ReplayAllOutputs(st, st.Lifecycle.Order)
	expandedOutputs := parameters.ExpandRequestedOutputsFromList(stackParameters, allOrdered, requestedOutputs, final)
	st.StackOutputs = mergeExpandedOutputs(st.StackOutputs, expandedOutputs, requestedOutputs)
	st.Provides = provides

	return st
}

// ClearComponentOutputs removes outputs of an undeployed component and refreshes StackOutputs.
func ClearComponentOutputs(st *StateManifest, componentName string,
	stackParameters parameters.LockedParameters, requestedOutputs []manifest.Output,
	provides map[string][]string) *StateManifest {

	st = maybeInitState(st)
	if componentState, ok := st.Components[componentName]; ok && componentState != nil {
		componentState.CapturedOutputs = nil
		componentState.RawOutputs = nil
	}
	st.Version = CurrentStateVersion
	st.CapturedOutputs = nil
	st.Provides = provides
	allOrdered := ReplayAllOutputs(st, st.Lifecycle.Order)
	st.StackOutputs = parameters.ExpandRequestedOutputsFromList(stackParameters, allOrdered, requestedOutputs, false)
	return st
}

func UpdateStackStatus(st *StateManifest, status, message string) *StateManifest {
	st = maybeInitState(st)
	if status != "" {
		st.Timestamp = time.Now()
		st.Status = status
		st.Message = message
		if config.Debug {
			log.Printf("State stack status: %s", status)
			if message != "" && config.Trace {
				log.Printf("State stack message: %s", message)
			}
		}
	}
	return st
}

func UpdateComponentStartTimestamp(st *StateManifest, name string) *StateManifest {
	st = maybeInitState(st)
	componentState := maybeInitComponentState(st, name)
	componentState.Timestamps.Start = time.Now()
	return st
}

func UpdateComponentStatus(st *StateManifest, name string, meta *manifest.Metadata, status, message string) *StateManifest {
	st = maybeInitState(st)
	if name != "" && status != "" {
		componentState := maybeInitComponentState(st, name)
		icon := ""
		if len(meta.Icon) < 200 {
			icon = meta.Icon
		}
		componentState.Meta = ComponentMetadata{
			Origin:      meta.Origin,
			Kind:        meta.Kind,
			Title:       meta.Title,
			Brief:       meta.Brief,
			Description: meta.Description,
			Version:     meta.Version,
			Maturity:    meta.Maturity,
			Icon:        icon,
		}
		now := time.Now()
		componentState.Timestamp = now
		componentState.Timestamps.End = now
		componentState.Status = status
		componentState.Message = message
		if config.Debug {
			log.Printf("State component `%s` status: %s", name, status)
			if message != "" && config.Trace {
				log.Printf("State component `%s` message: %s", name, message)
			}
		}
	}
	return st
}

func EraseComponentEmptyState(st *StateManifest, name string) *StateManifest {
	st = maybeInitState(st)
	componentState := st.Components[name]
	if componentState != nil && componentState.Status == "" {
		delete(st.Components, name)
	}
	return st
}

func UpdateOperation(st *StateManifest, id, operation, status string, options map[string]interface{}) *StateManifest {
	found := -1
	ops := st.Operations
	for i, op := range ops {
		if op.Id == id {
			found = i
			break
		}
	}
	op := LifecycleOperation{
		Id:        id,
		Operation: operation,
		Timestamp: time.Now(),
		Status:    status,
		Options:   options,
		Initiator: os.Getenv("USER"),
	}
	if found >= 0 {
		// keep the original start time and initiator across status updates
		op.Timestamp = ops[found].Timestamp
		if ops[found].Initiator != "" {
			op.Initiator = ops[found].Initiator
		}
		if op.Options == nil {
			op.Options = ops[found].Options
		}
		op.Logs = ops[found].Logs
		op.Phases = ops[found].Phases
		ops[found] = op
	} else {
		st.Operations = append(ops, op)
	}
	if config.Debug {
		log.Printf("State lifecycle operation `%s` status: %s", op.Operation, op.Status)
	}
	return st
}

func findOperation(st *StateManifest, id string) int {
	found := -1
	ops := st.Operations
	for i, op := range ops {
		if op.Id == id {
			found = i
			break
		}
	}
	if found == -1 {
		util.Warn("Internal state error: no lifecycle operation with id `%s` found", id)
	}
	return found
}

func AppendOperationLog(st *StateManifest, id, logAdd string) *StateManifest {
	foundOp := findOperation(st, id)
	if foundOp == -1 {
		return st
	}
	op := st.Operations[foundOp]

	sep := "\n"
	if op.Logs == "" || strings.HasSuffix(op.Logs, sep) {
		sep = ""
	}
	st.Operations[foundOp].Logs = op.Logs + sep + logAdd

	if config.Debug {
		log.Printf("State lifecycle operation `%s` log appended: %s", op.Operation, util.Wrap(logAdd))
	}
	return st
}

func UpdatePhase(st *StateManifest, opId, name, status string) *StateManifest {
	foundOp := findOperation(st, opId)
	if foundOp == -1 {
		return st
	}
	op := st.Operations[foundOp]

	foundPhase := -1
	phases := op.Phases
	for i, phase := range phases {
		if phase.Phase == name {
			foundPhase = i
			break
		}
	}
	phase := LifecyclePhase{Phase: name, Status: status}
	if foundPhase >= 0 {
		phases[foundPhase] = phase
	} else {
		st.Operations[foundOp].Phases = append(phases, phase)
	}
	if config.Debug {
		log.Printf("State lifecycle phase `%s` status: %s", phase.Phase, phase.Status)
	}
	return st
}

func marshalState(st *StateManifest) ([]byte, error) {
	if st.Version == 0 {
		st.Version = CurrentStateVersion
	}
	if st.Version == CurrentStateVersion {
		st.CapturedOutputs = nil
	}
	st.Kind = "state"

	yamlBytes, err := yaml.Marshal(st)
	if err != nil {
		return nil, fmt.Errorf("Unable to marshal state into YAML: %v", err)
	}
	return yamlBytes, nil
}

func WriteState(st *StateManifest, stateFiles *storage.Files) error {
	yamlBytes, err := marshalState(st)
	if err != nil {
		return err
	}
	return writeStateBytes(yamlBytes, stateFiles)
}

func writeStateBytes(yamlBytes []byte, stateFiles *storage.Files) error {
	written, errs := storage.Write(yamlBytes, stateFiles)
	if len(errs) > 0 {
		msg := fmt.Sprintf("Unable to write state: %s", util.Errors2(errs...))
		if !written {
			return errors.New(msg)
		}
		util.Warn("%s", msg)
	}
	return nil
}

func maybeInitState(st *StateManifest) *StateManifest {
	if st == nil {
		st = &StateManifest{Version: CurrentStateVersion}
	}
	if st.Components == nil {
		st.Components = make(map[string]*StateStep)
	}
	return st
}

func maybeInitComponentState(st *StateManifest, componentName string) *StateStep {
	componentState, exist := st.Components[componentName]
	if !exist {
		componentState = &StateStep{}
		st.Components[componentName] = componentState
	}
	return componentState
}

func mergeExpandedOutputs(prev, curr []parameters.ExpandedOutput, requestedOutputs []manifest.Output) []parameters.ExpandedOutput {
	if len(prev) == 0 {
		return curr
	}
	currNames := make([]string, 0, len(curr))
	for _, c := range curr {
		currNames = append(currNames, c.Name)
	}
	reqNames := make([]string, 0, len(requestedOutputs))
	for _, r := range requestedOutputs {
		reqNames = append(reqNames, r.Name)
	}
	for _, p := range prev {
		if !util.Contains(currNames, p.Name) && util.Contains(reqNames, p.Name) {
			curr = append(curr, p)
		}
	}
	return curr
}
