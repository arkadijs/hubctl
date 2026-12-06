// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package util

import (
	"errors"
	"fmt"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
)

var atDone []func() <-chan struct{}

// ExitError makes the process exit with Code after the error chain has unwound (and pending
// state has been flushed by util.Done). A nil/empty Err prints nothing, for example on ^C (130).
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit status %d", e.Code)
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error { return e.Err }

// MaybeError returns a formatted error unless `--force` is set, in which case the message is
// reported as a warning and nil is returned: callers `return` the error and otherwise continue.
func MaybeError(format string, v ...interface{}) error {
	if config.Force {
		Warn(format, v...)
		return nil
	}
	return fmt.Errorf(format, v...)
}

// MaybeError2 is MaybeError for failures that must be recorded in state: cleanup(msg, final) is
// always called (final is true when the operation is about to abort), so the state file gets
// the failed status before the error propagates and util.Done flushes the writer.
func MaybeError2(cleanup func(string, bool), format string, v ...interface{}) error {
	msg := fmt.Sprintf(format, v...)
	if config.Force {
		Warn("%s", msg)
	}
	if cleanup != nil {
		cleanup(msg, !config.Force)
	}
	if config.Force {
		return nil
	}
	return errors.New(msg)
}

func AtDone(cleanup func() <-chan struct{}) {
	atDone = append(atDone, cleanup)
}

func Done() {
	var chs []<-chan struct{}
	for _, cleanup := range atDone {
		ch := cleanup()
		if ch != nil {
			chs = append(chs, ch)
		}
	}
	atDone = nil
	for _, ch := range chs {
		<-ch
	}
}
