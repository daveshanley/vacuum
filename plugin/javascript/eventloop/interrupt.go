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
// goja returns what a script throws as an error from its own entry points, but
// panics when Go code reaches a script another way, such as by reading a property
// that has a getter. Interruptible returns an error for both.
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
	if thrown := vm.Try(func() { err = run() }); thrown != nil {
		return Describe(vm, thrown)
	}
	return err
}

// Describe returns err with its text already read. The text of an exception comes
// from the script, which can answer with a toString that throws or never returns,
// so call it inside Interruptible when the error is going to be read outside.
func Describe(vm *goja.Runtime, err error) error {
	var exception *goja.Exception
	if !errors.As(err, &exception) {
		return err
	}
	text := "JavaScript threw a value that cannot be described"
	_ = vm.Try(func() { text = err.Error() })
	return errors.New(text)
}
