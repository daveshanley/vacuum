// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package autofix

import (
	"fmt"
	"testing"

	"github.com/daveshanley/vacuum/motor"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/testify/require"
)

func renameReview(t *testing.T, source []byte) *FixReview {
	t.Helper()
	rule := rulesets.GetAllBuiltInRules()["camel-case-properties"]
	review, err := NewFixReview(&motor.RuleSetExecution{Spec: source, SpecFileName: "rename.json", SilenceLogs: true, RuleSet: &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}}}, nil)
	require.NoError(t, err)
	return review
}

// The data a schema holds or is held in carries the old name too. A rename takes it along.
func TestReviewedPropertyRenameMigratesData(t *testing.T) {
	object := `{"type":"object","additionalProperties":false,"required":["first_name"],"properties":{"first_name":{"type":"string"}}%s}`
	for _, tc := range []struct{ name, schema string }{
		{"const", fmt.Sprintf(object, `,"const":{"first_name":"Ada"},"example":{"first_name":"Ada"}`)},
		{"enum", fmt.Sprintf(object, `,"enum":[{"first_name":"Ada"}],"example":{"first_name":"Ada"}`)},
		{"parent example", fmt.Sprintf(`{"type":"object","properties":{"user":%s},"example":{"user":{"first_name":"Ada"}}}`, fmt.Sprintf(object, ""))},
		{"parent default", fmt.Sprintf(`{"type":"object","properties":{"user":%s},"default":{"user":{"first_name":"Ada"}}}`, fmt.Sprintf(object, ""))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			review := renameReview(t, []byte(reviewedRecipeSchema(tc.schema)))
			defer review.Close()
			options := review.Options()
			require.Len(t, options, 1)
			require.True(t, options[0].Available, options[0].Reason)
			preview, err := review.Preview([]FixChoice{{Index: options[0].Index}})
			require.NoError(t, err)
			defer preview.Close()
			require.Empty(t, preview.Results)
			require.NotContains(t, string(preview.Candidate), "first_name")
			require.Contains(t, string(preview.Candidate), `"firstName":"Ada"`)
			require.Contains(t, string(preview.Candidate), `"required":["firstName"]`)
		})
	}
}

func TestReviewedPropertyRenameMigratesMediaExample(t *testing.T) {
	source := []byte(`{"openapi":"3.1.0","info":{"title":"Review","version":"1"},"paths":{"/pets":{"get":{"responses":{"200":{"description":"OK","content":{"application/json":{"schema":{"type":"object","required":["first_name"],"properties":{"first_name":{"type":"string"}}},"example":{"first_name":"Ada"}}}}}}}}}`)
	review := renameReview(t, source)
	defer review.Close()
	options := review.Options()
	require.Len(t, options, 1)
	require.True(t, options[0].Available, options[0].Reason)
	preview, err := review.Preview([]FixChoice{{Index: options[0].Index}})
	require.NoError(t, err)
	defer preview.Close()
	require.NotContains(t, string(preview.Candidate), "first_name")
	require.Contains(t, string(preview.Candidate), `"example":{"firstName":"Ada"}`)
}

