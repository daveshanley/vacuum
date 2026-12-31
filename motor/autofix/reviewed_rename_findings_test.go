// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package autofix

import (
	"os"
	"strings"
	"testing"
	"unicode"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/motor"
	"github.com/daveshanley/vacuum/repair"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/go-yaml"
	"github.com/pb33f/testify/require"
)

// Two properties without an example: the missing-example rule shows the first and keeps the second for repair only.
const renameFindingsSource = `{"openapi":"3.1.0","info":{"title":"Review","version":"1"},"paths":{},"components":{"schemas":{"Pet":{"type":"object","required":["pet_name"],"properties":{"pet_name":{"type":"boolean"},"pet_tag":{"type":"boolean"}}}}}}`

func renameFindingsReview(t *testing.T, source []byte, name string, extra map[string]*model.Rule, functions map[string]model.RuleFunction) *FixReview {
	t.Helper()
	builtins := rulesets.GetAllBuiltInRules()
	rules := map[string]*model.Rule{"camel-case-properties": builtins["camel-case-properties"], "oas3-missing-example": builtins["oas3-missing-example"]}
	for id, rule := range extra {
		rules[id] = rule
	}
	review, err := NewFixReview(&motor.RuleSetExecution{Spec: source, SpecFileName: name, SilenceLogs: true, RuleSet: &rulesets.RuleSet{Rules: rules}, CustomFunctions: functions}, nil)
	require.NoError(t, err)
	return review
}

func renameOptionAt(t *testing.T, review *FixReview, pointer string) FixOption {
	t.Helper()
	for _, option := range review.Options() {
		if option.Result.RuleId == "camel-case-properties" && option.Pointer == pointer {
			require.True(t, option.Available, option.Reason)
			return option
		}
	}
	require.FailNow(t, "no camel-case finding at "+pointer)
	return FixOption{}
}

func resultRules(results []*model.RuleFunctionResult) map[string]int {
	rules := make(map[string]int)
	for _, result := range results {
		rules[result.RuleId+" "+result.Message]++
	}
	return rules
}

// A property with no example has a second finding that quotes its name. That finding moves with the rename; it is
// not one the rename brought in. It holds for the property the rule shows and for the one it keeps for repair only.
func TestReviewedPropertyRenameKeepsFindingsThatQuoteTheName(t *testing.T) {
	for _, tc := range []struct{ old, renamed string }{{"pet_name", "petName"}, {"pet_tag", "petTag"}} {
		t.Run(tc.old, func(t *testing.T) {
			review := renameFindingsReview(t, []byte(renameFindingsSource), "rename.json", nil, nil)
			defer review.Close()
			var quoted bool
			for _, option := range review.Options() {
				quoted = quoted || option.Result.RuleId == "oas3-missing-example" && strings.Contains(option.Result.Message, "`"+tc.old+"`")
			}
			require.True(t, quoted, "the property needs a second finding that quotes its name")
			preview, err := review.Preview([]FixChoice{{Index: renameOptionAt(t, review, "/components/schemas/Pet/properties/"+tc.old).Index}})
			require.NoError(t, err)
			defer preview.Close()
			require.Equal(t, strings.ReplaceAll(renameFindingsSource, tc.old, tc.renamed), string(preview.Candidate))
			require.Equal(t, 1, preview.Fixed)

			// Every other finding is still reported, the moved one under the new name.
			before := make(map[string]int)
			for _, result := range reportResults(review.baseline.Results) {
				if result.RuleId == "camel-case-properties" && strings.Contains(result.Message, "`"+tc.old+"`") {
					continue
				}
				before[result.RuleId+" "+strings.ReplaceAll(result.Message, tc.old, tc.renamed)]++
			}
			require.Equal(t, before, resultRules(preview.Results))
		})
	}
}

// renameCase reports each property whose name has an upper case letter: a finding only the camel-case name has.
type renameCase struct{ message string }

func (renameCase) GetCategory() string { return model.CategoryValidation }
func (renameCase) GetSchema() model.RuleFunctionSchema {
	return model.RuleFunctionSchema{Name: "lower-case-names"}
}
func (r renameCase) RunRule(nodes []*yaml.Node, _ model.RuleFunctionContext) []model.RuleFunctionResult {
	var results []model.RuleFunctionResult
	for i := 0; i+1 < len(nodes[0].Content); i += 2 {
		key := nodes[0].Content[i]
		if strings.IndexFunc(key.Value, unicode.IsUpper) >= 0 {
			results = append(results, model.RuleFunctionResult{StartNode: key, Message: strings.ReplaceAll(r.message, "NAME", key.Value)})
		}
	}
	return results
}

