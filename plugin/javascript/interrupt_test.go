// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package javascript

import (
	"context"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/pb33f/go-yaml"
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

// Each script reaches an endless loop from a different place that vacuum calls.
var endlessScripts = map[string]string{
	"runRule":           `function runRule() { while (true) {} }`,
	"top level":         `while (true) {} function runRule() { return []; }`,
	"timer callback":    `function runRule() { return new Promise(function () { setTimeout(function () { while (true) {} }, 0); }); }`,
	"runRule getter":    `Object.defineProperty(globalThis, "runRule", { get() { while (true) {} } });`,
	"core setter":       `Object.defineProperty(globalThis, "vacuum_truthy", { set() { while (true) {} } }); function runRule() { return []; }`,
	"result getter":     `function runRule() { return [{ get message() { while (true) {} } }]; }`,
	"error description": `function runRule() { throw { toString() { while (true) {} } }; }`,
}

func TestRunRuleStopsScriptThatNeverReturns(t *testing.T) {
	node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "input"}
	for name, script := range endlessScripts {
		for mode, options := range map[string]any{"per node": nil, "batch": map[string]any{"batch": true}} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				fn := NewJSRuleFunction("endless", script)
				fn.RegisterCoreFunction("truthy", func(any, model.RuleFunctionContext) []model.RuleFunctionResult { return nil })
				returnsPromptly(t, func() {
					results := fn.RunRule([]*yaml.Node{node, node}, model.RuleFunctionContext{RuleTimeout: 50 * time.Millisecond, Options: options})
					require.Len(t, results, 1)
					require.Contains(t, results[0].Message, "timed out after 50ms")
				})
			})
		}
	}
}

// The rule that called the function can end first, by its own deadline or because
// the caller gave up on the run.
func TestRunRuleStopsWithTheRuleThatCalledIt(t *testing.T) {
	node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "input"}
	for mode, options := range map[string]any{"per node": nil, "batch": map[string]any{"batch": true}} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(20*time.Millisecond, cancel)
			fn := NewJSRuleFunction("endless", endlessScripts["runRule"])
			returnsPromptly(t, func() {
				results := fn.RunRule([]*yaml.Node{node}, model.RuleFunctionContext{ExecutionContext: ctx, RuleTimeout: time.Hour, Options: options})
				require.Len(t, results, 1)
				require.Contains(t, results[0].Message, context.Canceled.Error())
			})
		})
	}
}

func TestMetadataStopsScriptReachedWhileReadingResult(t *testing.T) {
	for name, script := range map[string]string{
		"schema getter":     `function runRule() { return []; } function getSchema() { return { get name() { while (true) {} } }; }`,
		"error description": `function runRule() { return []; } function getSchema() { throw { toString() { while (true) {} } }; }`,
	} {
		t.Run(name, func(t *testing.T) {
			fn := NewJSRuleFunction("endless", script).(*JSRuleFunction)
			fn.SetTimeout(20 * time.Millisecond)
			returnsPromptly(t, func() {
				_, err := fn.GetSchemaWithError()
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorContains(t, err, "JavaScript metadata timed out after 20ms")
			})
		})
	}
}
