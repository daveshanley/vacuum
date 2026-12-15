package motor

import (
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/rulesets"
)

// A path item that $refs another path item and back is a circular reference.
// Building the results must report the cycle instead of dereferencing a nil
// *index.IndexingError from the resolved index.
func TestApplyRulesToRuleSetWithOptionsPathItemRefCycle(t *testing.T) {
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
	results := ApplyRulesToRuleSetWithOptions(&RuleSetExecution{
		Spec:        spec,
		RuleSet:     &rulesets.RuleSet{Rules: map[string]*model.Rule{"oas3-schema": rulesets.GetOAS3SchemaRule()}},
		SilenceLogs: true,
	}, &ExecutionOptions{})
	if results == nil {
		t.Fatal("expected results for a path item $ref cycle")
	}
	defer results.Release()
	for _, r := range results.Results {
		if r.Rule != nil && r.Rule.Id == "resolving-references" && r.StartNode == nil {
			t.Fatalf("result %q has no start node", r.Message)
		}
	}
}
