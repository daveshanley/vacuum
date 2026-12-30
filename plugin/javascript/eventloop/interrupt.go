// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package eventloop

import (
	"context"
	"errors"

	"github.com/dop251/goja"
)

// Interruptible calls run and interrupts the runtime when ctx ends, so JavaScript
// that never returns control cannot outlive its deadline. The error then matches
// ctx.Err() and, when a script was stopped, says where.
//
// An interrupt lands between JavaScript instructions. One long call into Go, such
// as a backtracking regular expression, finishes first.
//
// Calls may be nested. Only a call whose own context ended clears the interrupt,
// and it always returns an error, so an outer call never carries on unguarded.
func Interruptible(ctx context.Context, vm *goja.Runtime, run func() error) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		vm.Interrupt(ctx.Err())
		close(interrupted)
	})
	defer func() {
		if stop() {
			return
		}
		// Join the interrupt before clearing it, or it could land in a later run.
		<-interrupted
		vm.ClearInterrupt()

		// goja returns an interrupt as an error from its own entry points, but
		// panics when Go code reaches a script another way, such as by exporting
		// an object that has a getter.
		if cause := recover(); cause != nil {
			var stopped *goja.InterruptedError
			if e, ok := cause.(error); !ok || !errors.As(e, &stopped) {
				panic(cause)
			}
			err = stopped
		}
		if !errors.Is(err, ctx.Err()) {
			err = ctx.Err()
		}
	}()
	return run()
}