// A schema in components is used through references: in a list, composed with another schema that requires the
// property, in a media type's example and in a named example. Every place the name is written moves with it,
// several renames at once, and the result is a document with no finding and no data left behind.
func TestReviewedPropertyRenameFollowsReferences(t *testing.T) {
	source := []byte(`{"openapi":"3.1.0","info":{"title":"Review","version":"1"},"paths":{"/pets":{"get":{"responses":{
		"200":{"description":"OK","content":{"application/json":{
			"schema":{"type":"object","properties":{"data":{"type":"array","items":{"$ref":"#/components/schemas/Pet"}}}},
			"example":{"data":[{"pet_name":"Rex","owner":{"first_name":"Ada"}},{"pet_name":"Tom"}]},
			"examples":{"one":{"$ref":"#/components/examples/One"},"two":{"value":{"data":[{"pet_name":"Sam"}]}}}}}},
		"default":{"description":"Failed","content":{"application/json":{"schema":{"$ref":"#/components/schemas/Named"},"example":{"pet_name":"Max","kind":"dog"}}}}}}}},
		"components":{
			"examples":{"One":{"value":{"data":[{"pet_name":"Kit","owner":{"first_name":"Bea"}}]}}},
			"schemas":{
				"Pet":{"type":"object","required":["pet_name"],"properties":{"pet_name":{"type":"string"},"owner":{"$ref":"#/components/schemas/Owner"}},"example":{"pet_name":"Rex"}},
				"Owner":{"type":"object","properties":{"first_name":{"type":"string"}},"default":{"first_name":"Nobody"}},
				"Named":{"allOf":[{"$ref":"#/components/schemas/Pet"},{"type":"object","required":["pet_name","kind"],"properties":{"kind":{"type":"string"}}}]}}}}`)
	review := renameReview(t, source)
	defer review.Close()
	options := review.Options()
	require.Len(t, options, 2)
	var choices []FixChoice
	for _, option := range options {
		require.True(t, option.Available, option.Reason)
		choices = append(choices, FixChoice{Index: option.Index})
	}
	preview, err := review.Preview(choices)
	require.NoError(t, err)
	defer preview.Close()
	require.Empty(t, preview.Results)
	candidate := string(preview.Candidate)
	require.NotContains(t, candidate, "pet_name")
	require.NotContains(t, candidate, "first_name")
	for _, written := range []string{
		`"petName":"Rex"`, `"petName":"Tom"`, `"petName":"Sam"`, `"petName":"Kit"`, `"petName":"Max"`,
		`"firstName":"Ada"`, `"firstName":"Bea"`, `"firstName":"Nobody"`,
		`"required":["petName"]`, `"required":["petName","kind"]`, `"properties":{"petName"`, `"properties":{"firstName"`,
	} {
		require.Contains(t, candidate, written)
	}
	// What renaming breaks for a consumer is said, not hidden.
	require.Equal(t, RepairImpactBreaking, preview.Impact.Status)
}

// Where the name is something else's to decide, the rename is left alone and says why.
func TestReviewedPropertyRenameDeclinesWhatItCannotCarry(t *testing.T) {
	document := `{"openapi":"3.1.0","info":{"title":"Review","version":"1"},"paths":{%s},"components":{"schemas":{%s}}}`
	pet := `"Pet":{"type":"object","properties":{"pet_name":{"type":"string"}}%s}`
	for _, tc := range []struct{ name, source, reason string }{
		{"declared twice in one composition", fmt.Sprintf(document, "", fmt.Sprintf(pet, "")+`,"Both":{"allOf":[{"$ref":"#/components/schemas/Pet"},{"type":"object","properties":{"pet_name":{"type":"string"}}}]}`), "more than one schema"},
		{"a discriminator", fmt.Sprintf(document, "", fmt.Sprintf(pet, `,"discriminator":{"propertyName":"pet_name"}`)), "discriminator"},
		{"a runtime expression", fmt.Sprintf(document, `"/pets":{"get":{"responses":{"200":{"description":"OK","links":{"next":{"operationId":"getPet","parameters":{"name":"$response.body#/pet_name"}}}}}}}`, fmt.Sprintf(pet, "")), "runtime expression"},
		{"data that already has the new name", fmt.Sprintf(document, "", fmt.Sprintf(pet, `,"example":{"pet_name":"Rex","petName":"Rex"}`)), "already exists"},
		{"a dependent constraint", fmt.Sprintf(document, "", fmt.Sprintf(pet, `,"dependentRequired":{"pet_name":["other"]}`)), "coordinated migration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := []byte(tc.source)
			review := renameReview(t, source)
			defer review.Close()
			var found bool
			for _, option := range review.Options() {
				if option.Result.Path != "$.components.schemas['Pet'].properties['pet_name']" {
					continue
				}
				found = true
				require.False(t, option.Available)
				require.Contains(t, option.Reason, tc.reason)
			}
			require.True(t, found)
			require.Equal(t, source, review.execution.Spec)
		})
	}
}
