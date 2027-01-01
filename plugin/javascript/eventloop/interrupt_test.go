// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package eventloop

import (
	"context"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/pb33f/testify/require"
)

// returnsPromptly fails instead of hanging the suite when run never returns.
func returnsPromptly(t *testing.T, run func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("JavaScript was still running long after its deadline")
	}
}

func TestEventLoop_RunStopsScriptThatNeverReturns(t *testing.T) {
	for name, script := range map[string]string{
		"synchronous":      `while (true) {}`,
		"timer callback":   `setTimeout(function () { while (true) {} }, 0)`,
		"promise reaction": `new Promise(function (resolve) { setTimeout(resolve, 0) }).then(function () { while (true) {} })`,
		"pending promise":  `setTimeout(function () {}, 60000)`,
	} {
		t.Run(name, func(t *testing.T) {
			vm := goja.New()
			loop := New(vm)
			returnsPromptly(t, func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
				defer cancel()
				_, err := loop.Run(ctx, func(vm *goja.Runtime) (goja.Value, error) { return vm.RunString(script) })
				require.ErrorIs(t, err, context.DeadlineExceeded)

				// The interrupt must not leak into the next run on the same runtime.
				value, err := loop.Run(context.Background(), func(vm *goja.Runtime) (goja.Value, error) {
					return vm.RunString(`let total = 0; for (let i = 0; i < 1000; i++) { total++ } total`)
				})
				require.NoError(t, err)
				require.Equal(t, int64(1000), value.Export())
			})
		})
	}
}

// Go code can reach a script without going through a goja entry point, where an
// interrupt arrives as a panic.
func TestInterruptibleStopsScriptReachedFromGo(t *testing.T) {
	vm := goja.New()
	object, err := vm.RunString(`({ get message() { while (true) {} } })`)
	require.NoError(t, err)
	returnsPromptly(t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		require.ErrorIs(t, Interruptible(ctx, vm, func() error {
			object.Export()
			return nil
		}), context.DeadlineExceeded)
	})
}

func TestInterruptibleLeavesOtherPanicsAlone(t *testing.T) {
	require.PanicsWithValue(t, "not ours", func() {
		_ = Interruptible(context.Background(), goja.New(), func() error { panic("not ours") })
	})
	require.PanicsWithValue(t, "not ours", func() {
		ctx, cancel := context.WithCancel(context.Background())
		_ = Interruptible(ctx, goja.New(), func() error {
			cancel()
			panic("not ours")
		})
	})
}
