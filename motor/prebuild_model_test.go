// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

package motor

import (
	"context"
	"testing"

	"github.com/daveshanley/vacuum/model"
	"github.com/daveshanley/vacuum/rulesets"
	"github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi/datamodel"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
)

// A second BuildV3Model call returns no errors, so the prebuilt model must carry the first call's errors.
func TestPrebuildV3Model_KeepsBuildErrors(t *testing.T) {
	spec := []byte(`openapi: 3.0.3
info:
  title: broken refs
  version: 1.0.0
paths:
  /a:
    get:
      responses:
        '200':
          description: ok
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Missing'
`)
	control, err := newExecutionControl(nil)
	require.NoError(t, err)
	defer control.Close()

	doc, err := libopenapi.NewDocument(spec)
	require.NoError(t, err)
	built := prebuildV3Model(doc, "", control)
	require.True(t, built.built)
	require.NotNil(t, built.model)
	assert.Error(t, built.errs, "the missing reference is reported once")

	_, again := doc.BuildV3Model()
	assert.NoError(t, again, "a second build returns the cached model without its errors")

	// an override, a non-3 document and a cancelled run do not prebuild
	assert.False(t, prebuildV3Model(doc, model.OAS31, control).built)
	swagger, err := libopenapi.NewDocument([]byte("swagger: '2.0'\ninfo:\n  title: t\n  version: 1\npaths: {}\n"))
	require.NoError(t, err)
	assert.False(t, prebuildV3Model(swagger, "", control).built)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	stopped, err := newExecutionControl(&ExecutionOptions{Context: cancelled})
	require.NoError(t, err)
	defer stopped.Close()
	assert.False(t, prebuildV3Model(doc, "", stopped).built)
}

func TestRuleSetRunsRootFunction(t *testing.T) {
	recommended := rulesets.BuildDefaultRuleSets().GenerateOpenAPIRecommendedRuleSet()
	assert.True(t, ruleSetRunsRootFunction(recommended, model.OAS3, "oasDocumentSchema"))
	assert.False(t, ruleSetRunsRootFunction(recommended, model.OAS3, "noSuchFunction"))
	assert.False(t, ruleSetRunsRootFunction(nil, model.OAS3, "oasDocumentSchema"))

	// the OAS2 schema rule runs the same function, but rule execution filters it out of an OAS3 run.
	oas2 := rulesets.GetOAS2SchemaRule()
	oas2Only := &rulesets.RuleSet{Rules: map[string]*model.Rule{oas2.Id: oas2}}
	assert.False(t, ruleSetRunsRootFunction(oas2Only, model.OAS3, "oasDocumentSchema"))
	assert.True(t, ruleSetRunsRootFunction(oas2Only, model.OAS2, "oasDocumentSchema"))

	listed := &rulesets.RuleSet{Rules: map[string]*model.Rule{
		"custom": {Given: "$", Then: []any{map[string]any{"function": "truthy"}, map[string]any{"function": "oasDocumentSchema"}}},
	}}
	assert.True(t, ruleSetRunsRootFunction(listed, model.OAS3, "oasDocumentSchema"))

	withNil := &rulesets.RuleSet{Rules: map[string]*model.Rule{
		"removed": nil,
		"custom":  {Given: "$", Then: map[string]any{"function": "truthy"}},
	}}
	assert.False(t, ruleSetRunsRootFunction(withNil, model.OAS3, "oasDocumentSchema"))
}

func TestDocumentSchema_UnmatchedSelectorKeepsJSONLazy(t *testing.T) {
	rule := rulesets.GetOAS3SchemaRule()
	rule.Given = "$['x-validate-schema']"
	run := ApplyRulesToRuleSet(&RuleSetExecution{
		Spec:        []byte("openapi: 3.1.0\ninfo: {title: Test, version: '1'}\npaths: {}\n"),
		RuleSet:     &rulesets.RuleSet{Rules: map[string]*model.Rule{rule.Id: rule}},
		SilenceLogs: true,
	})
	defer run.ReleaseOwnedResources()
	require.Empty(t, run.Errors)
	require.Empty(t, run.Results)
	info := run.unresolvedDoc.GetSpecInfo()
	assert.Nil(t, info.SpecJSONBytes)
	assert.Nil(t, info.SpecJSON)
}

func TestPrepareDocumentSchema(t *testing.T) {
	recommended := rulesets.BuildDefaultRuleSets().GenerateOpenAPIRecommendedRuleSet()
	oas3 := &datamodel.SpecInfo{SpecFormat: model.OAS3}
	run := &RuleSetExecution{RuleSet: recommended}

	assert.True(t, prepareDocumentSchema(run, ExecutionOptions{}, oas3))
	assert.False(t, prepareDocumentSchema(run, ExecutionOptions{ResolveAllRefs: true}, oas3))
	assert.False(t, prepareDocumentSchema(run, ExecutionOptions{NestedRefsDocContext: true}, oas3))
	assert.False(t, prepareDocumentSchema(run, ExecutionOptions{}, nil))
	assert.False(t, prepareDocumentSchema(run, ExecutionOptions{}, &datamodel.SpecInfo{}), "no format, no selection")

	oas2 := rulesets.GetOAS2SchemaRule()
	oas2Only := &RuleSetExecution{RuleSet: &rulesets.RuleSet{Rules: map[string]*model.Rule{oas2.Id: oas2}}}
	assert.False(t, prepareDocumentSchema(oas2Only, ExecutionOptions{}, oas3))
	oas2Only.SpecFormat = model.OAS2
	assert.True(t, prepareDocumentSchema(oas2Only, ExecutionOptions{}, oas3), "the format override decides")
	oas2.Resolved = true
	assert.True(t, prepareDocumentSchema(oas2Only, ExecutionOptions{}, oas3), "resolved rules still read the unresolved document by default")
}