// A finding the rename itself brings in is still new, whether or not it quotes the new name, and beside a finding
// that only moved.
func TestReviewedPropertyRenameDeclinesNewFinding(t *testing.T) {
	for name, message := range map[string]string{
		"quotes the name":   "property `NAME` must be lower case",
		"quotes no name":    "property must be lower case",
		"reads as a moved":  "schema property `NAME` is missing `examples` or `example`",
		"longer than a key": "property `NAME`s must be lower case",
	} {
		t.Run(name, func(t *testing.T) {
			source := []byte(renameFindingsSource)
			rule := &model.Rule{Id: "lower-case-names", Given: "$.components.schemas[*].properties", Severity: "warn", Then: &model.RuleAction{Function: "lower-case-names"}}
			review := renameFindingsReview(t, source, "rename.json", map[string]*model.Rule{rule.Id: rule}, map[string]model.RuleFunction{"lower-case-names": renameCase{message}})
			defer review.Close()
			for _, option := range review.Options() {
				require.NotEqual(t, "lower-case-names", option.Result.RuleId)
			}
			preview, err := review.Preview([]FixChoice{{Index: renameOptionAt(t, review, "/components/schemas/Pet/properties/pet_name").Index}})
			require.Nil(t, preview)
			require.ErrorContains(t, err, "repair introduces diagnostic lower-case-names")
			require.Equal(t, source, review.execution.Spec)
		})
	}
}

// The shape that showed the fault, with every built-in rule: a schema used by reference in request and response
// bodies, with example data, whose last two properties have no example. Each carries a missing-example finding
// beside its camel-case finding. Repairing only the name renames it wherever it is written and changes nothing else.
func TestReviewedPropertyRenameThroughReferencesKeepsFindings(t *testing.T) {
	source, err := os.ReadFile("testdata/rename-with-references.yaml")
	require.NoError(t, err)
	for _, tc := range []struct{ old, renamed string }{{"needs_power", "needsPower"}, {"brings_tent", "bringsTent"}} {
		t.Run(tc.old, func(t *testing.T) {
			review, err := NewFixReview(&motor.RuleSetExecution{Spec: source, SpecFileName: "rename-with-references.yaml", SilenceLogs: true, RuleSet: &rulesets.RuleSet{Rules: rulesets.GetAllBuiltInRules()}}, nil)
			require.NoError(t, err)
			defer review.Close()
			pointer := "/components/schemas/Reservation/properties/" + tc.old
			var missing bool
			for _, option := range review.Options() {
				missing = missing || option.Result.RuleId == "oas3-missing-example" && option.Pointer == pointer
			}
			require.True(t, missing, "the property needs a missing-example finding")

			preview, err := review.Preview([]FixChoice{{Index: renameOptionAt(t, review, pointer).Index}})
			require.NoError(t, err)
			defer preview.Close()
			require.Equal(t, strings.ReplaceAll(string(source), tc.old, tc.renamed), string(preview.Candidate))
			require.Equal(t, 1, preview.Fixed)
			require.Equal(t, RepairImpactBreaking, preview.Impact.Status)
			require.Len(t, preview.Results, len(reportResults(review.baseline.Results))-1)
			for _, result := range preview.Results {
				require.NotContains(t, result.Message, "`"+tc.old+"`")
				require.False(t, result.RuleId == "camel-case-properties" && strings.Contains(result.Message, tc.renamed))
			}
		})
	}
}

// Only a whole name is put back, and only the names of the renames given.
func TestOriginalDiagnosticNames(t *testing.T) {
	renames := []repair.KeyRename{{Old: "has_bicycle", New: "hasBicycle"}}
	for message, original := range map[string]string{
		"schema property `hasBicycle` is missing `examples` or `example`":  "schema property `has_bicycle` is missing `examples` or `example`",
		"$.properties['hasBicycle'] and #/properties/hasBicycle":           "$.properties['has_bicycle'] and #/properties/has_bicycle",
		"property `hasBicycleRack` and `ownerhasBicycle` and hasBicycle_2": "property `hasBicycleRack` and `ownerhasBicycle` and hasBicycle_2",
		"hasBicycle": "has_bicycle",
		"property `has_dog` is `snake_case` not `camelCase`": "property `has_dog` is `snake_case` not `camelCase`",
	} {
		require.Equal(t, original, originalDiagnosticNames(message, renames), message)
	}
	require.Equal(t, "`hasBicycle`", originalDiagnosticNames("`hasBicycle`", nil))
	nested := []repair.KeyRename{{Old: "first_name", New: "firstName"}, {Old: "pet_owner", New: "petOwner"}}
	require.Equal(t, "`pet_owner`.`first_name`", originalDiagnosticNames("`petOwner`.`firstName`", nested))
}
