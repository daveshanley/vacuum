// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package motor

import (
	"testing"

	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

// two path items that $ref each other produce a reference index error that is not an
// *index.IndexingError; reporting it must not dereference a nil pointer.
func TestApplyRulesToRuleSet_PathItemRefCycleDoesNotPanic(t *testing.T) {
	spec := []byte(`openapi: 3.0.3
info:
  title: cycle
  version: 1.0.0
paths:
  /loop-a:
    $ref: '#/paths/~1loop-b'
  /loop-b:
    $ref: '#/paths/~1loop-a'
`)

	var results *RuleSetExecutionResult
	require.NotPanics(t, func() {
		results = ApplyRulesToRuleSet(&RuleSetExecution{
			RuleSet:     rulesets.BuildDefaultRuleSets().GenerateOpenAPIRecommendedRuleSet(),
			Spec:        spec,
			SilenceLogs: true,
		})
	})
	require.NotNil(t, results)
	for _, r := range results.Results {
		assert.NotNil(t, r.StartNode, "result %q has no start node", r.Message)
		assert.NotNil(t, r.EndNode, "result %q has no end node", r.Message)
		// the resolving error keeps its own node, so it is not repeated at 1:1
		if r.RuleId == "resolving-references" {
			assert.False(t, r.StartNode.Line == 1 && r.StartNode.Column == 1, "result %q fell back to 1:1", r.Message)
		}
	}
}
