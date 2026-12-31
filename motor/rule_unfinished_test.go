// Copyright 2020-2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// https://quobix.com/vacuum/ | https://pb33f.io
// SPDX-License-Identifier: MIT

package motor

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/plugin/javascript"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/testify/require"
)

// deadlineFunction returns as soon as its rule's context ends.
type deadlineFunction struct{ calls atomic.Int32 }

func (*deadlineFunction) GetSchema() model.RuleFunctionSchema {
	return model.RuleFunctionSchema{Name: "deadline"}
}
func (*deadlineFunction) GetCategory() string { return model.FunctionCategoryCustomJS }
func (f *deadlineFunction) RunRule(nodes []*yaml.Node, ctx model.RuleFunctionContext) []model.RuleFunctionResult {
	f.calls.Add(1)
	<-ctx.ExecutionContext.Done()
	return []model.RuleFunctionResult{{Message: "partial", StartNode: nodes[0], EndNode: nodes[0]}}
}

func applyUntilDeadline(function model.RuleFunction, timeout time.Duration) *RuleSetExecutionResult {
	rule := &model.Rule{Id: "slow", Given: "$.values[*]", Severity: model.SeverityError, Then: model.RuleAction{Function: "custom"}}
	return ApplyRulesToRuleSet(&RuleSetExecution{
		Spec: []byte("values: [1, 2, 3, 4, 5, 6, 7, 8]\n"), SkipDocumentCheck: true, SilenceLogs: true, Timeout: timeout,
		RuleSet:         &rulesets.RuleSet{Rules: map[string]*model.Rule{"slow": rule}},
		CustomFunctions: map[string]model.RuleFunction{"custom": function},
	})
}

func requireTimedOut(t *testing.T, result *RuleSetExecutionResult) {
	t.Helper()
	require.Empty(t, result.Results)
	require.Len(t, result.Errors, 1)
	var timeout *RuleTimeoutError
	require.ErrorAs(t, result.Errors[0], &timeout)
}

// A function that stops at the deadline finishes at the same moment as the
// scheduler gives up on it. The rule has timed out whichever is seen first.
func TestRuleStoppedByItsDeadlineAlwaysTimesOut(t *testing.T) {
	for range 200 {
		function := &deadlineFunction{}
		result := applyUntilDeadline(function, time.Millisecond)
		result.RuleSetExecution.ruleWaitGroup.Wait()
		requireTimedOut(t, result)
		require.LessOrEqual(t, function.calls.Load(), int32(1), "the function ran again after the deadline")
		result.Release()
	}
}

func TestEndlessJavaScriptEndsWithItsRule(t *testing.T) {
	result := applyUntilDeadline(javascript.NewJSRuleFunction("custom", `function runRule() { while (true) {} }`), 50*time.Millisecond)
	defer result.Release()
	requireTimedOut(t, result)
	stopped := make(chan struct{})
	go func() {
		result.RuleSetExecution.ruleWaitGroup.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the function was still running long after its rule timed out")
	}
}

// A function can name a place for any number of findings. They are not looked up for a rule that has run out of time.
func TestNamedPathsAreNotLocatedAfterTheDeadline(t *testing.T) {
	var root yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte("a:\n  b: 1\n"), &root))
	ended, end := context.WithCancel(context.Background())
	end()
	for name, tc := range map[string]struct {
		ctx            context.Context
		applyAutoFixes bool
		line           int
	}{
		"in time":                {ctx: context.Background(), line: 2},
		"out of time":            {ctx: ended, line: 1},
		"out of time, and fixed": {ctx: ended, applyAutoFixes: true, line: 2},
	} {
		t.Run(name, func(t *testing.T) {
			unfinished := false
			results := []model.RuleFunctionResult{{NamedPath: "$.a.b", Path: "$.a.b", StartNode: root.Content[0], EndNode: root.Content[0], Rule: &model.Rule{Given: "$"}}}
			locateNamedPaths(ruleContext{executionContext: tc.ctx, unfinished: &unfinished, applyAutoFixes: tc.applyAutoFixes, ruleResults: &results, specNode: &root})
			require.Equal(t, tc.line, results[0].StartNode.Line)
			require.Equal(t, tc.line == 1, unfinished)
		})
	}
}
